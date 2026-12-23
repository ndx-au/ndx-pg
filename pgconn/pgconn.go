// SPDX-License-Identifier: Apache-2.0

// Package pgconn routes pgx connections and cancellations to a fixed NDX service.
package pgconn

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"reflect"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ndx-au/ndx-ip/core/identity"
	w "github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/overlay/admission"
	"github.com/ndx-au/ndx-ip/overlay/resolver"
	"github.com/ndx-au/ndx-ip/overlay/service"
	"github.com/ndx-au/ndx-ip/overlay/transport"
	"github.com/ndx-au/ndx-pg/internal/stream"
)

type StreamDialer interface {
	DialStream(context.Context, service.ServiceRef) (net.Conn, service.VerifiedService, error)
	Snapshot() *admission.Table
}

var _ StreamDialer = (*transport.Engine)(nil)

type Config struct {
	Engine          StreamDialer
	Target          string
	Service, Action w.Token
	Port            w.Port
	Class           w.Class
	Suffix          string
}

type Dialer struct {
	engine         StreamDialer
	ref            service.ServiceRef
	target, suffix string
}

func NewDialer(cfg Config) (*Dialer, error) {
	if cfg.Engine == nil || (reflect.ValueOf(cfg.Engine).Kind() == reflect.Pointer && reflect.ValueOf(cfg.Engine).IsNil()) {
		return nil, errors.New("engine required")
	}
	if cfg.Service == "" {
		cfg.Service = "postgres"
	}
	if cfg.Action == "" {
		cfg.Action = "connect"
	}
	if cfg.Port == 0 {
		cfg.Port = 5432
	}
	if cfg.Class == 0 {
		cfg.Class = 1
	}
	if cfg.Suffix == "" {
		cfg.Suffix = "ndx.internal"
	}
	d := &Dialer{
		engine: cfg.Engine,
		ref:    service.ServiceRef{Name: cfg.Service, Action: cfg.Action, Port: cfg.Port, Class: cfg.Class, Protocol: 6},
		suffix: strings.TrimSuffix(cfg.Suffix, "."),
	}
	if err := stream.Validate(d.ref); err != nil {
		return nil, err
	}
	if strings.HasPrefix(cfg.Target, "ndi:") {
		id, err := identity.ParseDeviceID(cfg.Target)
		if err != nil {
			return nil, err
		}
		d.ref.Provider = w.ID(id)
	} else {
		d.target = strings.TrimSuffix(cfg.Target, ".")
		parts := strings.SplitN(d.target, ".", 3)
		if len(parts) != 3 || len(d.target) > 253 || !strings.EqualFold(parts[2], d.suffix) || !validDNS(d.target) || !validDNS(d.suffix) {
			return nil, w.Fail(w.ENCODING, "invalid overlay name")
		}
	}
	return d, nil
}

func validDNS(name string) bool {
	for _, label := range strings.Split(name, ".") {
		if !stream.Token(strings.ToLower(label)) || strings.IndexFunc(label, func(r rune) bool { return r > 127 }) >= 0 {
			return false
		}
	}
	return true
}

// DialFunc ignores pgx's socket address, including the address of a prior session.
func (d *Dialer) DialFunc() func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		if d == nil || d.engine == nil {
			return nil, errors.New("unconfigured dialer")
		}
		ref := d.ref
		if d.target != "" {
			r := resolver.Resolver{Snapshot: d.engine.Snapshot, Suffix: d.suffix}
			a, err := r.Lookup(d.target, uint64(time.Now().Unix()))
			if err != nil {
				return nil, err
			}
			ref.Provider = a.Device
		}
		c, _, err := d.engine.DialStream(ctx, ref)
		if err == nil {
			err = stream.Check(c)
		}
		if err != nil {
			if c != nil {
				c.Close()
			}
			return nil, err
		}
		return stabilize(c, ref.Port), nil
	}
}

// stableConn caches non-nil endpoints so pgx/v5 CancelRequest during asyncClose
// never panics if a userspace TCP stack clears RemoteAddr() after disconnect.
type stableConn struct {
	net.Conn
	local, remote net.Addr
}

func stabilize(c net.Conn, port w.Port) net.Conn {
	local, remote := c.LocalAddr(), c.RemoteAddr()
	if local == nil {
		local = &net.TCPAddr{IP: net.IPv6loopback}
	}
	if remote == nil {
		remote = &net.TCPAddr{IP: net.IPv6loopback, Port: int(port)}
	}
	return &stableConn{Conn: c, local: local, remote: remote}
}

func (s *stableConn) LocalAddr() net.Addr  { return s.local }
func (s *stableConn) RemoteAddr() net.Addr { return s.remote }
func (s *stableConn) NetConn() net.Conn    { return s.Conn }

func (s *stableConn) ConnectionState() tls.ConnectionState {
	if t, ok := s.Conn.(interface{ ConnectionState() tls.ConnectionState }); ok {
		return t.ConnectionState()
	}
	return tls.ConnectionState{}
}

// ConfigureConn bypasses system DNS while preserving PostgreSQL TLS settings.
func ConfigureConn(cfg *pgx.ConnConfig, d *Dialer) error {
	if cfg == nil || d == nil || d.engine == nil {
		return errors.New("connection config and dialer required")
	}
	cfg.DialFunc = d.DialFunc()
	cfg.LookupFunc = func(_ context.Context, host string) ([]string, error) { return []string{host}, nil }
	return nil
}

func ConfigurePool(cfg *pgxpool.Config, d *Dialer) error {
	if cfg == nil {
		return errors.New("pool config required")
	}
	return ConfigureConn(cfg.ConnConfig, d)
}
