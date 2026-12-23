// SPDX-License-Identifier: Apache-2.0
package proxy

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	pg "github.com/jackc/pgx/v5/pgconn"
	p "github.com/jackc/pgx/v5/pgproto3"
	"github.com/ndx-au/ndx-ip/core/identity"
	w "github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/enrollment"
	"github.com/ndx-au/ndx-ip/overlay/service"
	"github.com/ndx-au/ndx-ip/overlay/transport"
	"github.com/ndx-au/ndx-pg/pgconn"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func code(t *testing.T, err error, want w.Code) {
	t.Helper()
	var e *w.Error
	if !errors.As(err, &e) || e.Code != want {
		t.Fatalf("want %v, got %v", want, err)
	}
}
func wait[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case x := <-ch:
		return x
	case <-time.After(5 * time.Second):
		t.Fatal("timed out")
		panic("unreachable")
	}
}

// Each fixture has one outstanding query and one corresponding backend key.
type backend struct {
	accepted                            atomic.Int32
	started, cancel, terminated, closed chan struct{}
}

func (b *backend) serve(c net.Conn) {
	defer c.Close()
	proto := p.NewBackend(c, c)
	first, err := proto.ReceiveStartupMessage()
	if err != nil {
		return
	}
	key := []byte{1, 2, 3, 4}
	switch m := first.(type) {
	case *p.CancelRequest:
		if m.ProcessID == 42 && bytes.Equal(m.SecretKey, key) {
			b.cancel <- struct{}{}
		}
		return
	case *p.StartupMessage:
		if m.ProtocolVersion != p.ProtocolVersion30 {
			return
		}
	default:
		return
	}
	defer func() { b.closed <- struct{}{} }()
	ready := &p.ReadyForQuery{TxStatus: 'I'}
	proto.Send(&p.AuthenticationOk{})
	proto.Send(&p.ParameterStatus{Name: "standard_conforming_strings", Value: "on"})
	proto.Send(&p.ParameterStatus{Name: "client_encoding", Value: "UTF8"})
	proto.Send(&p.BackendKeyData{ProcessID: 42, SecretKey: key})
	proto.Send(ready)
	if proto.Flush() != nil {
		return
	}
	fields := &p.RowDescription{Fields: []p.FieldDescription{{Name: []byte("value"), DataTypeOID: 25, DataTypeSize: -1, TypeModifier: -1}}}
	row := func(value []byte) {
		proto.Send(&p.DataRow{Values: [][]byte{value}})
		proto.Send(&p.CommandComplete{CommandTag: []byte("SELECT 1")})
	}
	var bound []byte
	for {
		msg, err := proto.Receive()
		if err != nil {
			return
		}
		switch m := msg.(type) {
		case *p.Query:
			switch m.String {
			case "select pg_sleep(60)":
				b.started <- struct{}{}
				select {
				case <-b.cancel:
				case <-time.After(10 * time.Second):
					return
				}
				proto.Send(&p.ErrorResponse{Severity: "ERROR", Code: "57014", Message: "cancelled"})
			case "select 'simple'":
				proto.Send(fields)
				row([]byte("simple"))
			default:
				return
			}
			proto.Send(ready)
		case *p.Parse:
			if m.Query != "select $1::text" {
				return
			}
			proto.Send(&p.ParseComplete{})
		case *p.Bind:
			if len(m.Parameters) != 1 {
				return
			}
			bound = bytes.Clone(m.Parameters[0])
			proto.Send(&p.BindComplete{})
		case *p.Describe:
			if m.ObjectType == 'S' {
				proto.Send(&p.ParameterDescription{ParameterOIDs: []uint32{25}})
			}
			proto.Send(fields)
		case *p.Execute:
			row(bound)
		case *p.Sync:
			proto.Send(ready)
		case *p.Flush:
		case *p.Terminate:
			b.terminated <- struct{}{}
			return
		default:
			return
		}
		if proto.Flush() != nil {
			return
		}
	}
}

type fixture struct {
	n                     *enrollment.Network
	start                 uint64
	raw                   []byte
	ids                   [3]w.ID
	client, server, other *transport.Engine
	ref                   service.ServiceRef
	d                     *pgconn.Dialer
	db                    *backend
	events                chan SessionEvent
	stop                  context.CancelFunc
}

func pipe(t *testing.T) (*os.File, *os.File) { r, w, err := os.Pipe(); check(t, err); return r, w }
func setup(t *testing.T, udp bool, limit int) *fixture {
	t.Helper()
	f := &fixture{start: uint64(time.Now().Unix()) - 10, events: make(chan SessionEvent, 32)}
	n, err := enrollment.Init(f.start)
	check(t, err)
	f.n = n
	for i, label := range []w.Token{"client", "provider", "other"} {
		id, err := n.Enroll("default", label, f.start)
		check(t, err)
		f.ids[i] = w.ID(id)
	}
	check(t, n.AddServiceSpec("provider", "postgres", 5432, w.Verbs{"connect"}, 1, f.start))
	check(t, n.GrantServiceSpec("client", "provider", "postgres", w.Verbs{"connect"}, 1, f.start))
	f.raw, err = n.Build(f.start)
	check(t, err)
	open := func(i int, bind *transport.LocalBind, ep netip.AddrPort) *transport.Engine {
		node := n.Nodes[i]
		cfg := transport.Config{Device: f.ids[i], WG: node.WG, TLS: node.TLS, Pin: n.Pin, Bind: bind}
		if ep.IsValid() {
			cfg.Endpoints = map[w.ID]netip.AddrPort{f.ids[1-i]: ep}
		}
		e, err := transport.Open(cfg, f.raw)
		if udp && (errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES)) {
			t.Skip(err)
		}
		check(t, err)
		t.Cleanup(func() { e.Close() })
		return e
	}
	if udp {
		bind := &transport.LocalBind{}
		f.server = open(1, bind, netip.AddrPort{})
		f.client = open(0, &transport.LocalBind{}, bind.Endpoint())
	} else {
		a, b := pipe(t)
		c, d := pipe(t)
		left, right := transport.PipeBind(a, d), transport.PipeBind(c, b)
		f.client = open(0, left, right.Endpoint())
		f.server = open(1, right, left.Endpoint())
	}
	f.other = open(2, transport.PipeBind(pipe(t)), netip.AddrPort{})
	f.ref = service.ServiceRef{Provider: f.ids[1], Name: "postgres", Action: "connect", Class: 1, Port: 5432, Protocol: 6}
	f.d, err = pgconn.NewDialer(pgconn.Config{Engine: f.client, Target: "provider.default.ndx.internal"})
	check(t, err)
	db := &backend{started: make(chan struct{}, 8), cancel: make(chan struct{}, 8), closed: make(chan struct{}, 8), terminated: make(chan struct{}, 8)}
	f.db = db
	addr := filepath.Join(t.TempDir(), "db")
	ln, err := net.Listen("unix", addr)
	memory := errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES)
	if !memory {
		check(t, err)
		t.Cleanup(func() { ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				db.accepted.Add(1)
				go db.serve(c)
			}
		}()
	}
	s, err := NewServer(ServerConfig{Engine: f.server, Ref: f.ref, UpstreamNetwork: "unix", UpstreamAddr: addr, MaxConnections: limit, OnSession: func(e SessionEvent) { f.events <- e }})
	check(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	if memory {
		s.dial = func(context.Context, string, string) (net.Conn, error) {
			a, b := net.Pipe()
			db.accepted.Add(1)
			go db.serve(b)
			return a, nil
		}
	}
	f.stop = cancel
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	t.Cleanup(func() { cancel(); check(t, wait(t, done)) })
	return f
}

const dsn = "user=test dbname=test sslmode=disable host=127.0.0.1"

func direct(ctx context.Context, d *pgconn.Dialer) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.DialFunc = d.DialFunc()
	return pgx.ConnectConfig(ctx, cfg)
}

type pipeListener struct {
	incoming chan net.Conn
	done     chan struct{}
}

func (l *pipeListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5432} }
func (l *pipeListener) Close() error   { close(l.done); return nil }
func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.incoming:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *pipeListener) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	a, b := net.Pipe()
	select {
	case l.incoming <- b:
		return a, nil
	case <-ctx.Done():
		a.Close()
		b.Close()
		return nil, ctx.Err()
	}
}
func bridge(ctx context.Context, t *testing.T, f *fixture, path string) (*pgx.Conn, error) {
	tcp := path == "tcp"
	dir := t.TempDir()
	network, addr := "unix", filepath.Join(dir, ".s.PGSQL.5432")
	if tcp {
		network, addr = "tcp", "127.0.0.1:0"
	}
	var l net.Listener
	var err error
	pl := &pipeListener{make(chan net.Conn), make(chan struct{})}
	if path == "pipe" {
		l = pl
	} else {
		l, err = net.Listen(network, addr)
	}
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		t.Skip(err)
	}
	check(t, err)
	if path == "unix" {
		check(t, os.Chmod(addr, 0600))
	}
	d, err := pgconn.NewDialer(pgconn.Config{Engine: f.client, Target: identity.DeviceID(f.ids[1]).String()})
	check(t, err)
	b, err := NewClientBridge(BridgeConfig{Dialer: d})
	check(t, err)
	serveCtx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- b.Serve(serveCtx, l) }()
	t.Cleanup(func() { cancel(); check(t, wait(t, done)) })
	if path == "pipe" {
		cfg, err := pgx.ParseConfig(dsn)
		check(t, err)
		cfg.DialFunc = pl.dial
		return pgx.ConnectConfig(ctx, cfg)
	}
	if tcp {
		return pgx.Connect(ctx, fmt.Sprintf("%s port=%d", dsn, l.Addr().(*net.TCPAddr).Port))
	}
	return pgx.Connect(ctx, "user=test dbname=test sslmode=disable port=5432 host="+dir)
}
func exercise(t *testing.T, udp bool, path string) {
	f := setup(t, udp, 0)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var c *pgx.Conn
	var err error
	if path == "direct" {
		c, err = direct(ctx, f.d)
		check(t, err)
		state := c.PgConn().Conn().(interface{ ConnectionState() tls.ConnectionState }).ConnectionState()
		if state.CurveID != tls.X25519MLKEM768 || state.NegotiatedProtocol != transport.StreamALPN || state.Version != tls.VersionTLS13 || state.DidResume {
			t.Fatal("unexpected TLS")
		}
	} else {
		c, err = bridge(ctx, t, f, path)
		check(t, err)
	}
	defer c.Close(ctx)
	opened := wait(t, f.events)
	if !opened.Opened || opened.Peer != identity.DeviceID(f.ids[0]).String() || opened.Generation == 0 || opened.Capability == (w.ID{}) {
		t.Fatal(opened)
	}
	var value string
	check(t, c.QueryRow(ctx, "select 'simple'", pgx.QueryExecModeSimpleProtocol).Scan(&value))
	if value != "simple" {
		t.Fatal(value)
	}
	check(t, c.QueryRow(ctx, "select $1::text", "extended").Scan(&value))
	if value != "extended" {
		t.Fatal(value)
	}
	done := make(chan error, 1)
	go func() { _, err := c.Exec(ctx, "select pg_sleep(60)", pgx.QueryExecModeSimpleProtocol); done <- err }()
	wait(t, f.db.started)
	check(t, c.PgConn().CancelRequest(ctx))
	var pe *pg.PgError
	if err := wait(t, done); !errors.As(err, &pe) || pe.Code != "57014" {
		t.Fatalf("cancellation: %v", err)
	}
	check(t, c.Close(ctx))
	wait(t, f.db.terminated)
	if f.db.accepted.Load() != 2 {
		t.Fatal("expected separate cancellation stream")
	}
	var bytesCopied bool
	for range 3 {
		ev := wait(t, f.events)
		if !ev.Opened && ev.ToClient > 0 && ev.ToUpstream > 0 {
			bytesCopied = true
		}
	}
	if !bytesCopied {
		t.Fatal("missing session byte counts")
	}
}
func TestPostgres(t *testing.T) {
	for _, udp := range []bool{false, true} {
		for _, path := range []string{"direct", "pipe", "unix", "tcp"} {
			t.Run(fmt.Sprintf("udp=%t/%s", udp, path), func(t *testing.T) { exercise(t, udp, path) })
		}
	}
}

func TestAdmission(t *testing.T) {
	f := setup(t, false, 0)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, _, err := f.other.DialStream(ctx, f.ref)
	code(t, err, w.DENIED)
	reverse := f.ref
	reverse.Provider = f.ids[0]
	_, _, err = f.server.DialStream(ctx, reverse)
	code(t, err, w.DENIED)
	_, _, err = f.client.Dial(ctx, f.ref)
	code(t, err, w.POLICY)
	if f.db.accepted.Load() != 0 {
		t.Fatal("unauthorized upstream connection")
	}
}

func TestRevocation(t *testing.T) {
	t.Run("direct", func(t *testing.T) { revoke(t, false) })
	t.Run("bridge", func(t *testing.T) { revoke(t, true) })
}
func revoke(t *testing.T, bridged bool) {
	f := setup(t, false, 0)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var c *pgx.Conn
	var err error
	if bridged {
		c, err = bridge(ctx, t, f, "pipe")
	} else {
		c, err = direct(ctx, f.d)
	}
	check(t, err)
	defer c.Close(ctx)
	generation := f.server.Snapshot().Generation()
	check(t, f.n.Revoke(f.ids[0]))
	next, err := f.n.Build(f.start + 1)
	check(t, err)
	check(t, f.server.ApplyBundle(next))
	wait(t, f.db.closed)
	if f.server.Snapshot().Generation() != generation+1 {
		t.Fatal("generation did not advance")
	}
	code(t, f.server.ApplyBundle(f.raw), w.ROLLBACK)
	if err := f.client.ApplyBundle(next); err != nil {
		code(t, err, w.REVOKED)
	}
	raw := c.PgConn().Conn()
	raw.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := raw.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("active session survived revocation")
	}
	if _, err = direct(ctx, f.d); err == nil || ctx.Err() != nil {
		t.Fatal("reconnected after revocation")
	}
	if f.db.accepted.Load() != 1 {
		t.Fatal("unexpected upstream dial")
	}
}

func TestLimitAndShutdown(t *testing.T) {
	f := setup(t, false, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	c, err := direct(ctx, f.d)
	check(t, err)
	defer c.Close(ctx)
	if _, err = direct(ctx, f.d); err == nil || ctx.Err() != nil {
		t.Fatal("limit did not reject promptly")
	}
	f.stop()
	wait(t, f.db.closed)
	if f.db.accepted.Load() != 1 {
		t.Fatal("excess connection reached upstream")
	}
}

func TestAddress(t *testing.T) {
	for _, addr := range []string{"localhost:5432", "127.0.0.2:5432", "0.0.0.0:5432", "[::]:5432", "127.0.0.1:0", "127.0.0.1:65536", "[::1%bad]:5432"} {
		if ValidateAddress("tcp", addr, false) == nil {
			t.Fatal(addr)
		}
	}
	if ValidateAddress("unix", "relative", true) == nil {
		t.Fatal("relative socket")
	}
	check(t, ValidateAddress("tcp", "192.0.2.1:5432", true))
	check(t, ValidateAddress("tcp", "[::1]:5432", false))
}

func TestIdleTimeout(t *testing.T) {
	a, b := net.Pipe()
	c, d := net.Pipe()
	defer a.Close()
	defer d.Close()
	done := make(chan struct{})
	go func() { relay(b, c, 30*time.Millisecond); close(done) }()
	wait(t, done)
	for _, conn := range []net.Conn{a, d} {
		if _, err := conn.Read(make([]byte, 1)); err == nil {
			t.Fatal("idle stream open")
		}
	}
}

func TestUpstreamGuard(t *testing.T) {
	cfg := ServerConfig{Engine: new(transport.Engine), Ref: service.ServiceRef{Provider: w.ID{1}, Protocol: 6, Name: "postgres", Action: "connect", Port: 5432, Class: 1}, UpstreamNetwork: "tcp", UpstreamAddr: "192.0.2.1:5432"}
	if _, err := NewServer(cfg); err == nil {
		t.Fatal("non-loopback upstream allowed")
	}
	cfg.AllowNonLoopbackUpstream = true
	_, err := NewServer(cfg)
	check(t, err)
	cfg.UpstreamNetwork = "unix"
	if _, err = NewServer(cfg); err == nil {
		t.Fatal("relative path allowed")
	}
}
