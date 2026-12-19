// SPDX-License-Identifier: GPL-3.0-or-later OR LicenseRef-TSNetKit-Commercial
//go:build ios || android

package main

// On mobile OSes, app sandboxing prevents querying the system Tailscale VPN app's
// internal LocalAPI, so route inspection falls back to reporting "System Tailscale VPN".
func querySystemTailscalePeerRoute(target string) (PeerRouteSnapshot, bool) {
	_ = target
	return PeerRouteSnapshot{}, false
}
