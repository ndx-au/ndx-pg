// SPDX-License-Identifier: Apache-2.0

// Package proxy forwards opaque PostgreSQL traffic over admitted NDX streams.
package proxy

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ndx-au/ndx-ip/core/identity"
	w "github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/overlay/service"
	"github.com/ndx-au/ndx-ip/overlay/transport"
	"github.com/ndx-au/ndx-pg/internal/stream"
	"github.com/ndx-au/ndx-pg/pgconn"
)

type SessionEvent struct {
	Opened               bool
	Peer                 string
	Capability           w.ID
	Generation           uint64
	ToUpstream, ToClient int64
}

type ServerConfig struct {
	Engine                        *transport.Engine
	Ref                           service.ServiceRef
	UpstreamNetwork, UpstreamAddr string
	AllowNonLoopbackUpstream      bool
	MaxConnections                int
	DialTimeout, IdleTimeout      time.Duration
	// OnSession may be called concurrently and should return promptly.
	OnSession func(SessionEvent)
}
type Server struct {
	dial func(context.Context, string, string) (net.Conn, error)
	cfg  ServerConfig
}

type BridgeConfig struct {
	Dialer         *pgconn.Dialer
	MaxConnections int
	DialTimeout    time.Duration
}
type ClientBridge struct{ cfg BridgeConfig }

func limits(n *int, d *time.Duration, seconds int) error {
	if *n < 0 || *d < 0 {
		return errors.New("invalid connection limit or timeout")
	}
	if *n == 0 {
		*n = 256
	}
	if *d == 0 {
		*d = time.Duration(seconds) * time.Second
	}
	return nil
}

// ValidateAddress requires literal TCP endpoints or absolute Unix paths.
func ValidateAddress(network, addr string, allowRemote bool) error {
	switch network {
	case "tcp":
		ap, err := netip.ParseAddrPort(addr)
		loopback := ap.Addr() == netip.AddrFrom4([4]byte{127, 0, 0, 1}) || ap.Addr() == netip.IPv6Loopback()
		if err == nil && ap.Port() != 0 && ap.Addr().Zone() == "" && (allowRemote || loopback) {
			return nil
		}
	case "unix":
		if filepath.IsAbs(addr) && !strings.ContainsRune(addr, 0) {
			return nil
		}
	}
	return errors.New("invalid or disallowed proxy address")
}

func NewServer(c ServerConfig) (*Server, error) {
	if c.Engine == nil || c.IdleTimeout < 0 || c.Ref.Provider == (w.ID{}) {
		return nil, errors.New("invalid server configuration")
	}
	if err := stream.Validate(c.Ref); err != nil {
		return nil, err
	}
	if err := ValidateAddress(c.UpstreamNetwork, c.UpstreamAddr, c.AllowNonLoopbackUpstream); err != nil {
		return nil, err
	}
	if err := limits(&c.MaxConnections, &c.DialTimeout, 10); err != nil {
		return nil, err
	}
	return &Server{cfg: c, dial: (&net.Dialer{}).DialContext}, nil
}

func NewClientBridge(c BridgeConfig) (*ClientBridge, error) {
	if c.Dialer == nil {
		return nil, errors.New("dialer required")
	}
	if err := limits(&c.MaxConnections, &c.DialTimeout, 15); err != nil {
		return nil, err
	}
	return &ClientBridge{c}, nil
}

func (s *Server) Serve(ctx context.Context) error {
	c := s.cfg
	l, err := c.Engine.ListenStream(c.Ref)
	if err != nil {
		return err
	}
	h := handler{limit: c.MaxConnections, timeout: c.DialTimeout, idle: c.IdleTimeout, report: c.OnSession}
	h.dial = func(ctx context.Context, conn net.Conn) (net.Conn, error) {
		if err := stream.Check(conn); err != nil {
			return nil, err
		}
		return s.dial(ctx, c.UpstreamNetwork, c.UpstreamAddr)
	}
	return h.serve(ctx, l, l.AcceptVerified)
}

func (b *ClientBridge) Serve(ctx context.Context, l net.Listener) error {
	if l == nil {
		return errors.New("listener required")
	}
	a := l.Addr()
	if err := ValidateAddress(a.Network(), a.String(), false); err != nil {
		return err
	}
	if a.Network() == "unix" {
		st, err := os.Lstat(a.String())
		if err != nil || st.Mode()&os.ModeSocket == 0 || st.Mode().Perm() != 0600 {
			return errors.New("private 0600 Unix socket required")
		}
	}
	h := handler{limit: b.cfg.MaxConnections, timeout: b.cfg.DialTimeout}
	dial := b.cfg.Dialer.DialFunc()
	h.dial = func(ctx context.Context, _ net.Conn) (net.Conn, error) { return dial(ctx, "", "") }
	return h.serve(ctx, l, func() (net.Conn, service.VerifiedService, error) {
		c, err := l.Accept()
		return c, service.VerifiedService{}, err
	})
}

type session struct{ in, out net.Conn }

// Disconnect the underlying tracked stream even if a TLS writer is blocked.
func disconnect(c net.Conn) {
	for c != nil {
		u, ok := c.(interface{ NetConn() net.Conn })
		if !ok {
			break
		}
		next := u.NetConn()
		if next == nil || next == c {
			break
		}
		c = next
	}
	if c != nil {
		c.Close()
	}
}

type handler struct {
	limit         int
	timeout, idle time.Duration
	report        func(SessionEvent)
	dial          func(context.Context, net.Conn) (net.Conn, error)
}

func (h handler) serve(parent context.Context, l net.Listener, accept func() (net.Conn, service.VerifiedService, error)) error {
	ctx, cancel := context.WithCancel(parent)
	slots := make(chan struct{}, h.limit)
	var wg sync.WaitGroup
	var mu sync.Mutex
	active := make(map[*session]struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		l.Close()
		mu.Lock()
		defer mu.Unlock()
		for s := range active {
			disconnect(s.in)
			disconnect(s.out)
		}
	}()
	defer func() { cancel(); <-stopped; wg.Wait() }()
	for {
		conn, v, err := accept()
		if ctx.Err() != nil {
			disconnect(conn)
			return nil
		}
		if err != nil {
			return err
		}
		select {
		case slots <- struct{}{}:
		default:
			disconnect(conn)
			continue
		}
		s := &session{in: conn}
		mu.Lock()
		active[s] = struct{}{}
		mu.Unlock()
		wg.Go(func() {
			defer func() {
				mu.Lock()
				delete(active, s)
				mu.Unlock()
				disconnect(s.in)
				disconnect(s.out)
				<-slots
			}()
			dc, stop := context.WithTimeout(ctx, h.timeout)
			out, err := h.dial(dc, conn)
			stop()
			if err != nil {
				return
			}
			mu.Lock()
			s.out = out
			mu.Unlock()
			if ctx.Err() != nil {
				return
			}
			ev := SessionEvent{Opened: true, Peer: identity.DeviceID(v.Peer.Device).String(), Capability: v.Capability, Generation: v.Generation}
			if h.report != nil {
				h.report(ev)
			}
			ev.ToUpstream, ev.ToClient = relay(conn, out, h.idle)
			ev.Opened = false
			if h.report != nil {
				h.report(ev)
			}
		})
	}
}

type activity struct {
	io.Reader
	timer *time.Timer
	idle  time.Duration
}

func (a activity) Read(p []byte) (int, error) {
	n, err := a.Reader.Read(p)
	if n > 0 {
		a.timer.Reset(a.idle)
	}
	return n, err
}

func relay(a, b net.Conn, idle time.Duration) (int64, int64) {
	closeBoth := sync.OnceFunc(func() { disconnect(a); disconnect(b) })
	var timer *time.Timer
	if idle > 0 {
		timer = time.AfterFunc(idle, closeBoth)
		defer timer.Stop()
	}
	pump := func(dst, src net.Conn) int64 {
		var r io.Reader = src
		if timer != nil {
			r = activity{r, timer, idle}
		}
		n, err := io.Copy(dst, r)
		if err == nil {
			if cw, ok := dst.(interface{ CloseWrite() error }); ok {
				cw.CloseWrite()
			}
		}
		closeBoth()
		return n
	}
	done := make(chan int64, 1)
	go func() { done <- pump(b, a) }()
	back := pump(a, b)
	return <-done, back
}
