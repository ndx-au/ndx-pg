---
type: Documentation Bundle
title: ndx-pg Documentation
description: Hierarchical concatenation of the ndx-pg manual for NotebookLM.
tags: [ndx-pg, ndx-ip, postgresql, documentation, notebooklm, post-quantum]
status: stable
generated:
  by: "process:bundle_docs"
  at: "2026-12-23T00:45:36Z"
sources:
  - id: index
    resource: ../docs/index.md
    title: ndx-pg Overview
  - id: getting-started
    resource: ../docs/getting-started.md
    title: Getting Started with ndx-pg-proxy
  - id: pgx-tutorial
    resource: ../docs/pgx-tutorial.md
    title: Embedding pgconn with pgx/v5
  - id: security-and-ops
    resource: ../docs/security-and-ops.md
    title: Security and Operations Playbook
  - id: api-reference
    resource: ../docs/api-reference.md
    title: API and CLI Reference
toc:
  - title: ndx-pg Overview
    path: ../docs/index.md
    type: Overview
  - title: Getting Started with ndx-pg-proxy
    path: ../docs/getting-started.md
    type: Guide
  - title: Embedding pgconn with pgx/v5
    path: ../docs/pgx-tutorial.md
    type: Guide
  - title: Security and Operations Playbook
    path: ../docs/security-and-ops.md
    type: Playbook
  - title: API and CLI Reference
    path: ../docs/api-reference.md
    type: Reference
---

<!-- ndx-ste-mode: description -->

# ndx-pg Overview

`ndx-pg` carries PostgreSQL traffic across an `ndx-ip` zero-trust overlay network without modifying the PostgreSQL server or kernel networking stack.
All binaries build as static pure-Go executables with `CGO_ENABLED=0` and run without root privileges or TUN devices.

## Why a sidecar and native dialer

PostgreSQL runs a multi-process C architecture where authentication, shared memory, and query execution stay tightly coupled.
Placing WireGuard tunnels or long-lived device keys inside PostgreSQL increases the database attack surface and complicates minor upgrades.
`ndx-pg` separates transport security from database execution through two small components:

- `ndx-pg-proxy serve`: runs next to PostgreSQL, terminates admitted `ndx-stream-v1` connections, and forwards opaque bytes to a local TCP or Unix socket.
- `pgconn` or `ndx-pg-proxy connect`: connects Go `pgx/v5` callers directly or exposes a private local socket for `psql`, Python, Node, JDBC, and replication subscribers.

## End-to-end wire path

Every PostgreSQL session crosses four authenticated layers:

1. Userspace IPv6 ULA WireGuard (`github.com/ndx-au/ndx-ip/overlay/transport`) encrypts peer-to-peer packets without kernel drivers.
2. Hybrid post-quantum TLS 1.3 (`X25519MLKEM768` or `SecP384r1MLKEM1024`) authenticates device keys and rejects TLS resumption.
3. ALPN `ndx-stream-v1` isolates generic TCP-stream services from `h2` HTTP/2 control planes such as the NDX Sentinel `/ops/v1/*` API.
4. Signed `IPCapability` and `ServiceGrant` records authorize one peer for one specific service name, TCP port, action, and consequence class.

Because `ndx-pg` forwards raw bytes, PostgreSQL features work without proxy translation:

- Simple and extended query protocols, prepared statements, and binary parameter encoding.
- Out-of-band `CancelRequest` messages opened on a second connection.
- Large `COPY` streams, `LISTEN` and `NOTIFY` channels, and physical or logical streaming replication.

## Operating modes

`ndx-pg-proxy` supports all three `ndx-ip` trust modes through the same private state file format:

- Mode 0 (`OnlineMode: 0`): loads a signed CBOR bundle from `--bundle` for air-gapped or static environments.
- Mode 1 (`OnlineMode: 1`): streams live signed views from a single `ndx-ipd` HTTPS directory over mutual TLS.
- Mode 2 (`OnlineMode: 2`): streams live signed views from a three-node Raft `ndx-ipd` cluster with sub-second revocation delivery.

## Scope and boundaries

`ndx-pg` solves authenticated, quantum-safe network transport between PostgreSQL clients and servers.
`ndx-pg` does not replace PostgreSQL roles, SCRAM-SHA-256 authentication, row-level security, or backup encryption.
Keep PostgreSQL authentication enabled even when every packet arrives through `ndx-pg`.

# Getting Started with ndx-pg-proxy

<!-- ndx-ste-mode: description -->

## Getting Started with ndx-pg-proxy

This guide explains how to expose a local PostgreSQL server over an `ndx-ip` overlay and reach that server from a client host.
Both hosts run the single static `ndx-pg-proxy` binary with zero kernel TUN setup.

### Prerequisites

Before you start, collect these artifacts from your `ndx-ip` enrollment workflow:

- Private state directories with mode `0700` owned by the service user on both hosts.
- Private `state.json` files with mode `0600` containing `DeviceID`, `WG`, `TLS`, `Pin`, `Endpoints`, and `Port`.
- For Mode 0: a signed CBOR bundle (`bundle.cbor`) that publishes the `postgres` service on TCP port `5432` with action `connect` and grants the client peer access.
- For Mode 1 or Mode 2: `Stream`, `CA`, `Cert`, and `Key` fields inside `state.json` pointing to the `ndx-ipd` `/v3/stream` endpoint.

### Step 1: Build the binary

<!-- ndx-ste-mode: procedure -->

Compile `ndx-pg-proxy` without CGO:

```bash
CGO_ENABLED=0 go build -o ndx-pg-proxy ./cmd/ndx-pg-proxy
./ndx-pg-proxy --version
```

Cross-compile for OpenBSD or FreeBSD when required:

```bash
CGO_ENABLED=0 GOOS=openbsd GOARCH=amd64 go build -o ndx-pg-proxy-openbsd ./cmd/ndx-pg-proxy
CGO_ENABLED=0 GOOS=freebsd GOARCH=amd64 go build -o ndx-pg-proxy-freebsd ./cmd/ndx-pg-proxy
```

### Step 2: Lock private state permissions

Create a private directory on each host and restrict the state file to the owning user:

```bash
mkdir -p -m 0700 /var/lib/ndx-pg
chmod 0600 /var/lib/ndx-pg/state.json
```

<!-- ndx-ste-mode: description -->

`ndx-pg-proxy` rejects startup if the parent directory mode differs from `0700`, if the state file mode differs from `0600`, or if another UID owns either path.
The binary acquires an exclusive non-blocking flock on `state.json.lock` to prevent concurrent pin updates.

### Step 3: Start the server proxy beside PostgreSQL

<!-- ndx-ste-mode: procedure -->

Make sure PostgreSQL listens on loopback TCP (`127.0.0.1:5432`) or a local Unix socket (`/run/postgresql/.s.PGSQL.5432`).

Start `ndx-pg-proxy serve` in Mode 0 with a signed bundle:

```bash
ndx-pg-proxy serve \
  --state /var/lib/ndx-pg/state.json \
  --bundle /var/lib/ndx-pg/bundle.cbor \
  --upstream 127.0.0.1:5432 \
  --service postgres \
  --action connect \
  --port 5432 \
  --class 1 \
  --max-conns 256
```

To forward to a local PostgreSQL Unix socket instead of loopback TCP, pass the `unix:` prefix:

```bash
ndx-pg-proxy serve \
  --state /var/lib/ndx-pg/state.json \
  --bundle /var/lib/ndx-pg/bundle.cbor \
  --upstream unix:/run/postgresql/.s.PGSQL.5432
```

In Mode 1 or Mode 2 (`Pin.OnlineMode` equal to `1` or `2`), omit `--bundle`:

```bash
ndx-pg-proxy serve \
  --state /var/lib/ndx-pg/state.json \
  --upstream 127.0.0.1:5432
```

<!-- ndx-ste-mode: description -->

In online modes, `ndx-pg-proxy` subscribes to `Stream` with `minimum_generation` set to the highest accepted pin generation.
Transient disconnects retry with exponential backoff from 1 second up to 30 seconds.
Any trust failure, rollback, revocation, or pin persistence failure halts the proxy immediately.

### Step 4: Start the client bridge and connect with `psql`

<!-- ndx-ste-mode: procedure -->

On the client host, bind a loopback port that targets the server's overlay DNS name or `ndi:` device ID:

```bash
ndx-pg-proxy connect \
  --state /var/lib/ndx-pg/client-state.json \
  --bundle /var/lib/ndx-pg/bundle.cbor \
  --target pg-primary.prod.ndx.internal \
  --listen 127.0.0.1:15432
```

Connect with standard `psql`, Python `psycopg`, Node `pg`, or Graphile against `127.0.0.1:15432`:

```bash
psql "postgres://appuser@127.0.0.1:15432/appdb?sslmode=disable" -c "SELECT current_user, now();"
```

To isolate the client bridge to one local OS user without opening a loopback TCP port, bind a private `0600` Unix socket:

```bash
ndx-pg-proxy connect \
  --state /var/lib/ndx-pg/client-state.json \
  --target pg-primary.prod.ndx.internal \
  --listen unix:/run/user/1000/ndx-pg/.s.PGSQL.5432
```

Point `psql` at the socket directory:

```bash
psql -h /run/user/1000/ndx-pg -p 5432 -U appuser -d appdb -c "SELECT 1;"
```

<!-- ndx-ste-mode: description -->

### Step 5: Stop the proxy cleanly

Send `SIGINT` or `SIGTERM` to `ndx-pg-proxy`.
The listener closes immediately, active overlay and upstream connections tear down, and the WireGuard engine exits without leaving stale goroutines.

# Embedding pgconn with pgx/v5

<!-- ndx-ste-mode: description -->

## Embedding `pgconn` with `pgx/v5`

Go applications and NDX Sentinel integrations can dial PostgreSQL directly over an in-process `transport.Engine` without running a separate `ndx-pg-proxy connect` process.
Package `github.com/ndx-au/ndx-pg/pgconn` supplies a `DialFunc` compatible with both `pgx.ConnConfig` and `pgxpool.Config`.

### How `pgconn.Dialer` protects connections

Every call to `DialFunc` enforces four rules before returning a `net.Conn` to `pgx/v5`:

- Target resolution uses `resolver.Lookup` against the active admission table and fails closed with `STALE` when the view expires.
- `ConfigureConn` and `ConfigurePool` replace `LookupFunc` so `pgx/v5` never queries system DNS for `.ndx.internal` names.
- `DialStream` opens an authenticated hybrid post-quantum TLS 1.3 connection on ALPN `ndx-stream-v1` with zero fallback to plain TCP.
- Out-of-band PostgreSQL `CancelRequest` dials invoke the same `DialFunc`, so query cancellation stays inside the overlay.

### Example 1: Single `pgx.Conn` over NDX-IP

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

### Example 2: Connection pool with `pgxpool` and query cancellation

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

### Example 3: Embedding `proxy.Server` with session telemetry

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

# Security and Operations Playbook

<!-- ndx-ste-mode: description -->

## Security and Operations Playbook

This playbook defines the operational controls required when you deploy `ndx-pg` in front of PostgreSQL.

### Rule 1: Keep PostgreSQL authentication mandatory

`ndx-pg` authenticates peer devices and enforces signed capability grants at the network layer.
Because `ndx-pg-proxy serve` connects to PostgreSQL from `127.0.0.1`, `::1`, or a local Unix socket, every proxied client appears as a local connection inside `pg_hba.conf`.

CAUTION: Never set `trust` authentication in `pg_hba.conf` for loopback or Unix sockets.
If `trust` is enabled, any local process or any peer admitted to the `postgres` service can log in as a database superuser without credentials.

Require `scram-sha-256` on local sockets:

```text
# TYPE  DATABASE  USER       ADDRESS        METHOD
local   all       postgres                  peer
host    appdb     appuser    127.0.0.1/32   scram-sha-256
host    appdb     appuser    ::1/128        scram-sha-256
```

Use dedicated least-privilege PostgreSQL roles per client workload.
For nested defense in depth, you can also enable PostgreSQL TLS (`sslmode=verify-full`) inside the `ndx-stream-v1` tunnel.

### Rule 2: Keep loopback guards enabled

`proxy.Server` rejects any TCP upstream outside `127.0.0.1` and `::1` unless `AllowNonLoopbackUpstream` (`--allow-non-loopback`) is explicitly set.
Keep `ndx-pg-proxy serve` co-located on the PostgreSQL host so traffic between the proxy and PostgreSQL never crosses an unencrypted LAN segment.

`proxy.ClientBridge` and `ndx-pg-proxy connect` reject non-loopback TCP listen addresses unconditionally.
This guard prevents operators from exposing an authenticated overlay bridge on `0.0.0.0` or a LAN interface.
When multiple OS users share a client host, bind `connect` to a `0600` Unix socket inside a `0700` directory instead of `127.0.0.1`.

### Rule 3: Plan live revocation and rollback defense

In Mode 1 and Mode 2, `ndx-pg-proxy` streams signed directory views continuously from `ndx-ipd`.
When an operator revokes a client device or removes a `ServiceGrant`:

1. `ndx-ipd` commits a higher generation containing the revocation tombstone.
2. `ndx-pg-proxy serve` activates the new view on the `transport.Engine`.
3. The engine closes all active `ndx-stream-v1` sessions belonging to the revoked peer.
4. `proxy.Server` closes the matching upstream PostgreSQL sockets immediately and rejects all future dials.

In Mode 0, replace the bundle atomically and restart `ndx-pg-proxy` to activate the higher generation.
The persistent pin refuses lower generation numbers and blocks bundle rollback attacks.

### Rule 4: Size connection limits and idle timeouts

Both `proxy.Server` and `proxy.ClientBridge` enforce a bounded connection semaphore (`MaxConnections`, default `256`).
Excess connections close immediately before dialing PostgreSQL, protecting `max_connections` on the database server.

`IdleTimeout` defaults to `0` (disabled) in `proxy.Server` so long-lived `LISTEN` channels and streaming replication sessions stay open during quiet periods.
If you embed `proxy.Server` for short-lived interactive workloads, set a positive `IdleTimeout` to reap stalled clients automatically.

### Rule 5: Configure streaming replication over `ndx-pg`

Physical and logical PostgreSQL replication run over the standard PostgreSQL v3 wire protocol.
To replicate across sites without opening port `5432` to the underlay network:

<!-- ndx-ste-mode: procedure -->

1. Publish a dedicated service such as `postgres-repl` on TCP port `5432` with action `replicate` and grant only the standby device ID.
2. Start `ndx-pg-proxy serve --service postgres-repl --action replicate --upstream 127.0.0.1:5432` on the primary host.
3. Start `ndx-pg-proxy connect --service postgres-repl --action replicate --target pg-primary.prod.ndx.internal --listen 127.0.0.1:15433` on the standby host.
4. Point `primary_conninfo` or `CREATE SUBSCRIPTION` on the standby at `host=127.0.0.1 port=15433`.

<!-- ndx-ste-mode: description -->

Because the primary and standby use separate service grants from application clients, revoking an application peer never disrupts replication.

### Rule 6: Isolate `ndx-pg` from HTTP/2 control planes

`ndx-pg` requires ALPN `ndx-stream-v1` (`transport.StreamALPN`) on both dial and accept paths.
An HTTP/2 client carrying ALPN `h2` cannot connect to `proxy.Server`, and `pgconn.Dialer` cannot dial an `h2` listener such as the NDX Sentinel `/ops/v1/*` server.
Reverse connections from the PostgreSQL server back to a client fail closed at the `ndx-ip` packet gate with `DENIED`.

# API and CLI Reference

<!-- ndx-ste-mode: description -->

## API and CLI Reference

This reference documents the public Go packages (`pgconn` and `proxy`), the `ndx-pg-proxy` CLI, and the private state JSON format.

### Package `github.com/ndx-au/ndx-pg/pgconn`

#### `StreamDialer`

```go
type StreamDialer interface {
	DialStream(context.Context, service.ServiceRef) (net.Conn, service.VerifiedService, error)
	Snapshot() *admission.Table
}
```

`*transport.Engine` from `github.com/ndx-au/ndx-ip/overlay/transport` implements `StreamDialer`.

#### `Config`

| Field | Type | Default | Description |
|---|---|---|---|
| `Engine` | `StreamDialer` | Required | Active overlay engine used for lookup and dialing |
| `Target` | `string` | Required | Overlay FQDN (`<node>.<site>.<suffix>`) or canonical `ndi:` device ID |
| `Service` | `wire.Token` | `"postgres"` | Authorized NDX-IP TCP service name |
| `Action` | `wire.Token` | `"connect"` | Authorized capability action token |
| `Port` | `wire.Port` | `5432` | Authorized TCP service port (`1..65535`) |
| `Class` | `wire.Class` | `1` | Consequence class (`1..3`) |
| `Suffix` | `string` | `"ndx.internal"` | Overlay DNS suffix used when `Target` is a hostname |

#### Functions and methods

- `NewDialer(cfg Config) (*Dialer, error)`: validates target syntax, service tokens, port, and class before returning a dialer.
- `(*Dialer).DialFunc() func(context.Context, string, string) (net.Conn, error)`: ignores host and port arguments from `pgx/v5`, resolves `Target` via `resolver.Lookup`, dials `DialStream`, and enforces hybrid post-quantum TLS 1.3 with ALPN `ndx-stream-v1`.
- `ConfigureConn(cfg *pgx.ConnConfig, d *Dialer) error`: sets `cfg.DialFunc` and disables system DNS via `cfg.LookupFunc`.
- `ConfigurePool(cfg *pgxpool.Config, d *Dialer) error`: configures `cfg.ConnConfig` with `ConfigureConn`.

### Package `github.com/ndx-au/ndx-pg/proxy`

#### `ServerConfig` and `Server`

| Field | Type | Default | Description |
|---|---|---|---|
| `Engine` | `*transport.Engine` | Required | Active overlay engine hosting `ListenStream` |
| `Ref` | `service.ServiceRef` | Required | Local provider ID, service name, action, protocol `6`, port, and class |
| `UpstreamNetwork` | `string` | Required | `"tcp"` or `"unix"` |
| `UpstreamAddr` | `string` | Required | Loopback `host:port` (or remote if permitted) or absolute Unix socket path |
| `AllowNonLoopbackUpstream` | `bool` | `false` | Permits non-loopback literal TCP upstream endpoints |
| `MaxConnections` | `int` | `256` | Maximum concurrent proxied sessions |
| `DialTimeout` | `time.Duration` | `10s` | Timeout for dialing the local PostgreSQL upstream |
| `IdleTimeout` | `time.Duration` | `0` | Optional idle teardown duration (`0` disables idle timeout) |
| `OnSession` | `func(SessionEvent)` | `nil` | Optional non-blocking session lifecycle callback |

#### `SessionEvent`

```go
type SessionEvent struct {
	Opened               bool
	Peer                 string
	Capability           w.ID
	Generation           uint64
	ToUpstream, ToClient int64
}
```

#### `BridgeConfig` and `ClientBridge`

| Field | Type | Default | Description |
|---|---|---|---|
| `Dialer` | `*pgconn.Dialer` | Required | Validated overlay dialer |
| `MaxConnections` | `int` | `256` | Maximum concurrent local bridge sessions |
| `DialTimeout` | `time.Duration` | `15s` | Timeout for opening each overlay stream |

#### Functions and methods

- `ValidateAddress(network, addr string, allowRemote bool) error`: enforces literal loopback TCP (`127.0.0.1` or `::1`, non-zero port, empty zone) unless `allowRemote` is true, or an absolute Unix socket path with no NUL bytes.
- `NewServer(c ServerConfig) (*Server, error)` and `(*Server).Serve(ctx context.Context) error`.
- `NewClientBridge(c BridgeConfig) (*ClientBridge, error)` and `(*ClientBridge).Serve(ctx context.Context, l net.Listener) error` (requires loopback TCP or a `0600` Unix socket).

### CLI `ndx-pg-proxy`

#### Version

```bash
ndx-pg-proxy --version
```

#### `serve` subcommand

| Flag | Default | Description |
|---|---|---|
| `--state` | Required | Path to `0600` private state JSON inside a `0700` directory |
| `--bundle` | Empty | Signed Mode 0 CBOR bundle (required when `Pin.OnlineMode == 0`, forbidden otherwise) |
| `--upstream` | Required | Local PostgreSQL TCP endpoint (`127.0.0.1:5432`) or `unix:/path` |
| `--allow-non-loopback` | `false` | Permits a non-loopback literal TCP upstream endpoint |
| `--service` | `"postgres"` | Published overlay service name |
| `--action` | `"connect"` | Required capability action |
| `--port` | `5432` | Published overlay TCP port |
| `--class` | `1` | Service consequence class (`1..3`) |
| `--max-conns` | `256` | Maximum concurrent proxied sessions |

#### `connect` subcommand

| Flag | Default | Description |
|---|---|---|
| `--state` | Required | Path to `0600` private state JSON inside a `0700` directory |
| `--bundle` | Empty | Signed Mode 0 CBOR bundle (required when `Pin.OnlineMode == 0`, forbidden otherwise) |
| `--target` | Required | Target overlay FQDN (`<node>.<site>.ndx.internal`) or `ndi:` device ID |
| `--listen` | Required | Loopback TCP endpoint (`127.0.0.1:15432`, `[::1]:15432`) or `unix:/path` |
| `--service` | `"postgres"` | Target overlay service name |
| `--action` | `"connect"` | Required capability action |
| `--port` | `5432` | Target overlay TCP port |
| `--class` | `1` | Service consequence class (`1..3`) |
| `--max-conns` | `256` | Maximum concurrent bridged sessions |

### Private state JSON schema

`ndx-pg-proxy` reads the same device state format as `ndx-netd` and preserves unknown extension fields during atomic pin updates:

```json
{
  "DeviceID": "ndi:...",
  "WG": "<base64 32-byte WireGuard private key>",
  "TLS": "<base64 TLS private key>",
  "Pin": {
    "OnlineMode": 2,
    "Generation": 1
  },
  "Endpoints": {
    "ndi:...": "192.0.2.10:51820"
  },
  "Port": 51820,
  "Stream": "https://directory.example:8443/v3/stream",
  "CA": "/var/lib/ndx-pg/ca.pem",
  "Cert": "/var/lib/ndx-pg/client.pem",
  "Key": "/var/lib/ndx-pg/client.key"
}
```

For Mode 0 (`OnlineMode: 0`), omit `Stream`, `CA`, `Cert`, and `Key` and pass `--bundle` on the command line.
