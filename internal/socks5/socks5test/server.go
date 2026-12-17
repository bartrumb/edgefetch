// Package socks5test provides a minimal in-process RFC 1928 / RFC 1929 SOCKS5 server for tests.
//
// It listens on loopback, records every CONNECT request it receives, and either relays to the requested target or
// answers with a configured failure code. Domain-name targets (`socks5h`) resolve through a fixed in-memory table,
// so tests never touch real DNS or the internet.
package socks5test

import (
	"io"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"testing"
)

// Request is one CONNECT request seen by the server.
type Request struct {
	// Domain is true when the client sent ATYP DOMAINNAME (remote DNS).
	Domain bool
	// Host is the requested IP literal or domain name.
	Host string
	Port int
}

// Server is an in-process SOCKS5 proxy.
type Server struct {
	// User and Pass, when User is non-empty, require RFC 1929 username/password authentication.
	User, Pass string
	// Hosts maps domain names to the address they resolve to at the proxy (remote DNS).
	Hosts map[string]string
	// Reply, when non-zero, answers every CONNECT with this SOCKS reply code instead of relaying.
	Reply byte
	// Stall makes the server accept connections and never answer (handshake timeout tests).
	Stall bool

	ln       net.Listener
	mu       sync.Mutex
	requests []Request
	accepts  int
	authFail int
	wg       sync.WaitGroup
	conns    map[net.Conn]struct{}
}

// Start listens on 127.0.0.1:0 and serves until the test ends.
func (s *Server) Start(t testing.TB) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("socks5test listen: %v", err)
	}
	s.ln = ln
	s.conns = make(map[net.Conn]struct{})
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.accepts++
			s.conns[c] = struct{}{}
			s.mu.Unlock()
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				s.serve(c)
			}()
		}
	}()
	t.Cleanup(s.Close)
}

// Close stops the listener and all open connections.
func (s *Server) Close() {
	if s.ln == nil {
		return
	}
	_ = s.ln.Close()
	s.mu.Lock()
	for c := range s.conns {
		_ = c.Close()
	}
	s.mu.Unlock()
	s.wg.Wait()
}

// Addr returns the server's `127.0.0.1:port`.
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Requests returns a copy of the CONNECT requests received so far.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// Accepts returns how many TCP connections the server accepted.
func (s *Server) Accepts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.accepts
}

// AuthFailures returns how many RFC 1929 authentications were rejected.
func (s *Server) AuthFailures() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.authFail
}

func (s *Server) forget(c net.Conn) {
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
	_ = c.Close()
}

func (s *Server) serve(c net.Conn) {
	defer s.forget(c)
	if s.Stall {
		_, _ = io.Copy(io.Discard, c)
		return
	}
	var hdr [2]byte
	if _, err := io.ReadFull(c, hdr[:]); err != nil || hdr[0] != 5 {
		return
	}
	methods := make([]byte, hdr[1])
	if _, err := io.ReadFull(c, methods); err != nil {
		return
	}
	want := byte(0x00)
	if s.User != "" {
		want = 0x02
	}
	offered := false
	for _, m := range methods {
		if m == want {
			offered = true
		}
	}
	if !offered {
		_, _ = c.Write([]byte{5, 0xFF})
		return
	}
	_, _ = c.Write([]byte{5, want})
	if want == 0x02 {
		var vl [2]byte
		if _, err := io.ReadFull(c, vl[:]); err != nil {
			return
		}
		user := make([]byte, vl[1])
		if _, err := io.ReadFull(c, user); err != nil {
			return
		}
		var pl [1]byte
		if _, err := io.ReadFull(c, pl[:]); err != nil {
			return
		}
		pass := make([]byte, pl[0])
		if _, err := io.ReadFull(c, pass); err != nil {
			return
		}
		if string(user) != s.User || string(pass) != s.Pass {
			s.mu.Lock()
			s.authFail++
			s.mu.Unlock()
			_, _ = c.Write([]byte{1, 1})
			return
		}
		_, _ = c.Write([]byte{1, 0})
	}

	var req [4]byte
	if _, err := io.ReadFull(c, req[:]); err != nil || req[0] != 5 || req[1] != 1 {
		return
	}
	r := Request{}
	switch req[3] {
	case 1, 4:
		n := 4
		if req[3] == 4 {
			n = 16
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		a, _ := netip.AddrFromSlice(b)
		r.Host = a.String()
	case 3:
		var l [1]byte
		if _, err := io.ReadFull(c, l[:]); err != nil {
			return
		}
		b := make([]byte, l[0])
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		r.Domain, r.Host = true, string(b)
	default:
		return
	}
	var pb [2]byte
	if _, err := io.ReadFull(c, pb[:]); err != nil {
		return
	}
	r.Port = int(pb[0])<<8 | int(pb[1])
	s.mu.Lock()
	s.requests = append(s.requests, r)
	s.mu.Unlock()

	reply := func(code byte) { _, _ = c.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0}) }
	if s.Reply != 0 {
		reply(s.Reply)
		return
	}
	host := r.Host
	if r.Domain {
		mapped, ok := s.Hosts[host]
		if !ok {
			reply(0x04) // host unreachable
			return
		}
		host = mapped
	}
	up, err := net.Dial("tcp", net.JoinHostPort(host, strconv.Itoa(r.Port)))
	if err != nil {
		reply(0x05)
		return
	}
	s.mu.Lock()
	s.conns[up] = struct{}{}
	s.mu.Unlock()
	defer s.forget(up)
	reply(0x00)
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(up, c); done <- struct{}{} }()
	go func() { _, _ = io.Copy(c, up); done <- struct{}{} }()
	<-done
}
