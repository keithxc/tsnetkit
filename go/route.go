// SPDX-License-Identifier: GPL-3.0-or-later OR LicenseRef-TSNetKit-Commercial
package main

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"
)

// PeerRouteSnapshot reports the live path (Direct P2P vs DERP Relay vs LAN)
// for an active or configured peer host.
type PeerRouteSnapshot struct {
	Found    bool   `json:"found"`
	Source   string `json:"source"` // "embedded" | "system" | "direct" | "none"
	PeerIP   string `json:"peerIp,omitempty"`
	PeerName string `json:"peerName,omitempty"`
	Online   bool   `json:"online"`
	Active   bool   `json:"active"`
	Direct   bool   `json:"direct"`
	Endpoint string `json:"endpoint,omitempty"`
	Relay    string `json:"relay,omitempty"`
	Label    string `json:"label"`
}

func extractHostOnly(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Strip scheme if a URL was passed.
	if idx := strings.Index(s, "://"); idx >= 0 {
		s = s[idx+3:]
	}
	if slash := strings.IndexByte(s, '/'); slash >= 0 {
		s = s[:slash]
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		return normalizeLookupHost(host)
	}
	return normalizeLookupHost(s)
}

func formatRouteLabel(snap PeerRouteSnapshot) string {
	switch snap.Source {
	case "embedded":
		if snap.Direct {
			return "Tailscale Direct"
		}
		if snap.Relay != "" {
			return fmt.Sprintf("Tailscale Relay (%s)", snap.Relay)
		}
		return "Tailscale"
	case "system":
		if snap.Direct {
			return "System Tailscale Direct"
		}
		if snap.Relay != "" {
			return fmt.Sprintf("System Tailscale Relay (%s)", snap.Relay)
		}
		return "System Tailscale VPN"
	case "direct":
		return "Direct"
	default:
		return ""
	}
}

// PeerRoute inspects the live connection route to target across:
// 1. Embedded tsnet (fresh live LocalClient status when Running)
// 2. Desktop OS tailscaled LocalAPI (when system Tailscale VPN is active)
// 3. Mobile system Tailscale VPN fallback (when target is a Tailscale IP)
// 4. Ordinary direct LAN / IP host
func (e *Engine) PeerRoute(target string) PeerRouteSnapshot {
	host := extractHostOnly(target)
	if host == "" {
		return PeerRouteSnapshot{Source: "none"}
	}

	e.mu.RLock()
	state := e.state
	lc := e.lc
	parentCtx := e.ctx
	lastRefresh := e.lastStatusRefresh
	e.mu.RUnlock()

	if state == "Running" {
		// Refresh live CurAddr/Relay if cached status is older than 1s.
		if lc != nil && parentCtx != nil && time.Since(lastRefresh) >= time.Second {
			callCtx, cancel := context.WithTimeout(parentCtx, 400*time.Millisecond)
			e.refreshStatus(callCtx, lc)
			cancel()
		}
		if snap, ok := e.findEmbeddedPeerRoute(host); ok {
			return snap
		}
	}

	// Check system Tailscale route (on desktop this reads live Direct vs DERP from tailscaled).
	sys := DetectSystemTailscale()
	if sys.Active || isTailscaleIP(host) {
		if snap, ok := querySystemTailscalePeerRoute(host); ok {
			return snap
		}
		if sys.Active && isTailscaleIP(host) {
			snap := PeerRouteSnapshot{
				Found:  true,
				Source: "system",
				PeerIP: host,
				Online: true,
			}
			snap.Label = formatRouteLabel(snap)
			return snap
		}
	}

	if isTailscaleIP(host) {
		return PeerRouteSnapshot{
			Found:  false,
			Source: "none",
			PeerIP: host,
			Label:  "Tailscale Offline",
		}
	}

	snap := PeerRouteSnapshot{
		Found:  true,
		Source: "direct",
		PeerIP: host,
		Online: true,
		Active: true,
		Direct: true,
	}
	snap.Label = formatRouteLabel(snap)
	return snap
}

func (e *Engine) findEmbeddedPeerRoute(host string) (PeerRouteSnapshot, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.state != "Running" {
		return PeerRouteSnapshot{}, false
	}
	canonicalIP, ok := e.peerIndex[host]
	if !ok {
		return PeerRouteSnapshot{}, false
	}
	for _, p := range e.peers {
		matched := strings.EqualFold(p.IP, canonicalIP) ||
			strings.EqualFold(p.Name, host) ||
			strings.EqualFold(p.DNSName, host)
		if !matched {
			for _, ip := range p.IPs {
				if strings.EqualFold(ip, canonicalIP) || strings.EqualFold(ip, host) {
					matched = true
					break
				}
			}
		}
		if !matched {
			continue
		}
		snap := PeerRouteSnapshot{
			Found:    true,
			Source:   "embedded",
			PeerIP:   p.IP,
			PeerName: p.Name,
			Online:   p.Online,
			Active:   p.Active,
			Direct:   p.Direct,
			Endpoint: p.CurAddr,
			Relay:    p.Relay,
		}
		snap.Label = formatRouteLabel(snap)
		return snap, true
	}
	return PeerRouteSnapshot{}, false
}
