// SPDX-License-Identifier: Apache-2.0
package pgconn

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ndx-au/ndx-ip/core/identity"
	w "github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/overlay/admission"
	"github.com/ndx-au/ndx-ip/overlay/service"
	"github.com/ndx-au/ndx-ip/overlay/transport"
)

type stub struct {
	table *admission.Table
	conn  net.Conn
	ref   service.ServiceRef
}

func (s *stub) Snapshot() *admission.Table { return s.table }
func (s *stub) DialStream(_ context.Context, r service.ServiceRef) (net.Conn, service.VerifiedService, error) {
	s.ref = r
	return s.conn, service.VerifiedService{}, nil
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func TestValidation(t *testing.T) {
	var nilEngine *transport.Engine
	s := new(stub)
	const name = "db.default.ndx.internal"
	for _, cfg := range []Config{{Target: name}, {Engine: nilEngine, Target: name}, {Engine: s, Target: "ndi:oops"}, {Engine: s, Target: "db.example"}, {Engine: s, Target: "db..ndx.internal"}, {Engine: s, Target: "db.site.ndx.internal.."}, {Engine: s, Target: name, Service: "db-"}, {Engine: s, Target: name, Action: "*"}, {Engine: s, Target: name, Class: 4}} {
		if _, err := NewDialer(cfg); err == nil {
			t.Fatalf("accepted %+v", cfg)
		}
	}
	d, err := NewDialer(Config{Engine: s, Target: "Db.Site.example.org.", Suffix: "example.org."})
	check(t, err)
	pool, err := pgxpool.ParseConfig("host=db.site.example.org sslmode=disable")
	check(t, err)
	check(t, ConfigurePool(pool, d))
	if _, err := pool.ConnConfig.DialFunc(t.Context(), "tcp", "127.0.0.1:1"); err == nil {
		t.Fatal("no snapshot")
	}
}
func TestStale(t *testing.T) {
	s := &stub{table: new(admission.Table)}
	d, err := NewDialer(Config{Engine: s, Target: "db.site.ndx.internal"})
	check(t, err)
	_, err = d.DialFunc()(t.Context(), "tcp", "127.0.0.1:5432")
	var e *w.Error
	if !errors.As(err, &e) || e.Code != w.STALE || s.ref.Protocol != 0 {
		t.Fatalf("expected STALE before dial: %v", err)
	}
}

func TestRejectInsecureStreams(t *testing.T) {
	for _, kind := range []string{"plaintext", "classical", "h2"} {
		t.Run(kind, func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			s := &stub{conn: a}
			if kind != "plaintext" {
				pub, key, err := ed25519.GenerateKey(rand.Reader)
				check(t, err)
				tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{"localhost"}}
				der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, key)
				check(t, err)
				roots := x509.NewCertPool()
				cert, err := x509.ParseCertificate(der)
				check(t, err)
				roots.AddCert(cert)
				curve, alpn := tls.X25519, transport.StreamALPN
				if kind == "h2" {
					curve, alpn = tls.X25519MLKEM768, "h2"
				}
				cfg := &tls.Config{CurvePreferences: []tls.CurveID{curve}, NextProtos: []string{alpn}, RootCAs: roots, ServerName: "localhost", Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
				client, server := tls.Client(a, cfg), tls.Server(b, cfg)
				done := make(chan error, 1)
				go func() { done <- server.HandshakeContext(ctx) }()
				check(t, client.HandshakeContext(ctx))
				check(t, <-done)
				go server.Read(make([]byte, 1))
				s.conn = client
			}
			id := identity.DeviceID{1}
			d, err := NewDialer(Config{Engine: s, Target: id.String()})
			check(t, err)
			c, err := d.DialFunc()(ctx, "tcp", "127.0.0.1:5432")
			var e *w.Error
			if c != nil || !errors.As(err, &e) || e.Code != w.POLICY {
				t.Fatalf("unexpected result: %v %v", c, err)
			}
			if s.ref != (service.ServiceRef{Provider: w.ID(id), Protocol: 6, Name: "postgres", Action: "connect", Port: 5432, Class: 1}) {
				t.Fatal(s.ref)
			}
		})
	}
}

type nilAfterCloseConn struct {
	net.Conn
	closed bool
}

func (n *nilAfterCloseConn) Close() error { n.closed = true; return n.Conn.Close() }
func (n *nilAfterCloseConn) RemoteAddr() net.Addr {
	if n.closed {
		return nil
	}
	return n.Conn.RemoteAddr()
}

func TestStableAddrAfterClose(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	wrapped := stabilize(&nilAfterCloseConn{Conn: a}, 5432)
	check(t, wrapped.Close())
	if wrapped.RemoteAddr() == nil || wrapped.LocalAddr() == nil {
		t.Fatal("expected non-nil cached addresses after close")
	}
}
