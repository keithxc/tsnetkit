// SPDX-License-Identifier: GPL-3.0-or-later OR LicenseRef-TSNetKit-Commercial
// Portable, app-agnostic embedded Tailscale (tsnet) C99 ABI.
#ifndef TSNETKIT_API_H
#define TSNETKIT_API_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef void (*tsnetkit_callback_fn)(void *ctx);

const char *tsnetkit_version(void);
void tsnetkit_free(char *ptr);
char *tsnetkit_last_error(void);

// Inspects OS network interfaces for an active system-level Tailscale VPN tunnel.
// Returns JSON: {"active":bool,"interface":string,"ipv4":string,"ipv6":string,"reason":string}
char *tsnetkit_system_tailscale_json(void);

// Registers an optional callback invoked when node state, authURL, or peer map changes.
void tsnetkit_set_callback(tsnetkit_callback_fn fn, void *ctx);

// Starts the embedded tsnet node with JSON config:
// {"stateDir":"...","hostname":"...","controlURL":"...","authKey":"...","ephemeral":false,"resetState":false}
// Returns 0 on success, -1 on failure (inspect tsnetkit_last_error()).
int tsnetkit_start(const char *config_json);

// Triggers interactive login URL generation when the node requires authentication.
int tsnetkit_start_login_interactive(void);

// Stops the embedded tsnet node and closes all outbound forwarders and inbound listeners.
void tsnetkit_stop(void);

// Logs out from the coordination server, stops the node, and deletes saved stateDir files.
int tsnetkit_logout(void);

// Notifies the engine of a network transition or foreground resume.
void tsnetkit_notify_network_change(void);

// Returns JSON status snapshot (version, state, selfIP, selfIPv6, selfName, tailnet,
// controlURL, authURL, lastError, systemTailscale, peers).
char *tsnetkit_status_json(void);

// Resolves host/IP against live tailnet peers when Running.
// Returns canonical peer IP (caller frees with tsnetkit_free), or NULL if not a peer.
char *tsnetkit_resolve_peer(const char *host);

// Inspects the live route to target (IP or peer name) across embedded tsnet,
// desktop OS tailscaled LocalAPI (when yielding to system VPN), or direct LAN.
// Returns JSON:
// {"found":bool,"source":"embedded"|"system"|"direct"|"none","peerIp":string,
//  "peerName":string,"online":bool,"active":bool,"direct":bool,
//  "endpoint":string,"relay":string,"label":string}
char *tsnetkit_peer_route_json(const char *target);

// --- Outbound forwarding (local app -> remote tailnet peer) ---

// Ensures a reusable 127.0.0.1 TCP forwarder to (target, remote_port).
// Returns local loopback port (> 0), or 0 on error.
uint16_t tsnetkit_forward_tcp(const char *target, uint16_t remote_port);

// Opens a dedicated 127.0.0.1 UDP forwarder to (target, remote_port).
// Returns local loopback port (> 0), or 0 on error.
uint16_t tsnetkit_open_udp_forward(const char *target, uint16_t remote_port);

// Closes a dedicated UDP forwarder previously returned by tsnetkit_open_udp_forward.
void tsnetkit_close_udp_forward(uint16_t local_port);

// Closes all active outbound TCP and UDP forwarders without stopping the node.
void tsnetkit_close_all_forwards(void);

// --- Inbound listening (remote tailnet peer -> local loopback server) ---

// Listens on tailnet TCP port `ts_port` and forwards accepted connections to
// `local_host:local_port` (defaults to 127.0.0.1 if local_host is NULL/empty).
// Idempotent when the same mapping is already active. Returns 0 on success, -1 on error.
int tsnetkit_listen_tcp(uint16_t ts_port, const char *local_host, uint16_t local_port);

// Closes an inbound tailnet TCP listener opened on `ts_port`.
void tsnetkit_close_tcp_listener(uint16_t ts_port);

// Listens on tailnet UDP port `ts_port` and reverse-forwards per-peer datagrams
// to `local_host:local_port` via isolated local UDP NAT sessions.
// Idempotent when the same mapping is already active. Returns 0 on success, -1 on error.
int tsnetkit_listen_udp(uint16_t ts_port, const char *local_host, uint16_t local_port);

// Closes an inbound tailnet UDP listener opened on `ts_port`.
void tsnetkit_close_udp_listener(uint16_t ts_port);

// Closes all active inbound TCP and UDP listeners without stopping the node.
void tsnetkit_close_all_listeners(void);

// --- Diagnostics ---

// Runs a Tailscale Disco ping against target (IP or peer name) to report Direct vs DERP and RTT.
char *tsnetkit_ping_peer_json(const char *target, int timeout_ms);

#ifdef __cplusplus
}
#endif

#endif
