---
type: Reference
title: "API and CLI Reference"
description: "Go package signatures, ndx-pg-proxy CLI flags, and private device state JSON schema."
tags: [ndx-pg, api, cli, reference, pgconn, proxy]
status: stable
---

<!-- ndx-ste-mode: description -->

# API and CLI Reference

This reference documents the public Go packages (`pgconn` and `proxy`), the `ndx-pg-proxy` CLI, and the private state JSON format.

## Package `github.com/ndx-au/ndx-pg/pgconn`

### `StreamDialer`

```go
type StreamDialer interface {
	DialStream(context.Context, service.ServiceRef) (net.Conn, service.VerifiedService, error)
	Snapshot() *admission.Table
}
```

`*transport.Engine` from `github.com/ndx-au/ndx-ip/overlay/transport` implements `StreamDialer`.

### `Config`

| Field | Type | Default | Description |
|---|---|---|---|
| `Engine` | `StreamDialer` | Required | Active overlay engine used for lookup and dialing |
| `Target` | `string` | Required | Overlay FQDN (`<node>.<site>.<suffix>`) or canonical `ndi:` device ID |
| `Service` | `wire.Token` | `"postgres"` | Authorized NDX-IP TCP service name |
| `Action` | `wire.Token` | `"connect"` | Authorized capability action token |
| `Port` | `wire.Port` | `5432` | Authorized TCP service port (`1..65535`) |
| `Class` | `wire.Class` | `1` | Consequence class (`1..3`) |
| `Suffix` | `string` | `"ndx.internal"` | Overlay DNS suffix used when `Target` is a hostname |

### Functions and methods

- `NewDialer(cfg Config) (*Dialer, error)`: validates target syntax, service tokens, port, and class before returning a dialer.
- `(*Dialer).DialFunc() func(context.Context, string, string) (net.Conn, error)`: ignores host and port arguments from `pgx/v5`, resolves `Target` via `resolver.Lookup`, dials `DialStream`, and enforces hybrid post-quantum TLS 1.3 with ALPN `ndx-stream-v1`.
- `ConfigureConn(cfg *pgx.ConnConfig, d *Dialer) error`: sets `cfg.DialFunc` and disables system DNS via `cfg.LookupFunc`.
- `ConfigurePool(cfg *pgxpool.Config, d *Dialer) error`: configures `cfg.ConnConfig` with `ConfigureConn`.

## Package `github.com/ndx-au/ndx-pg/proxy`

### `ServerConfig` and `Server`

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

### `SessionEvent`

```go
type SessionEvent struct {
	Opened               bool
	Peer                 string
	Capability           w.ID
	Generation           uint64
	ToUpstream, ToClient int64
}
```

### `BridgeConfig` and `ClientBridge`

| Field | Type | Default | Description |
|---|---|---|---|
| `Dialer` | `*pgconn.Dialer` | Required | Validated overlay dialer |
| `MaxConnections` | `int` | `256` | Maximum concurrent local bridge sessions |
| `DialTimeout` | `time.Duration` | `15s` | Timeout for opening each overlay stream |

### Functions and methods

- `ValidateAddress(network, addr string, allowRemote bool) error`: enforces literal loopback TCP (`127.0.0.1` or `::1`, non-zero port, empty zone) unless `allowRemote` is true, or an absolute Unix socket path with no NUL bytes.
- `NewServer(c ServerConfig) (*Server, error)` and `(*Server).Serve(ctx context.Context) error`.
- `NewClientBridge(c BridgeConfig) (*ClientBridge, error)` and `(*ClientBridge).Serve(ctx context.Context, l net.Listener) error` (requires loopback TCP or a `0600` Unix socket).

## CLI `ndx-pg-proxy`

### Version

```bash
ndx-pg-proxy --version
```

### `serve` subcommand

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

### `connect` subcommand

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

## Private state JSON schema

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
