// SPDX-License-Identifier: GPL-3.0-or-later OR LicenseRef-TSNetKit-Commercial
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
)

const tsnetkitVersion = "0.2.0"

func init() {
	// Keep Go runtime memory bounded in-process while avoiding GC thrashing
	// during high-PPS UDP video or large P2P sync bursts.
	debug.SetGCPercent(100)
	debug.SetMemoryLimit(256 << 20)
	_ = os.Setenv("TS_NO_LOGS_NO_SUPPORT", "true")
}

// StartConfig configures an embedded tsnet node.
type StartConfig struct {
	StateDir   string `json:"stateDir"`
	Hostname   string `json:"hostname"`
	ControlURL string `json:"controlURL"`
	AuthKey    string `json:"authKey"`
	Ephemeral  bool   `json:"ephemeral"`
	ResetState bool   `json:"resetState"`
}

// PeerSnapshot is a JSON-serializable view of a tailnet peer.
type PeerSnapshot struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	DNSName string   `json:"dnsName"`
	IP      string   `json:"ip"`
	IPs     []string `json:"ips"`
	OS      string   `json:"os,omitempty"`
	Online  bool     `json:"online"`
	Active  bool     `json:"active"`
	Direct  bool     `json:"direct"`
	CurAddr string   `json:"curAddr,omitempty"`
	Relay   string   `json:"relay,omitempty"`
	RxBytes int64    `json:"rxBytes,omitempty"`
	TxBytes int64    `json:"txBytes,omitempty"`
}

// StatusSnapshot is a JSON-serializable snapshot of the embedded engine.
type StatusSnapshot struct {
	Version         string              `json:"version"`
	State           string              `json:"state"`
	SelfIP          string              `json:"selfIP,omitempty"`
	SelfIPv6        string              `json:"selfIPv6,omitempty"`
	SelfName        string              `json:"selfName,omitempty"`
	Tailnet         string              `json:"tailnet,omitempty"`
	ControlURL      string              `json:"controlURL,omitempty"`
	AuthURL         string              `json:"authURL,omitempty"`
	LastError       string              `json:"lastError,omitempty"`
	SystemTailscale SystemTailscaleInfo `json:"systemTailscale"`
	Peers           []PeerSnapshot      `json:"peers"`
}

// PingSnapshot summarizes a Disco ping result.
type PingSnapshot struct {
	OK         bool    `json:"ok"`
	Direct     bool    `json:"direct"`
	Endpoint   string  `json:"endpoint,omitempty"`
	DERPRegion string  `json:"derpRegion,omitempty"`
	LatencyMs  float64 `json:"latencyMs,omitempty"`
	Error      string  `json:"error,omitempty"`
}

type savedMeta struct {
	ControlURL string `json:"controlURL"`
	Hostname   string `json:"hostname"`
}

type tcpForwarder struct {
	key        string
	target     string
	remotePort uint16
	localPort  uint16
	listener   net.Listener
	cancel     context.CancelFunc
}

type udpForwarder struct {
	target     string
	remotePort uint16
	localPort  uint16
	localConn  *net.UDPConn
	remoteConn net.Conn
	clientAddr atomic.Pointer[net.UDPAddr]
	closed     atomic.Bool
}

type dialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// Engine owns one embedded tsnet.Server, outbound forwarders, and inbound listeners.
type Engine struct {
	mu                sync.RWMutex
	srv               *tsnet.Server
	lc                *local.Client
	dial              dialFunc
	listenTCP         listenTCPFunc
	listenUDP         listenUDPFunc
	ctx               context.Context
	cancel            context.CancelFunc
	config            StartConfig
	state             string
	authURL           string
	lastError         string
	selfIP            string
	selfIPv6          string
	selfName          string
	tailnet           string
	peers             []PeerSnapshot
	peerIndex         map[string]string
	lastStatusRefresh time.Time
	tcpForwards       map[string]*tcpForwarder
	udpForwards       map[uint16]*udpForwarder
	tcpListeners      map[uint16]*tcpInboundListener
	udpListeners      map[uint16]*udpInboundListener
	onChange          func()
	notifyQueued      atomic.Bool
}

var (
	tcpBufPool = sync.Pool{New: func() any { b := make([]byte, 32*1024); return &b }}
	udpBufPool = sync.Pool{New: func() any { b := make([]byte, 4096); return &b }}
)

func NewEngine() *Engine {
	return &Engine{
		state:        "Stopped",
		peerIndex:    make(map[string]string),
		tcpForwards:  make(map[string]*tcpForwarder),
		udpForwards:  make(map[uint16]*udpForwarder),
		tcpListeners: make(map[uint16]*tcpInboundListener),
		udpListeners: make(map[uint16]*udpInboundListener),
	}
}

func (e *Engine) SetOnChange(fn func()) {
	e.mu.Lock()
	e.onChange = fn
	e.mu.Unlock()
}

func (e *Engine) fireChange() {
	if !e.notifyQueued.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer e.notifyQueued.Store(false)
		time.Sleep(30 * time.Millisecond)
		e.mu.RLock()
		fn := e.onChange
		e.mu.RUnlock()
		if fn != nil {
			fn()
		}
	}()
}

func normalizeControlURL(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}

func sanitizeHostname(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		} else if r == ' ' || r == '_' || r == '.' {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 48 {
		out = strings.Trim(out[:48], "-")
	}
	if out == "" {
		return "tsnetkit-node"
	}
	return out
}

func clearStateDir(dir string) error {
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, ent := range entries {
		_ = os.RemoveAll(filepath.Join(dir, ent.Name()))
	}
	return nil
}

func (e *Engine) Start(cfg StartConfig) error {
	cfg.StateDir = strings.TrimSpace(cfg.StateDir)
	cfg.ControlURL = normalizeControlURL(cfg.ControlURL)
	cfg.Hostname = sanitizeHostname(cfg.Hostname)
	cfg.AuthKey = strings.TrimSpace(cfg.AuthKey)

	if cfg.StateDir == "" {
		return errors.New("stateDir is required")
	}

	e.Stop()

	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		e.setError(fmt.Sprintf("create stateDir: %v", err))
		return err
	}

	metaPath := filepath.Join(cfg.StateDir, "tsnetkit-meta.json")
	reset := cfg.ResetState
	if !reset {
		if raw, err := os.ReadFile(metaPath); err == nil {
			var prev savedMeta
			if json.Unmarshal(raw, &prev) == nil && normalizeControlURL(prev.ControlURL) != cfg.ControlURL {
				reset = true
			}
		}
	}
	if reset {
		if err := clearStateDir(cfg.StateDir); err != nil {
			e.setError(fmt.Sprintf("clear stateDir: %v", err))
			return err
		}
	}
	metaBytes, _ := json.Marshal(savedMeta{ControlURL: cfg.ControlURL, Hostname: cfg.Hostname})
	_ = os.WriteFile(metaPath, metaBytes, 0o600)

	srv := &tsnet.Server{
		Dir:        cfg.StateDir,
		Hostname:   cfg.Hostname,
		ControlURL: cfg.ControlURL,
		AuthKey:    cfg.AuthKey,
		Ephemeral:  cfg.Ephemeral,
		Logf:       func(string, ...any) {},
		UserLogf:   func(string, ...any) {},
	}

	if err := srv.Start(); err != nil {
		_ = srv.Close()
		e.setError(fmt.Sprintf("tsnet start: %v", err))
		return err
	}

	lc, err := srv.LocalClient()
	if err != nil {
		_ = srv.Close()
		e.setError(fmt.Sprintf("local client: %v", err))
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())

	e.mu.Lock()
	e.srv = srv
	e.lc = lc
	e.dial = srv.Dial
	e.listenTCP = srv.Listen
	e.listenUDP = srv.ListenPacket
	e.ctx = ctx
	e.cancel = cancel
	e.config = cfg
	e.state = "Starting"
	e.authURL = ""
	e.lastError = ""
	e.mu.Unlock()

	go e.watchLoop(ctx, lc)
	e.fireChange()
	return nil
}

func (e *Engine) setError(msg string) {
	e.mu.Lock()
	e.lastError = msg
	e.mu.Unlock()
	e.fireChange()
}

func (e *Engine) LastError() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.lastError
}

func (e *Engine) StartLoginInteractive() error {
	e.mu.RLock()
	lc := e.lc
	ctx := e.ctx
	e.mu.RUnlock()
	if lc == nil || ctx == nil {
		return errors.New("tailscale engine is not started")
	}
	callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := lc.StartLoginInteractive(callCtx); err != nil {
		e.setError(err.Error())
		return err
	}
	return nil
}

func (e *Engine) watchLoop(ctx context.Context, lc *local.Client) {
	go func() {
		ticker := time.NewTicker(8 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				e.refreshStatus(ctx, lc)
			}
		}
	}()

	for {
		if ctx.Err() != nil {
			return
		}
		watcher, err := lc.WatchIPNBus(ctx, ipn.NotifyInitialState)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			e.setError(err.Error())
			time.Sleep(1 * time.Second)
			continue
		}
		for {
			n, err := watcher.Next()
			if err != nil {
				_ = watcher.Close()
				break
			}
			changed := false
			e.mu.Lock()
			if n.State != nil {
				st := n.State.String()
				if e.state != st {
					e.state = st
					changed = true
				}
				if *n.State == ipn.Running && e.authURL != "" {
					e.authURL = ""
					changed = true
				}
			}
			if n.BrowseToURL != nil && *n.BrowseToURL != "" && e.authURL != *n.BrowseToURL {
				e.authURL = *n.BrowseToURL
				changed = true
			}
			if n.ErrMessage != nil && *n.ErrMessage != "" {
				e.lastError = *n.ErrMessage
				changed = true
			}
			e.mu.Unlock()

			if n.State != nil || n.BrowseToURL != nil || n.Prefs != nil {
				e.refreshStatus(ctx, lc)
				changed = true
			}
			if changed {
				e.fireChange()
			}
		}
		if ctx.Err() != nil {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func (e *Engine) refreshStatus(ctx context.Context, lc *local.Client) {
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st, err := lc.Status(callCtx)
	if err != nil || st == nil {
		return
	}

	peers := make([]PeerSnapshot, 0, len(st.Peer))
	index := make(map[string]string, len(st.Peer)*3)

	for _, ps := range st.Peer {
		if ps == nil || len(ps.TailscaleIPs) == 0 {
			continue
		}
		var primaryIP string
		ips := make([]string, 0, len(ps.TailscaleIPs))
		for _, ip := range ps.TailscaleIPs {
			s := ip.String()
			ips = append(ips, s)
			if primaryIP == "" || (ip.Is4() && !strings.Contains(primaryIP, ".")) {
				primaryIP = s
			}
		}
		if primaryIP == "" {
			continue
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
		peer := PeerSnapshot{
			ID:      string(ps.ID),
			Name:    shortName,
			DNSName: dnsTrimmed,
			IP:      primaryIP,
			IPs:     ips,
			OS:      ps.OS,
			Online:  ps.Online,
			Active:  ps.Active,
			Direct:  ps.CurAddr != "",
			CurAddr: ps.CurAddr,
			Relay:   ps.Relay,
			RxBytes: ps.RxBytes,
			TxBytes: ps.TxBytes,
		}
		peers = append(peers, peer)

		for _, s := range ips {
			index[strings.ToLower(s)] = s
		}
		if shortName != "" {
			index[strings.ToLower(shortName)] = primaryIP
		}
		if ps.HostName != "" {
			index[strings.ToLower(ps.HostName)] = primaryIP
		}
		if dnsTrimmed != "" {
			index[strings.ToLower(dnsTrimmed)] = primaryIP
		}
	}

	sort.Slice(peers, func(i, j int) bool {
		if peers[i].Online != peers[j].Online {
			return peers[i].Online
		}
		return strings.ToLower(peers[i].Name) < strings.ToLower(peers[j].Name)
	})

	var selfV4, selfV6, selfName, tailnet string
	if st.Self != nil {
		selfName = st.Self.HostName
		if trimmed := strings.TrimSuffix(st.Self.DNSName, "."); trimmed != "" {
			if dot := strings.IndexByte(trimmed, '.'); dot > 0 {
				selfName = trimmed[:dot]
			}
		}
		for _, ip := range st.Self.TailscaleIPs {
			if ip.Is4() && selfV4 == "" {
				selfV4 = ip.String()
			} else if ip.Is6() && selfV6 == "" {
				selfV6 = ip.String()
			}
		}
	}
	if st.CurrentTailnet != nil {
		tailnet = st.CurrentTailnet.Name
	}

	e.mu.Lock()
	if st.BackendState != "" {
		e.state = st.BackendState
	}
	if st.AuthURL != "" && e.state != "Running" {
		e.authURL = st.AuthURL
	} else if e.state == "Running" {
		e.authURL = ""
		e.lastError = ""
	}
	e.selfIP = selfV4
	e.selfIPv6 = selfV6
	e.selfName = selfName
	e.tailnet = tailnet
	e.peers = peers
	e.peerIndex = index
	e.lastStatusRefresh = time.Now()
	e.mu.Unlock()
}

func (e *Engine) NotifyNetworkChange() {
	e.mu.RLock()
	lc := e.lc
	ctx := e.ctx
	e.mu.RUnlock()
	if lc == nil || ctx == nil {
		return
	}
	go func() {
		e.refreshStatus(ctx, lc)
		e.fireChange()
	}()
}

func (e *Engine) Stop() {
	e.CloseAllListeners()
	e.CloseAllForwards()
	e.mu.Lock()
	cancel := e.cancel
	srv := e.srv
	e.cancel = nil
	e.ctx = nil
	e.srv = nil
	e.lc = nil
	e.dial = nil
	e.listenTCP = nil
	e.listenUDP = nil
	e.state = "Stopped"
	e.authURL = ""
	e.selfIP = ""
	e.selfIPv6 = ""
	e.selfName = ""
	e.tailnet = ""
	e.peers = nil
	e.peerIndex = make(map[string]string)
	e.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if srv != nil {
		_ = srv.Close()
	}
	e.fireChange()
}

func (e *Engine) Logout() error {
	e.mu.RLock()
	lc := e.lc
	ctx := e.ctx
	stateDir := e.config.StateDir
	e.mu.RUnlock()

	var logoutErr error
	if lc != nil && ctx != nil {
		callCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		logoutErr = lc.Logout(callCtx)
		cancel()
	}
	e.Stop()
	if stateDir != "" {
		_ = clearStateDir(stateDir)
	}
	return logoutErr
}

func (e *Engine) Status() StatusSnapshot {
	e.mu.RLock()
	peers := make([]PeerSnapshot, len(e.peers))
	copy(peers, e.peers)
	snap := StatusSnapshot{
		Version:         tsnetkitVersion,
		State:           e.state,
		SelfIP:          e.selfIP,
		SelfIPv6:        e.selfIPv6,
		SelfName:        e.selfName,
		Tailnet:         e.tailnet,
		ControlURL:      e.config.ControlURL,
		AuthURL:         e.authURL,
		LastError:       e.lastError,
		SystemTailscale: DetectSystemTailscale(),
		Peers:           peers,
	}
	e.mu.RUnlock()
	return snap
}

func normalizeLookupHost(host string) string {
	s := strings.TrimSpace(host)
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		s = s[1 : len(s)-1]
	}
	s = strings.TrimSuffix(s, ".")
	return strings.ToLower(s)
}

func (e *Engine) ResolvePeer(host string) (string, bool) {
	key := normalizeLookupHost(host)
	if key == "" {
		return "", false
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.state != "Running" {
		return "", false
	}
	ip, ok := e.peerIndex[key]
	return ip, ok
}

func (e *Engine) ForwardTCP(target string, remotePort uint16) (uint16, error) {
	if remotePort == 0 {
		return 0, errors.New("remotePort must be non-zero")
	}
	resolved, ok := e.ResolvePeer(target)
	if ok {
		target = resolved
	} else {
		target = strings.Trim(strings.TrimSpace(target), "[]")
	}
	if target == "" {
		return 0, errors.New("empty target")
	}
	key := fmt.Sprintf("tcp:%s:%d", strings.ToLower(target), remotePort)

	e.mu.Lock()
	if existing, found := e.tcpForwards[key]; found {
		port := existing.localPort
		e.mu.Unlock()
		return port, nil
	}
	dial := e.dial
	parentCtx := e.ctx
	e.mu.Unlock()

	if dial == nil || parentCtx == nil {
		return 0, errors.New("tailscale engine is not running")
	}

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	localPort := uint16(ln.Addr().(*net.TCPAddr).Port)
	fwdCtx, cancel := context.WithCancel(parentCtx)
	fwd := &tcpForwarder{
		key:        key,
		target:     target,
		remotePort: remotePort,
		localPort:  localPort,
		listener:   ln,
		cancel:     cancel,
	}

	e.mu.Lock()
	if existing, found := e.tcpForwards[key]; found {
		port := existing.localPort
		e.mu.Unlock()
		cancel()
		_ = ln.Close()
		return port, nil
	}
	e.tcpForwards[key] = fwd
	e.mu.Unlock()

	go runTCPForwarder(fwdCtx, fwd, dial)
	return localPort, nil
}

func runTCPForwarder(ctx context.Context, fwd *tcpForwarder, dial dialFunc) {
	remoteAddr := net.JoinHostPort(fwd.target, strconv.Itoa(int(fwd.remotePort)))
	for {
		localConn, err := fwd.listener.Accept()
		if err != nil {
			return
		}
		go proxyTCPConn(ctx, localConn, remoteAddr, dial)
	}
}

func proxyTCPConn(ctx context.Context, localConn net.Conn, remoteAddr string, dial dialFunc) {
	defer localConn.Close()
	if tc, ok := localConn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	remoteConn, err := dial(dialCtx, "tcp", remoteAddr)
	cancel()
	if err != nil {
		return
	}
	defer remoteConn.Close()

	var wg sync.WaitGroup
	wg.Add(2)

	copyDir := func(dst, src net.Conn) {
		defer wg.Done()
		bufPtr := tcpBufPool.Get().(*[]byte)
		defer tcpBufPool.Put(bufPtr)
		_, _ = io.CopyBuffer(dst, src, *bufPtr)
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
	}

	go copyDir(remoteConn, localConn)
	go copyDir(localConn, remoteConn)
	wg.Wait()
}

func tuneUDPBuffers(conn *net.UDPConn) {
	for _, size := range []int{4 * 1024 * 1024, 2 * 1024 * 1024, 1024 * 1024, 512 * 1024, 256 * 1024} {
		if conn.SetReadBuffer(size) == nil {
			break
		}
	}
	for _, size := range []int{4 * 1024 * 1024, 2 * 1024 * 1024, 1024 * 1024, 512 * 1024, 256 * 1024} {
		if conn.SetWriteBuffer(size) == nil {
			break
		}
	}
}

func (e *Engine) OpenUDPForward(target string, remotePort uint16) (uint16, error) {
	if remotePort == 0 {
		return 0, errors.New("remotePort must be non-zero")
	}
	if resolved, ok := e.ResolvePeer(target); ok {
		target = resolved
	} else {
		target = strings.Trim(strings.TrimSpace(target), "[]")
	}
	if target == "" {
		return 0, errors.New("empty target")
	}

	e.mu.RLock()
	dial := e.dial
	parentCtx := e.ctx
	e.mu.RUnlock()
	if dial == nil || parentCtx == nil {
		return 0, errors.New("tailscale engine is not running")
	}

	remoteAddr := net.JoinHostPort(target, strconv.Itoa(int(remotePort)))
	dialCtx, cancel := context.WithTimeout(parentCtx, 8*time.Second)
	remoteConn, err := dial(dialCtx, "udp", remoteAddr)
	cancel()
	if err != nil {
		return 0, err
	}

	localConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		_ = remoteConn.Close()
		return 0, err
	}
	tuneUDPBuffers(localConn)
	localPort := uint16(localConn.LocalAddr().(*net.UDPAddr).Port)

	fwd := &udpForwarder{
		target:     target,
		remotePort: remotePort,
		localPort:  localPort,
		localConn:  localConn,
		remoteConn: remoteConn,
	}

	e.mu.Lock()
	if e.ctx == nil {
		e.mu.Unlock()
		_ = localConn.Close()
		_ = remoteConn.Close()
		return 0, errors.New("tailscale engine stopped")
	}
	e.udpForwards[localPort] = fwd
	e.mu.Unlock()

	go runUDPForwarder(fwd)
	return localPort, nil
}

func (fwd *udpForwarder) close() {
	if !fwd.closed.CompareAndSwap(false, true) {
		return
	}
	_ = fwd.localConn.Close()
	_ = fwd.remoteConn.Close()
}

func runUDPForwarder(fwd *udpForwarder) {
	defer fwd.close()

	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		bufPtr := udpBufPool.Get().(*[]byte)
		defer udpBufPool.Put(bufPtr)
		buf := *bufPtr
		for {
			n, sender, err := fwd.localConn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if n <= 0 || sender == nil || !sender.IP.IsLoopback() {
				continue
			}
			cur := fwd.clientAddr.Load()
			if cur == nil {
				cp := *sender
				fwd.clientAddr.CompareAndSwap(nil, &cp)
			} else if cur.Port != sender.Port {
				continue
			}
			if _, err := fwd.remoteConn.Write(buf[:n]); err != nil {
				if fwd.closed.Load() {
					return
				}
			}
		}
	}()

	go func() {
		defer wg.Done()
		bufPtr := udpBufPool.Get().(*[]byte)
		defer udpBufPool.Put(bufPtr)
		buf := *bufPtr
		for {
			n, err := fwd.remoteConn.Read(buf)
			if err != nil {
				return
			}
			if n <= 0 {
				continue
			}
			dst := fwd.clientAddr.Load()
			if dst == nil {
				continue
			}
			if _, err := fwd.localConn.WriteToUDP(buf[:n], dst); err != nil {
				if fwd.closed.Load() {
					return
				}
			}
		}
	}()

	wg.Wait()
}

func (e *Engine) CloseUDPForward(localPort uint16) {
	e.mu.Lock()
	fwd := e.udpForwards[localPort]
	delete(e.udpForwards, localPort)
	e.mu.Unlock()
	if fwd != nil {
		fwd.close()
	}
}

func (e *Engine) CloseAllForwards() {
	e.mu.Lock()
	tcpList := make([]*tcpForwarder, 0, len(e.tcpForwards))
	for _, f := range e.tcpForwards {
		tcpList = append(tcpList, f)
	}
	e.tcpForwards = make(map[string]*tcpForwarder)

	udpList := make([]*udpForwarder, 0, len(e.udpForwards))
	for _, f := range e.udpForwards {
		udpList = append(udpList, f)
	}
	e.udpForwards = make(map[uint16]*udpForwarder)
	e.mu.Unlock()

	for _, f := range tcpList {
		f.cancel()
		_ = f.listener.Close()
	}
	for _, f := range udpList {
		f.close()
	}
}

func (e *Engine) PingPeer(target string, timeoutMs int) PingSnapshot {
	if timeoutMs <= 0 {
		timeoutMs = 5000
	}
	if resolved, ok := e.ResolvePeer(target); ok {
		target = resolved
	} else {
		target = strings.Trim(strings.TrimSpace(target), "[]")
	}
	addr, err := netip.ParseAddr(target)
	if err != nil {
		return PingSnapshot{Error: fmt.Sprintf("invalid peer address: %s", target)}
	}

	e.mu.RLock()
	lc := e.lc
	parentCtx := e.ctx
	e.mu.RUnlock()
	if lc == nil || parentCtx == nil {
		return PingSnapshot{Error: "tailscale engine is not running"}
	}
	ctx, cancel := context.WithTimeout(parentCtx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	res, err := lc.Ping(ctx, addr, tailcfg.PingDisco)
	if err != nil {
		return PingSnapshot{Error: err.Error()}
	}
	if res.Err != "" {
		return PingSnapshot{Error: res.Err}
	}
	return PingSnapshot{
		OK:         true,
		Direct:     res.Endpoint != "",
		Endpoint:   res.Endpoint,
		DERPRegion: res.DERPRegionCode,
		LatencyMs:  res.LatencySeconds * 1000.0,
	}
}
