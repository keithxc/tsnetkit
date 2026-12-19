// SPDX-License-Identifier: GPL-3.0-or-later OR LicenseRef-TSNetKit-Commercial
package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"testing"
	"time"
)

func TestForwardTCPHalfCloseAndReuse(t *testing.T) {
	remoteLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer remoteLn.Close()
	remotePort := uint16(remoteLn.Addr().(*net.TCPAddr).Port)

	go func() {
		for {
			c, err := remoteLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				body, _ := io.ReadAll(conn)
				_, _ = conn.Write(append([]byte("ECHO:"), body...))
			}(c)
		}
	}()

	eng := NewEngine()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	eng.ctx = ctx
	eng.state = "Running"
	eng.peerIndex["test-peer"] = "127.0.0.1"
	eng.dial = func(dctx context.Context, network, address string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(dctx, network, address)
	}
	defer eng.CloseAllForwards()

	p1, err := eng.ForwardTCP("test-peer", remotePort)
	if err != nil || p1 == 0 {
		t.Fatalf("ForwardTCP failed: %v", err)
	}
	p2, err := eng.ForwardTCP("test-peer", remotePort)
	if err != nil || p2 != p1 {
		t.Fatalf("expected reused port %d, got %d (%v)", p1, p2, err)
	}

	conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", p1), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("hello-tsnet")); err != nil {
		t.Fatal(err)
	}
	if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	reply, err := io.ReadAll(conn)
	if err != nil {
		t.Fatal(err)
	}
	if string(reply) != "ECHO:hello-tsnet" {
		t.Fatalf("unexpected reply %q", string(reply))
	}
}

func TestOpenUDPForwardPreservesDatagrams(t *testing.T) {
	remoteConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer remoteConn.Close()
	remotePort := uint16(remoteConn.LocalAddr().(*net.UDPAddr).Port)

	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := remoteConn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = remoteConn.WriteToUDP(append([]byte("PONG:"), buf[:n]...), addr)
		}
	}()

	eng := NewEngine()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	eng.ctx = ctx
	eng.state = "Running"
	eng.peerIndex["100.64.0.42"] = "127.0.0.1"
	eng.dial = func(dctx context.Context, network, address string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(dctx, network, address)
	}
	defer eng.CloseAllForwards()

	localPort, err := eng.OpenUDPForward("100.64.0.42", remotePort)
	if err != nil || localPort == 0 {
		t.Fatalf("OpenUDPForward failed: %v", err)
	}

	client, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(localPort)})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(2 * time.Second))

	for i := 0; i < 10; i++ {
		payload := []byte(fmt.Sprintf("PING-%02d", i))
		if _, err := client.Write(payload); err != nil {
			t.Fatal(err)
		}
		reply := make([]byte, 2048)
		n, err := client.Read(reply)
		if err != nil {
			t.Fatal(err)
		}
		want := append([]byte("PONG:"), payload...)
		if !bytes.Equal(reply[:n], want) {
			t.Fatalf("datagram %d mismatch: got %q want %q", i, reply[:n], want)
		}
	}
	eng.CloseUDPForward(localPort)
}

func TestInboundTCPListenerForwardsBidirectionally(t *testing.T) {
	localSrv, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer localSrv.Close()
	localPort := uint16(localSrv.Addr().(*net.TCPAddr).Port)

	go func() {
		for {
			c, err := localSrv.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				body, _ := io.ReadAll(conn)
				_, _ = conn.Write(append([]byte("INBOUND:"), body...))
			}(c)
		}
	}()

	var boundAddr string
	eng := NewEngine()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	eng.ctx = ctx
	eng.state = "Running"
	eng.listenTCP = func(network, addr string) (net.Listener, error) {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err == nil {
			boundAddr = ln.Addr().String()
		}
		return ln, err
	}
	defer eng.CloseAllListeners()

	if err := eng.ListenTCP(48995, "127.0.0.1", localPort); err != nil {
		t.Fatalf("ListenTCP failed: %v", err)
	}
	// Idempotent call with identical target must succeed.
	if err := eng.ListenTCP(48995, "127.0.0.1", localPort); err != nil {
		t.Fatalf("idempotent ListenTCP failed: %v", err)
	}

	c, err := net.DialTimeout("tcp4", boundAddr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = c.Write([]byte("silex-sync"))
	_ = c.(*net.TCPConn).CloseWrite()
	got, err := io.ReadAll(c)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "INBOUND:silex-sync" {
		t.Fatalf("unexpected inbound reply: %q", string(got))
	}
}

func TestInboundUDPListenerIsolatesMultiplePeers(t *testing.T) {
	localSrv, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer localSrv.Close()
	localPort := uint16(localSrv.LocalAddr().(*net.UDPAddr).Port)

	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := localSrv.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = localSrv.WriteToUDP(append([]byte("UDP-OK:"), buf[:n]...), addr)
		}
	}()

	var tsUDPAddr *net.UDPAddr
	eng := NewEngine()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	eng.ctx = ctx
	eng.state = "Running"
	eng.listenUDP = func(network, addr string) (net.PacketConn, error) {
		pc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
		if err == nil {
			tsUDPAddr = pc.LocalAddr().(*net.UDPAddr)
		}
		return pc, err
	}
	defer eng.CloseAllListeners()

	if err := eng.ListenUDP(48998, "127.0.0.1", localPort); err != nil {
		t.Fatalf("ListenUDP failed: %v", err)
	}

	c1, err := net.DialUDP("udp4", nil, tsUDPAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer c1.Close()
	c2, err := net.DialUDP("udp4", nil, tsUDPAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	_ = c1.SetDeadline(time.Now().Add(2 * time.Second))
	_ = c2.SetDeadline(time.Now().Add(2 * time.Second))

	_, _ = c1.Write([]byte("client-1"))
	_, _ = c2.Write([]byte("client-2"))

	b1 := make([]byte, 128)
	n1, err := c1.Read(b1)
	if err != nil || string(b1[:n1]) != "UDP-OK:client-1" {
		t.Fatalf("client 1 reply mismatch: %q (%v)", string(b1[:n1]), err)
	}
	b2 := make([]byte, 128)
	n2, err := c2.Read(b2)
	if err != nil || string(b2[:n2]) != "UDP-OK:client-2" {
		t.Fatalf("client 2 reply mismatch: %q (%v)", string(b2[:n2]), err)
	}
}

func TestPeerRouteEmbeddedDirectAndRelayAndLAN(t *testing.T) {
	eng := NewEngine()
	eng.state = "Running"
	eng.lastStatusRefresh = time.Now()
	eng.peerIndex["peer-direct"] = "100.64.0.41"
	eng.peerIndex["100.64.0.41"] = "100.64.0.41"
	eng.peerIndex["peer-relay"] = "100.64.0.42"
	eng.peerIndex["100.64.0.42"] = "100.64.0.42"
	eng.peers = []PeerSnapshot{
		{Name: "peer-direct", IP: "100.64.0.41", IPs: []string{"100.64.0.41"}, Online: true, Active: true, Direct: true, CurAddr: "198.51.100.10:41641", Relay: "hkg"},
		{Name: "peer-relay", IP: "100.64.0.42", IPs: []string{"100.64.0.42"}, Online: true, Active: true, Direct: false, Relay: "hkg"},
	}

	r1 := eng.PeerRoute("100.64.0.41:48989")
	if !r1.Found || r1.Source != "embedded" || !r1.Direct || r1.Label != "Tailscale Direct" {
		t.Fatalf("unexpected direct route: %+v", r1)
	}
	r2 := eng.PeerRoute("peer-relay")
	if !r2.Found || r2.Source != "embedded" || r2.Direct || r2.Relay != "hkg" || r2.Label != "Tailscale Relay (hkg)" {
		t.Fatalf("unexpected relay route: %+v", r2)
	}
	r3 := eng.PeerRoute("192.0.2.50:48995")
	if !r3.Found || r3.Source != "direct" || !r3.Direct || r3.Label != "Direct" {
		t.Fatalf("unexpected LAN route: %+v", r3)
	}
}

func TestDetectSystemTailscaleRuns(t *testing.T) {
	info := DetectSystemTailscale()
	t.Logf("system tailscale detected=%v iface=%s v4=%s v6=%s reason=%s",
		info.Active, info.Interface, info.IPv4, info.IPv6, info.Reason)
}
