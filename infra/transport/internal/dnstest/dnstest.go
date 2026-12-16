// Package dnstest runs a DNS server for tests.
package dnstest

import (
	"context"
	"encoding/binary"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const (
	typeA    = 1
	typeAAAA = 28
	nxDomain = 3
)

// Server answers A and AAAA queries from a table; a missing name gets NXDOMAIN.
type Server struct {
	resolver *net.Resolver
	queries  atomic.Int64

	mu   sync.Mutex
	zone map[string][]string
}

func New(tb testing.TB, zone map[string][]string) *Server {
	tb.Helper()

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		tb.Fatalf("dnstest: %v", err)
	}

	s := &Server{zone: maps.Clone(zone)}
	if s.zone == nil {
		s.zone = make(map[string][]string)
	}

	done := make(chan struct{})

	go func() {
		defer close(done)

		buf := make([]byte, 512)

		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}

			s.queries.Add(1)

			if resp := s.answer(buf[:n]); resp != nil {
				_, _ = pc.WriteTo(resp, from)
			}
		}
	}()

	tb.Cleanup(func() {
		_ = pc.Close()

		<-done
	})

	s.resolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer

			return d.DialContext(ctx, "udp", pc.LocalAddr().String())
		},
	}

	return s
}

func (s *Server) Resolver() *net.Resolver { return s.resolver }

func (s *Server) Queries() int64 { return s.queries.Load() }

func (s *Server) Set(name string, addrs ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.zone[name] = slices.Clone(addrs)
}

func (s *Server) lookup(name string) ([]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	addrs, ok := s.zone[name]

	return addrs, ok
}

func (s *Server) answer(q []byte) []byte {
	if len(q) < 12 {
		return nil
	}

	i := 12

	var labels []string

	for i < len(q) && q[i] != 0 {
		l := int(q[i])
		if i+1+l > len(q) {
			return nil
		}

		labels = append(labels, string(q[i+1:i+1+l]))
		i += 1 + l
	}

	end := i + 1 + 4
	if end > len(q) {
		return nil
	}

	qtype := binary.BigEndian.Uint16(q[i+1:])
	addrs, ok := s.lookup(strings.ToLower(strings.Join(labels, ".")))

	resp := make([]byte, 0, 512)
	resp = append(resp, q[0], q[1])

	flags := uint16(0x8180)
	if !ok {
		flags |= nxDomain
	}

	var rdata [][]byte

	for _, a := range addrs {
		addr := netip.MustParseAddr(a)
		switch {
		case addr.Is4() && qtype == typeA:
			b := addr.As4()
			rdata = append(rdata, b[:])
		case addr.Is6() && qtype == typeAAAA:
			b := addr.As16()
			rdata = append(rdata, b[:])
		}
	}

	resp = binary.BigEndian.AppendUint16(resp, flags)
	resp = binary.BigEndian.AppendUint16(resp, 1)
	resp = binary.BigEndian.AppendUint16(resp, uint16(len(rdata)))
	resp = append(resp, 0, 0, 0, 0)
	resp = append(resp, q[12:end]...)

	for _, r := range rdata {
		resp = append(resp, 0xC0, 0x0C)
		resp = binary.BigEndian.AppendUint16(resp, qtype)
		resp = binary.BigEndian.AppendUint16(resp, 1)
		resp = binary.BigEndian.AppendUint32(resp, 60)
		resp = binary.BigEndian.AppendUint16(resp, uint16(len(r)))
		resp = append(resp, r...)
	}

	return resp
}
