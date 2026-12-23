---
type: Guide
title: "Embedding pgconn with pgx/v5"
description: "Dial PostgreSQL directly from Go applications and NDX Sentinel services without a local TCP bridge."
tags: [ndx-pg, pgconn, pgx, golang, ndx-sentinel, tutorial]
status: stable
---

<!-- ndx-ste-mode: description -->

# Embedding `pgconn` with `pgx/v5`

Go applications and NDX Sentinel integrations can dial PostgreSQL directly over an in-process `transport.Engine` without running a separate `ndx-pg-proxy connect` process.
Package `github.com/ndx-au/ndx-pg/pgconn` supplies a `DialFunc` compatible with both `pgx.ConnConfig` and `pgxpool.Config`.

## How `pgconn.Dialer` protects connections

Every call to `DialFunc` enforces four rules before returning a `net.Conn` to `pgx/v5`:

- Target resolution uses `resolver.Lookup` against the active admission table and fails closed with `STALE` when the view expires.
- `ConfigureConn` and `ConfigurePool` replace `LookupFunc` so `pgx/v5` never queries system DNS for `.ndx.internal` names.
- `DialStream` opens an authenticated hybrid post-quantum TLS 1.3 connection on ALPN `ndx-stream-v1` with zero fallback to plain TCP.
- Out-of-band PostgreSQL `CancelRequest` dials invoke the same `DialFunc`, so query cancellation stays inside the overlay.

## Example 1: Single `pgx.Conn` over NDX-IP

The snippet below wires an open `*transport.Engine` into `pgx.ConnectConfig`:

```go
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/ndx-au/ndx-ip/overlay/transport"
	"github.com/ndx-au/ndx-pg/pgconn"
)

func queryOnce(ctx context.Context, engine *transport.Engine) error {
	dialer, err := pgconn.NewDialer(pgconn.Config{
		Engine:  engine,
		Target:  "pg-primary.prod.ndx.internal",
		Service: "postgres",
		Action:  "connect",
		Port:    5432,
		Class:   1,
	})
	if err != nil {
		return err
	}

	cfg, err := pgx.ParseConfig("postgres://appuser:secret@pg-primary.prod.ndx.internal:5432/appdb?sslmode=disable")
	if err != nil {
		return err
	}
	if err := pgconn.ConfigureConn(cfg, dialer); err != nil {
		return err
	}

	connCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(connCtx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)

	var dbName string
	if err := conn.QueryRow(ctx, "SELECT current_database()").Scan(&dbName); err != nil {
		return err
	}
	fmt.Println("connected to:", dbName)
	return nil
}

func main() {
	log.Println("open a *transport.Engine first, then call queryOnce")
}
```

## Example 2: Connection pool with `pgxpool` and query cancellation

Use `pgconn.ConfigurePool` for long-lived Go services and NDX Sentinel components that share a pool across concurrent requests:

```go
package main

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/ndx-au/ndx-ip/overlay/transport"
	"github.com/ndx-au/ndx-pg/pgconn"
)

func openPool(ctx context.Context, engine *transport.Engine, target string) (*pgxpool.Pool, error) {
	dialer, err := pgconn.NewDialer(pgconn.Config{
		Engine: engine,
		Target: target,
	})
	if err != nil {
		return nil, err
	}

	poolCfg, err := pgxpool.ParseConfig("postgres://appuser:secret@overlay.ndx.internal:5432/appdb?sslmode=disable")
	if err != nil {
		return nil, err
	}
	poolCfg.MaxConns = 16
	if err := pgconn.ConfigurePool(poolCfg, dialer); err != nil {
		return nil, err
	}
	return pgxpool.NewWithConfig(ctx, poolCfg)
}

func runCancellableQuery(ctx context.Context, pool *pgxpool.Pool) error {
	queryCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var n int
	return pool.QueryRow(queryCtx, "SELECT pg_sleep(30), 1").Scan(nil, &n)
}
```

When `queryCtx` expires, `pgx/v5` opens a short-lived cancel connection through `dialer.DialFunc()`.
`ndx-pg-proxy serve` forwards the PostgreSQL `CancelRequest` packet to the local server and cancels the running query without exposing any plain TCP port.

## Example 3: Embedding `proxy.Server` with session telemetry

If you embed the server proxy inside a custom Go daemon, supply an `OnSession` callback to record peer metadata without inspecting SQL traffic:

```go
package main

import (
	"context"
	"log/slog"
	"time"

	w "github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/overlay/service"
	"github.com/ndx-au/ndx-ip/overlay/transport"
	"github.com/ndx-au/ndx-pg/proxy"
)

func runServerProxy(ctx context.Context, engine *transport.Engine, selfID w.ID) error {
	srv, err := proxy.NewServer(proxy.ServerConfig{
		Engine:          engine,
		Ref:             service.ServiceRef{Provider: selfID, Name: "postgres", Action: "connect", Protocol: 6, Port: 5432, Class: 1},
		UpstreamNetwork: "tcp",
		UpstreamAddr:    "127.0.0.1:5432",
		MaxConnections:  256,
		DialTimeout:     10 * time.Second,
		OnSession: func(ev proxy.SessionEvent) {
			slog.Info("ndx-pg session",
				"opened", ev.Opened,
				"peer", ev.Peer,
				"generation", ev.Generation,
				"to_upstream", ev.ToUpstream,
				"to_client", ev.ToClient,
			)
		},
	})
	if err != nil {
		return err
	}
	return srv.Serve(ctx)
}
```

Keep `OnSession` fast and non-blocking because the proxy invokes the callback from each session goroutine.
