// SPDX-License-Identifier: GPL-3.0-or-later OR LicenseRef-TSNetKit-Commercial
package main

import (
	"net"
	"net/netip"
	"strings"
)

var (
	// Tailscale's unique ULA IPv6 prefix assigned by both official Tailscale and Headscale.
	tailscaleULA6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
	// RFC 6598 CGNAT space used by Tailscale/Headscale IPv4 addresses.
	tailscaleCGNAT4 = netip.MustParsePrefix("100.64.0.0/10")
	quad100         = netip.MustParseAddr("100.100.100.100")
)

// SystemTailscaleInfo describes whether an OS-level Tailscale VPN tunnel is active.
type SystemTailscaleInfo struct {
	Active    bool   `json:"active"`
	Interface string `json:"interface,omitempty"`
	IPv4      string `json:"ipv4,omitempty"`
	IPv6      string `json:"ipv6,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

func isTailscaleIP(raw string) bool {
	s := strings.Trim(strings.TrimSpace(raw), "[]")
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	if addr.Is6() && tailscaleULA6.Contains(addr) {
		return true
	}
	if addr.Is4() && tailscaleCGNAT4.Contains(addr) && addr != quad100 {
		return true
	}
	return false
}

func isTunnelInterfaceName(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasPrefix(lower, "utun") ||
		strings.HasPrefix(lower, "tailscale") ||
		strings.Contains(lower, "tailscale") ||
		strings.HasPrefix(lower, "tun") ||
		strings.HasPrefix(lower, "wg") ||
		strings.Contains(lower, "wintun")
}

// DetectSystemTailscale inspects OS network interfaces for an active system-level
// Tailscale VPN tunnel. Embedded tsnet runs purely in userspace and never creates an
// OS tunnel interface, so it never triggers a false positive on itself.
func DetectSystemTailscale() SystemTailscaleInfo {
	ifaces, err := net.Interfaces()
	if err != nil {
		return SystemTailscaleInfo{}
	}
	var cgnatFallback *SystemTailscaleInfo
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		var v4, v6 string
		hasTailscaleV6 := false
		hasTailscaleV4 := false
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil {
				continue
			}
			addr, ok := netip.AddrFromSlice(ip)
			if !ok {
				continue
			}
			addr = addr.Unmap()
			if addr.Is6() && tailscaleULA6.Contains(addr) {
				hasTailscaleV6 = true
				v6 = addr.String()
			} else if addr.Is4() && tailscaleCGNAT4.Contains(addr) && addr != quad100 {
				hasTailscaleV4 = true
				v4 = addr.String()
			}
		}
		// Tailscale's ULA prefix is globally unique to Tailscale/Headscale; match it
		// even on Windows adapters whose display name was customized.
		if hasTailscaleV6 {
			return SystemTailscaleInfo{
				Active:    true,
				Interface: iface.Name,
				IPv4:      v4,
				IPv6:      v6,
				Reason:    "tailscale-ula-ipv6",
			}
		}
		if hasTailscaleV4 && isTunnelInterfaceName(iface.Name) &&
			(iface.Flags&net.FlagPointToPoint != 0 || strings.Contains(strings.ToLower(iface.Name), "tailscale")) &&
			cgnatFallback == nil {
			info := SystemTailscaleInfo{
				Active:    true,
				Interface: iface.Name,
				IPv4:      v4,
				Reason:    "tailscale-cgnat-tunnel",
			}
			cgnatFallback = &info
		}
	}
	if cgnatFallback != nil {
		return *cgnatFallback
	}
	return SystemTailscaleInfo{}
}
