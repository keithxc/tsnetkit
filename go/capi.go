// SPDX-License-Identifier: GPL-3.0-or-later OR LicenseRef-TSNetKit-Commercial
package main

/*
#include <stdint.h>
#include <stdlib.h>

typedef void (*tsnetkit_c_callback_fn)(void *ctx);
static inline void tsnetkit_invoke_callback(tsnetkit_c_callback_fn fn, void *ctx) {
    if (fn != NULL) {
        fn(ctx);
    }
}
*/
import "C"

import (
	"encoding/json"
	"sync"
	"unsafe"
)

var (
	globalEngine = NewEngine()
	cbMu         sync.RWMutex
	cbFn         C.tsnetkit_c_callback_fn
	cbCtx        unsafe.Pointer
)

func init() {
	globalEngine.SetOnChange(func() {
		cbMu.RLock()
		fn := cbFn
		ctx := cbCtx
		cbMu.RUnlock()
		if fn != nil {
			C.tsnetkit_invoke_callback(fn, ctx)
		}
	})
}

func cJSON(v any) *C.char {
	b, err := json.Marshal(v)
	if err != nil {
		return C.CString("{}")
	}
	return C.CString(string(b))
}

//export tsnetkit_version
func tsnetkit_version() *C.char {
	return C.CString(tsnetkitVersion)
}

//export tsnetkit_free
func tsnetkit_free(ptr *C.char) {
	if ptr != nil {
		C.free(unsafe.Pointer(ptr))
	}
}

//export tsnetkit_last_error
func tsnetkit_last_error() *C.char {
	return C.CString(globalEngine.LastError())
}

//export tsnetkit_system_tailscale_json
func tsnetkit_system_tailscale_json() *C.char {
	return cJSON(DetectSystemTailscale())
}

//export tsnetkit_set_callback
func tsnetkit_set_callback(fn C.tsnetkit_c_callback_fn, ctx unsafe.Pointer) {
	cbMu.Lock()
	cbFn = fn
	cbCtx = ctx
	cbMu.Unlock()
}

//export tsnetkit_start
func tsnetkit_start(configJSON *C.char) C.int {
	if configJSON == nil {
		globalEngine.setError("null config_json")
		return -1
	}
	var cfg StartConfig
	if err := json.Unmarshal([]byte(C.GoString(configJSON)), &cfg); err != nil {
		globalEngine.setError("invalid config_json: " + err.Error())
		return -1
	}
	if err := globalEngine.Start(cfg); err != nil {
		return -1
	}
	return 0
}

//export tsnetkit_start_login_interactive
func tsnetkit_start_login_interactive() C.int {
	if err := globalEngine.StartLoginInteractive(); err != nil {
		return -1
	}
	return 0
}

//export tsnetkit_stop
func tsnetkit_stop() {
	globalEngine.Stop()
}

//export tsnetkit_logout
func tsnetkit_logout() C.int {
	if err := globalEngine.Logout(); err != nil {
		return -1
	}
	return 0
}

//export tsnetkit_notify_network_change
func tsnetkit_notify_network_change() {
	globalEngine.NotifyNetworkChange()
}

//export tsnetkit_status_json
func tsnetkit_status_json() *C.char {
	return cJSON(globalEngine.Status())
}

//export tsnetkit_resolve_peer
func tsnetkit_resolve_peer(host *C.char) *C.char {
	if host == nil {
		return nil
	}
	ip, ok := globalEngine.ResolvePeer(C.GoString(host))
	if !ok || ip == "" {
		return nil
	}
	return C.CString(ip)
}

//export tsnetkit_peer_route_json
func tsnetkit_peer_route_json(target *C.char) *C.char {
	if target == nil {
		return cJSON(PeerRouteSnapshot{Source: "none"})
	}
	return cJSON(globalEngine.PeerRoute(C.GoString(target)))
}

//export tsnetkit_forward_tcp
func tsnetkit_forward_tcp(target *C.char, remotePort C.uint16_t) C.uint16_t {
	if target == nil {
		return 0
	}
	port, err := globalEngine.ForwardTCP(C.GoString(target), uint16(remotePort))
	if err != nil {
		globalEngine.setError(err.Error())
		return 0
	}
	return C.uint16_t(port)
}

//export tsnetkit_open_udp_forward
func tsnetkit_open_udp_forward(target *C.char, remotePort C.uint16_t) C.uint16_t {
	if target == nil {
		return 0
	}
	port, err := globalEngine.OpenUDPForward(C.GoString(target), uint16(remotePort))
	if err != nil {
		globalEngine.setError(err.Error())
		return 0
	}
	return C.uint16_t(port)
}

//export tsnetkit_close_udp_forward
func tsnetkit_close_udp_forward(localPort C.uint16_t) {
	globalEngine.CloseUDPForward(uint16(localPort))
}

//export tsnetkit_close_all_forwards
func tsnetkit_close_all_forwards() {
	globalEngine.CloseAllForwards()
}

//export tsnetkit_listen_tcp
func tsnetkit_listen_tcp(tsPort C.uint16_t, localHost *C.char, localPort C.uint16_t) C.int {
	host := ""
	if localHost != nil {
		host = C.GoString(localHost)
	}
	if err := globalEngine.ListenTCP(uint16(tsPort), host, uint16(localPort)); err != nil {
		globalEngine.setError(err.Error())
		return -1
	}
	return 0
}

//export tsnetkit_close_tcp_listener
func tsnetkit_close_tcp_listener(tsPort C.uint16_t) {
	globalEngine.CloseTCPListener(uint16(tsPort))
}

//export tsnetkit_listen_udp
func tsnetkit_listen_udp(tsPort C.uint16_t, localHost *C.char, localPort C.uint16_t) C.int {
	host := ""
	if localHost != nil {
		host = C.GoString(localHost)
	}
	if err := globalEngine.ListenUDP(uint16(tsPort), host, uint16(localPort)); err != nil {
		globalEngine.setError(err.Error())
		return -1
	}
	return 0
}

//export tsnetkit_close_udp_listener
func tsnetkit_close_udp_listener(tsPort C.uint16_t) {
	globalEngine.CloseUDPListener(uint16(tsPort))
}

//export tsnetkit_close_all_listeners
func tsnetkit_close_all_listeners() {
	globalEngine.CloseAllListeners()
}

//export tsnetkit_ping_peer_json
func tsnetkit_ping_peer_json(target *C.char, timeoutMs C.int) *C.char {
	if target == nil {
		return cJSON(PingSnapshot{Error: "null target"})
	}
	return cJSON(globalEngine.PingPeer(C.GoString(target), int(timeoutMs)))
}

func main() {}
