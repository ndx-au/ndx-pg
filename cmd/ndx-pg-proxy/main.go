// SPDX-License-Identifier: Apache-2.0

// State persistence and directory setup adapted from ndx-ip/cmd/ndx-netd.
// Command ndx-pg-proxy serves or connects to a PostgreSQL overlay service.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ndx-au/ndx-ip/core/identity"
	w "github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/directory/consensus"
	"github.com/ndx-au/ndx-ip/directory/snapshot"
	"github.com/ndx-au/ndx-ip/enrollment"
	"github.com/ndx-au/ndx-ip/overlay/service"
	"github.com/ndx-au/ndx-ip/overlay/transport"
	"github.com/ndx-au/ndx-pg/internal/stream"
	"github.com/ndx-au/ndx-pg/pgconn"
	"github.com/ndx-au/ndx-pg/proxy"
)

type state struct {
	DeviceID              string
	WG, TLS               []byte
	Pin                   enrollment.Pin
	Endpoints             map[string]netip.AddrPort
	Port                  uint16
	Stream, CA, Cert, Key string
}

func save(path string, s any) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	f, err := os.CreateTemp(dir.Name(), ".state-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(s); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return dir.Sync()
}

var version = "dev"

func main() {
	syscall.Umask(0077)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "ndx-pg-proxy:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 1 && args[0] == "--version" {
		fmt.Println("ndx-pg-proxy", version)
		return nil
	}

	usage := errors.New("use serve --state FILE --upstream ADDR or connect --state FILE --target NAME --listen ADDR")
	if len(args) == 0 || (args[0] != "serve" && args[0] != "connect") {
		return usage
	}
	server := args[0] == "serve"
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	path := flags.String("state", "", "private device state")
	bundle := flags.String("bundle", "", "signed Mode 0 bundle")
	name := flags.String("service", "postgres", "service name")
	action := flags.String("action", "connect", "service action")
	port := flags.Uint("port", 5432, "overlay service port")
	class := flags.Uint("class", 1, "service class")
	max := flags.Int("max-conns", 256, "maximum concurrent sessions")
	var address, target string
	var remote bool
	if server {
		flags.StringVar(&address, "upstream", "", "PostgreSQL TCP endpoint or unix:/path")
		flags.BoolVar(&remote, "allow-non-loopback", false, "permit a remote PostgreSQL endpoint")
	} else {
		flags.StringVar(&address, "listen", "", "loopback TCP endpoint or unix:/path")
		flags.StringVar(&target, "target", "", "overlay name or device ID")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if *path == "" || flags.NArg() != 0 || (!server && target == "") || *port > 65535 || *class > 3 || *max <= 0 {
		return usage
	}
	ref := service.ServiceRef{Name: w.Token(*name), Action: w.Token(*action), Protocol: 6, Port: w.Port(*port), Class: w.Class(*class)}
	if err := stream.Validate(ref); err != nil {
		return err
	}
	network := "tcp"
	if strings.HasPrefix(address, "unix:") {
		network = "unix"
		address = strings.TrimPrefix(address, "unix:")
	}
	if err := proxy.ValidateAddress(network, address, remote); err != nil {
		return err
	}
	for _, name := range []string{filepath.Dir(*path), *path} {
		info, err := os.Lstat(name)
		if err != nil {
			return err
		}
		valid := info.IsDir() && info.Mode().Perm() == 0700
		if name == *path {
			valid = info.Mode().IsRegular() && info.Mode().Perm() == 0600
		}
		if !valid || int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
			return errors.New("private state file and directory required")
		}
	}
	lock, err := os.OpenFile(*path+".lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	raw, err := os.ReadFile(*path)
	if err != nil {
		return err
	}
	// Keep extension fields from newer enrollment tools when replacing the pin.
	var fields map[string]json.RawMessage
	var s state
	if json.Unmarshal(raw, &s) != nil || json.Unmarshal(raw, &fields) != nil {
		return errors.New("invalid state")
	}
	id, err := identity.ParseDeviceID(s.DeviceID)
	if err != nil {
		return err
	}
	cfg := transport.Config{
		Device: w.ID(id), WG: s.WG, TLS: s.TLS, Pin: s.Pin, Port: s.Port,
		Endpoints: map[w.ID]netip.AddrPort{},
		Persist: func(p enrollment.Pin) error {
			pin, err := json.Marshal(p)
			if err != nil {
				return err
			}
			for k := range fields {
				if strings.EqualFold(k, "Pin") {
					delete(fields, k)
				}
			}
			fields["Pin"] = pin
			return save(*path, fields)
		},
	}
	for peer, ep := range s.Endpoints {
		dev, err := identity.ParseDeviceID(peer)
		if err != nil {
			return err
		}
		cfg.Endpoints[w.ID(dev)] = ep
	}
	serve := func(ctx context.Context, e *transport.Engine) error {
		if server {
			ref.Provider = w.ID(id)
			srv, err := proxy.NewServer(proxy.ServerConfig{
				Engine: e, Ref: ref, UpstreamNetwork: network, UpstreamAddr: address,
				AllowNonLoopbackUpstream: remote, MaxConnections: *max,
			})
			if err != nil {
				return err
			}
			return srv.Serve(ctx)
		}
		d, err := pgconn.NewDialer(pgconn.Config{Engine: e, Target: target, Service: ref.Name, Action: ref.Action, Class: ref.Class, Port: ref.Port})
		if err != nil {
			return err
		}
		bridge, err := proxy.NewClientBridge(proxy.BridgeConfig{Dialer: d, MaxConnections: *max})
		if err != nil {
			return err
		}
		l, err := listen(network, address)
		if err != nil {
			return err
		}
		defer l.Close()
		return bridge.Serve(ctx, l)
	}
	if s.Pin.OnlineMode == 0 {
		if *bundle == "" || s.Stream != "" {
			return usage
		}
		data, err := os.ReadFile(*bundle)
		if err != nil {
			return err
		}
		e, err := transport.Open(cfg, data)
		if err != nil {
			return err
		}
		defer e.Close()
		return serve(ctx, e)
	}
	if *bundle != "" || s.Pin.OnlineMode > 2 {
		return usage
	}
	return follow(ctx, s, cfg, serve)
}

func listen(network, address string) (net.Listener, error) {
	if err := proxy.ValidateAddress(network, address, false); err != nil {
		return nil, err
	}
	l, err := net.Listen(network, address)
	if err != nil {
		return nil, err
	}
	if network == "unix" {
		if err := os.Chmod(address, 0600); err != nil {
			l.Close()
			return nil, err
		}
	}
	return l, nil
}

func follow(ctx context.Context, s state, cfg transport.Config, serve func(context.Context, *transport.Engine) error) error {
	u, err := url.Parse(s.Stream)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return errors.New("invalid directory stream")
	}
	cert, err := tls.LoadX509KeyPair(s.Cert, s.Key)
	if err != nil {
		return err
	}
	roots := x509.NewCertPool()
	pem, err := os.ReadFile(s.CA)
	if err != nil || !roots.AppendCertsFromPEM(pem) {
		return errors.New("invalid CA")
	}
	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: consensus.TLS(cert, roots), ForceAttemptHTTP2: true,
			ResponseHeaderTimeout: 15 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	stream, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	var engine *transport.Engine
	minimum := s.Pin.Generation
	query := u.Query()
	if query.Has("minimum_generation") {
		requested, err := strconv.ParseUint(query.Get("minimum_generation"), 10, 64)
		if err != nil {
			return errors.New("invalid minimum generation")
		}
		minimum = max(minimum, requested)
	}
	err = reconnect(stream, func(receive func([][]byte) error) error {
		query.Set("minimum_generation", strconv.FormatUint(minimum, 10))
		u.RawQuery = query.Encode()
		return snapshot.Follow(stream, client, u.String(), receive)
	}, func(view [][]byte) error {
		if engine != nil {
			if err := engine.ApplyView(view); err != nil {
				return err
			}
		} else {
			e, err := transport.OpenView(cfg, view)
			if err != nil {
				return err
			}
			engine = e
			go func() { done <- serve(stream, e); cancel() }()
		}
		if table := engine.Snapshot(); table != nil {
			minimum = max(minimum, table.Generation())
		}
		return nil
	}, time.Second)

	cancel()
	if engine != nil {
		serveErr := <-done
		engine.Close()
		if serveErr != nil {
			return serveErr
		}
	}
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// Retry broken subscriptions only. Rejected views and failed durable writes
// must stop the service instead of leaving the previous view in use.
func reconnect(ctx context.Context, subscribe func(func([][]byte) error) error, apply func([][]byte) error, initial time.Duration) error {
	delay := initial
	for ctx.Err() == nil {
		var rejected error
		err := subscribe(func(view [][]byte) error {
			rejected = apply(view)
			delay = initial
			return rejected
		})
		if rejected != nil {
			return rejected
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if trust, ok := errors.AsType[*w.Error](err); ok {
			return trust
		}
		fmt.Fprintln(os.Stderr, "directory stream disconnected, reconnecting")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		delay = min(30*time.Second, delay*2)
	}
	return ctx.Err()
}
