// SPDX-License-Identifier: GPL-3.0-or-later OR LicenseRef-TSNetKit-Commercial
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type listenTCPFunc func(network, addr string) (net.Listener, error)
type listenUDPFunc func(network, addr string) (net.PacketConn, error)

type tcpInboundListener struct {
	tsPort      uint16
	localTarget string
	listener    net.Listener
	cancel      context.CancelFunc
}

type udpInboundSession struct {
	peerAddr   net.Addr
	localConn  *net.UDPConn
	lastActive atomic.Int64
	closed     atomic.Bool
}

func (s *udpInboundSession) close() {
	if s.closed.CompareAndSwap(false, true) {
		_ = s.localConn.Close()
	}
}

type udpInboundListener struct {
	tsPort      uint16
	localTarget string
	localAddr   *net.UDPAddr
	packetConn  net.PacketConn
	cancel      context.CancelFunc
	mu          sync.Mutex
	sessions    map[string]*udpInboundSession
	closed      atomic.Bool
}

func (l *udpInboundListener) close() {
	if !l.closed.CompareAndSwap(false, true) {
		return
	}
	l.cancel()
	_ = l.packetConn.Close()
	l.mu.Lock()
	sessions := make([]*udpInboundSession, 0, len(l.sessions))
	for _, s := range l.sessions {
		sessions = append(sessions, s)
	}
	l.sessions = make(map[string]*udpInboundSession)
	l.mu.Unlock()
	for _, s := range sessions {
		s.close()
	}
}

func normalizeLocalTarget(localHost string, localPort uint16) (string, error) {
	if localPort == 0 {
		return "", errors.New("localPort must be non-zero")
	}
	host := strings.Trim(strings.TrimSpace(localHost), "[]")
	if host == "" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, strconv.Itoa(int(localPort))), nil
}

// ListenTCP accepts incoming tailnet TCP connections on tsPort and forwards
// them to localHost:localPort (defaulting localHost to 127.0.0.1).
func (e *Engine) ListenTCP(tsPort uint16, localHost string, localPort uint16) error {
	if tsPort == 0 {
		return errors.New("tsPort must be non-zero")
	}
	localTarget, err := normalizeLocalTarget(localHost, localPort)
	if err != nil {
		return err
	}

	e.mu.Lock()
	if existing, ok := e.tcpListeners[tsPort]; ok {
		if existing.localTarget == localTarget {
			e.mu.Unlock()
			return nil
		}
		delete(e.tcpListeners, tsPort)
		e.mu.Unlock()
		existing.cancel()
		_ = existing.listener.Close()
		e.mu.Lock()
	}
	listenFn := e.listenTCP
	parentCtx := e.ctx
	e.mu.Unlock()

	if listenFn == nil || parentCtx == nil {
		return errors.New("tailscale engine is not running")
	}

	ln, err := listenFn("tcp", fmt.Sprintf(":%d", tsPort))
	if err != nil {
		return err
	}

	lnCtx, cancel := context.WithCancel(parentCtx)
	entry := &tcpInboundListener{
		tsPort:      tsPort,
		localTarget: localTarget,
		listener:    ln,
		cancel:      cancel,
	}

	e.mu.Lock()
	if e.ctx == nil {
		e.mu.Unlock()
		cancel()
		_ = ln.Close()
		return errors.New("tailscale engine stopped")
	}
	if prev, ok := e.tcpListeners[tsPort]; ok {
		delete(e.tcpListeners, tsPort)
		prev.cancel()
		_ = prev.listener.Close()
	}
	e.tcpListeners[tsPort] = entry
	e.mu.Unlock()

	go runInboundTCPListener(lnCtx, entry)
	return nil
}

func runInboundTCPListener(ctx context.Context, entry *tcpInboundListener) {
	for {
		remoteConn, err := entry.listener.Accept()
		if err != nil {
			return
		}
		go proxyInboundTCPConn(ctx, remoteConn, entry.localTarget)
	}
}

func proxyInboundTCPConn(ctx context.Context, remoteConn net.Conn, localTarget string) {
	defer remoteConn.Close()
	dialer := net.Dialer{Timeout: 5 * time.Second}
	localConn, err := dialer.DialContext(ctx, "tcp", localTarget)
	if err != nil {
		return
	}
	defer localConn.Close()
	if tc, ok := localConn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}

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
	go copyDir(localConn, remoteConn)
	go copyDir(remoteConn, localConn)
	wg.Wait()
}

func (e *Engine) CloseTCPListener(tsPort uint16) {
	e.mu.Lock()
	entry := e.tcpListeners[tsPort]
	delete(e.tcpListeners, tsPort)
	e.mu.Unlock()
	if entry != nil {
		entry.cancel()
		_ = entry.listener.Close()
	}
}

// ListenUDP accepts incoming tailnet UDP datagrams on tsPort and reverse-forwards
// them to localHost:localPort with isolated per-peer local UDP NAT sockets.
func (e *Engine) ListenUDP(tsPort uint16, localHost string, localPort uint16) error {
	if tsPort == 0 {
		return errors.New("tsPort must be non-zero")
	}
	localTarget, err := normalizeLocalTarget(localHost, localPort)
	if err != nil {
		return err
	}
	resolvedLocal, err := net.ResolveUDPAddr("udp", localTarget)
	if err != nil {
		return err
	}

	e.mu.Lock()
	if existing, ok := e.udpListeners[tsPort]; ok {
		if existing.localTarget == localTarget {
			e.mu.Unlock()
			return nil
		}
		delete(e.udpListeners, tsPort)
		e.mu.Unlock()
		existing.close()
		e.mu.Lock()
	}
	listenFn := e.listenUDP
	parentCtx := e.ctx
	e.mu.Unlock()

	if listenFn == nil || parentCtx == nil {
		return errors.New("tailscale engine is not running")
	}

	pc, err := listenFn("udp", fmt.Sprintf(":%d", tsPort))
	if err != nil {
		return err
	}

	lnCtx, cancel := context.WithCancel(parentCtx)
	entry := &udpInboundListener{
		tsPort:      tsPort,
		localTarget: localTarget,
		localAddr:   resolvedLocal,
		packetConn:  pc,
		cancel:      cancel,
		sessions:    make(map[string]*udpInboundSession),
	}

	e.mu.Lock()
	if e.ctx == nil {
		e.mu.Unlock()
		entry.close()
		return errors.New("tailscale engine stopped")
	}
	if prev, ok := e.udpListeners[tsPort]; ok {
		delete(e.udpListeners, tsPort)
		prev.close()
	}
	e.udpListeners[tsPort] = entry
	e.mu.Unlock()

	go runInboundUDPListener(lnCtx, entry)
	return nil
}

func runInboundUDPListener(ctx context.Context, entry *udpInboundListener) {
	defer entry.close()

	// Reap idle per-peer UDP NAT sessions every 15s (60s idle timeout).
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				cutoff := time.Now().Add(-60 * time.Second).UnixNano()
				entry.mu.Lock()
				var stale []*udpInboundSession
				for k, s := range entry.sessions {
					if s.lastActive.Load() < cutoff {
						stale = append(stale, s)
						delete(entry.sessions, k)
					}
				}
				entry.mu.Unlock()
				for _, s := range stale {
					s.close()
				}
			}
		}
	}()

	bufPtr := udpBufPool.Get().(*[]byte)
	defer udpBufPool.Put(bufPtr)
	buf := *bufPtr

	for {
		n, peerAddr, err := entry.packetConn.ReadFrom(buf)
		if err != nil {
			return
		}
		if n <= 0 || peerAddr == nil {
			continue
		}
		sess, err := entry.getOrOpenSession(peerAddr)
		if err != nil {
			continue
		}
		sess.lastActive.Store(time.Now().UnixNano())
		_, _ = sess.localConn.Write(buf[:n])
	}
}

func (l *udpInboundListener) getOrOpenSession(peerAddr net.Addr) (*udpInboundSession, error) {
	key := peerAddr.String()
	l.mu.Lock()
	if s, ok := l.sessions[key]; ok && !s.closed.Load() {
		l.mu.Unlock()
		return s, nil
	}
	l.mu.Unlock()

	localConn, err := net.DialUDP("udp", nil, l.localAddr)
	if err != nil {
		return nil, err
	}
	tuneUDPBuffers(localConn)

	sess := &udpInboundSession{
		peerAddr:  peerAddr,
		localConn: localConn,
	}
	sess.lastActive.Store(time.Now().UnixNano())

	l.mu.Lock()
	if l.closed.Load() {
		l.mu.Unlock()
		sess.close()
		return nil, errors.New("listener closed")
	}
	if existing, ok := l.sessions[key]; ok && !existing.closed.Load() {
		l.mu.Unlock()
		sess.close()
		return existing, nil
	}
	l.sessions[key] = sess
	l.mu.Unlock()

	// Local service -> remote tailnet peer
	go func() {
		defer func() {
			sess.close()
			l.mu.Lock()
			if l.sessions[key] == sess {
				delete(l.sessions, key)
			}
			l.mu.Unlock()
		}()
		bufPtr := udpBufPool.Get().(*[]byte)
		defer udpBufPool.Put(bufPtr)
		buf := *bufPtr
		for {
			n, err := sess.localConn.Read(buf)
			if err != nil {
				return
			}
			if n <= 0 {
				continue
			}
			sess.lastActive.Store(time.Now().UnixNano())
			if _, err := l.packetConn.WriteTo(buf[:n], sess.peerAddr); err != nil {
				if l.closed.Load() {
					return
				}
			}
		}
	}()

	return sess, nil
}

func (e *Engine) CloseUDPListener(tsPort uint16) {
	e.mu.Lock()
	entry := e.udpListeners[tsPort]
	delete(e.udpListeners, tsPort)
	e.mu.Unlock()
	if entry != nil {
		entry.close()
	}
}

func (e *Engine) CloseAllListeners() {
	e.mu.Lock()
	tcpList := make([]*tcpInboundListener, 0, len(e.tcpListeners))
	for _, l := range e.tcpListeners {
		tcpList = append(tcpList, l)
	}
	e.tcpListeners = make(map[uint16]*tcpInboundListener)

	udpList := make([]*udpInboundListener, 0, len(e.udpListeners))
	for _, l := range e.udpListeners {
		udpList = append(udpList, l)
	}
	e.udpListeners = make(map[uint16]*udpInboundListener)
	e.mu.Unlock()

	for _, l := range tcpList {
		l.cancel()
		_ = l.listener.Close()
	}
	for _, l := range udpList {
		l.close()
	}
}
