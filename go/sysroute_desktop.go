// SPDX-License-Identifier: GPL-3.0-or-later OR LicenseRef-TSNetKit-Commercial
//go:build !ios && !android

package main

import (
	"context"
	"strings"
	"time"

	"tailscale.com/client/local"
)

// querySystemTailscalePeerRoute queries the local OS tailscaled daemon via its
// LocalAPI (no subprocess) when embedded tsnet has yielded to system Tailscale.
func querySystemTailscalePeerRoute(target string) (PeerRouteSnapshot, bool) {
	key := normalizeLookupHost(target)
	if key == "" {
		return PeerRouteSnapshot{}, false
	}
	var lc local.Client
	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()
	st, err := lc.Status(ctx)
	if err != nil || st == nil {
		return PeerRouteSnapshot{}, false
	}
	for _, ps := range st.Peer {
		if ps == nil {
			continue
		}
		matched := false
		var primaryIP string
		for _, ip := range ps.TailscaleIPs {
			s := ip.String()
			if primaryIP == "" || (ip.Is4() && !strings.Contains(primaryIP, ".")) {
				primaryIP = s
			}
			if strings.EqualFold(s, key) {
				matched = true
			}
		}
		dnsTrimmed := strings.TrimSuffix(ps.DNSName, ".")
		shortName := ps.HostName
		if dnsTrimmed != "" {
			if dot := strings.IndexByte(dnsTrimmed, '.'); dot > 0 {
				shortName = dnsTrimmed[:dot]
			} else {
				shortName = dnsTrimmed
			}
		}
		if !matched {
			if strings.EqualFold(shortName, key) || strings.EqualFold(ps.HostName, key) || strings.EqualFold(dnsTrimmed, key) {
				matched = true
			}
		}
		if !matched {
			continue
		}
		direct := ps.CurAddr != ""
		snap := PeerRouteSnapshot{
			Found:    true,
			Source:   "system",
			PeerIP:   primaryIP,
			PeerName: shortName,
			Online:   ps.Online,
			Active:   ps.Active,
			Direct:   direct,
			Endpoint: ps.CurAddr,
			Relay:    ps.Relay,
		}
		snap.Label = formatRouteLabel(snap)
		return snap, true
	}
	return PeerRouteSnapshot{}, false
}
