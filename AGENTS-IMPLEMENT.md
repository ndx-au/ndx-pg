# AGENTS-IMPLEMENT — Coding Agent Implementation Guide for `ndx-pg`

This file is written for coding agents integrating or extending `github.com/ndx-au/ndx-pg`.
It is intentionally concise, exact, and exempt from `ndx-ste`.

## 1. Repository Role and Hard Invariants

`ndx-pg` is the Apache-2.0 PostgreSQL-over-`ndx-ip` transport layer.
It provides:
- `pgconn/` — Go `github.com/jackc/pgx/v5` overlay dialer (`pgconn.NewDialer`, `ConfigureConn`, `ConfigurePool`).
- `proxy/` — byte-transparent `proxy.Server` (co-located with PostgreSQL) and `proxy.ClientBridge` (co-located with non-Go clients).
- `internal/stream/` — shared `ServiceRef` token validation (`Protocol == 6`) and post-handshake TLS 1.3 invariant check (`X25519MLKEM768` or `SecP384r1MLKEM1024`, `!DidResume`, `NegotiatedProtocol == transport.StreamALPN == "ndx-stream-v1"`).
- `cmd/ndx-pg-proxy/` — static `CGO_ENABLED=0` CLI (`--version`, `serve`, `connect`) supporting Mode 0 static bundles and Mode 1/2 live `snapshot.Follow` streams.

Non-negotiable invariants (never relax in any PR):
1. **Zero SQL parsing in production code:** `proxy/` and `pgconn/` forward opaque bytes (`io.Copy`). Only test fixtures (`proxy/proxy_test.go`) speak `pgproto3`.
2. **Zero plain-TCP fallback:** If `resolver.Lookup`, `Engine.DialStream`, or `stream.Check` fails, close the conn and return the error immediately.
3. **Cross-ALPN isolation:** Only `transport.StreamALPN` (`"ndx-stream-v1"`) is accepted. `"h2"` connections MUST fail closed.
4. **Loopback-only by default:**
   - `proxy.Server` rejects non-loopback TCP upstreams unless `AllowNonLoopbackUpstream: true`.
   - `proxy.ClientBridge` and `ndx-pg-proxy connect` reject non-loopback TCP listeners unconditionally, and require `0600` mode on Unix sockets.
5. **Immediate revocation teardown:** `proxy.relay` calls `disconnect(conn)` (closing underlying `tls.Conn.NetConn()` even if TLS write is blocked) whenever either half terminates — including when `transport.Engine.ApplyBundle` or `ApplyView` terminates revoked streams.
6. **Pure-Go cross-OS portability:** Keep `go.mod` pinned to `go 1.27.1` (run `go mod edit -go=1.27.1` after `go get` / `go mod tidy` on newer Go toolchains!) and maintain `CGO_ENABLED=0` across `linux/{amd64,arm64}`, `openbsd/{amd64,arm64}`, `freebsd/{amd64,arm64}`, and `darwin/arm64`.
7. **Public repo hygiene:** Zero internal hostnames, private lab IPs, secrets, or proprietary product dependencies. Always run `ndx-public-repo` checks before pushing.

## 2. How to Integrate `pgconn` in a Go Application (e.g. NDX Sentinel)

```go
d, err := pgconn.NewDialer(pgconn.Config{
    Engine:  engine, // *transport.Engine (implements pgconn.StreamDialer)
    Target:  "pg-primary.prod.ndx.internal", // or canonical "ndi:..."
    Service: "postgres", // optional, defaults to "postgres"
    Action:  "connect",  // optional, defaults to "connect"
    Port:    5432,       // optional, defaults to 5432
    Class:   1,          // optional, defaults to 1
    Suffix:  "ndx.internal",
})
if err != nil {
    return err
}

poolCfg, err := pgxpool.ParseConfig(dsn)
if err != nil {
    return err
}
if err := pgconn.ConfigurePool(poolCfg, d); err != nil {
    return err
}
pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
```

Key behavioral details:
- `ConfigureConn` / `ConfigurePool` sets BOTH `DialFunc` AND `LookupFunc` (bypassing OS DNS completely so `.ndx.internal` never leaks to system resolvers).
- `pgconn.Dialer.DialFunc()` ignores the `(network, addr)` arguments from `pgx` on every dial (including out-of-band `CancelRequest` connections) and resolves `cfg.Target` freshly against `engine.Snapshot()` via `resolver.Lookup` (strictly NOT `Discover`, so stale views fail closed with `w.STALE`).
- PostgreSQL TLS (`sslmode=disable` vs `verify-full`) is independent of NDX-IP's mandatory hybrid PQ TLS 1.3 tunnel; `ConfigureConn` preserves `cfg.TLSConfig` untouched if nested PG TLS is enabled.

## 3. Enrolling a PostgreSQL Service in `ndx-ip`

When provisioning an `ndx-ip` network (`github.com/ndx-au/ndx-ip/enrollment`):

```go
spec := w.ServiceSpec{
    Name:     "postgres",
    Protocol: 6,    // TCP
    Port:     5432,
    Class:    1,    // or 2 for higher consequence tier
}
net.AddServiceSpec(serverDeviceID, spec)
net.GrantServiceSpec(clientDeviceID, serverDeviceID, spec, "connect")
```

Note that `enrollment.Network.AddServiceSpec` and `GrantServiceSpec` require `ndx-ip >= 202f4fd` (this repo pins `c02fe35` or newer).
For streaming replication, publish a distinct service/action (e.g., `Name: "postgres-repl"`, `Action: "replicate"`) so application clients and standby replicas hold independent capability chains.

## 4. `cmd/ndx-pg-proxy` State & Online Reconnect Contract

- `state.json` MUST reside in a `0700` directory, have mode `0600`, and be owned by `os.Geteuid()`.
- Exclusive `flock` is held on `<state>.lock` (`O_NOFOLLOW`) for the process lifetime.
- Atomic pin persistence (`save`) writes a sibling tempfile, calls `fsync`, renames over `state.json`, and fsyncs the parent directory while preserving unknown JSON extension fields.
- In Mode 1 / Mode 2 (`Pin.OnlineMode == 1 || 2`), `follow()` subscribes to `s.Stream` with `minimum_generation = max(Pin.Generation, query.minimum_generation)`.
- `reconnect()` retries transient transport failures with exponential backoff (`1s` -> `30s`), resets backoff on any accepted view, and **terminates immediately** on any `*w.Error` trust error (`ROLLBACK`, `REVOKED`, `EQUIVOCATION`, `TRUST`, `POLICY`) or rejected `ApplyView` / pin persistence failure.

## 5. Verification Checklist for Changes

Run all of the following on a socket-enabled host (no skips permitted):

```bash
gofmt -l .
go mod tidy && go mod edit -go=1.27.1
CGO_ENABLED=0 GOTOOLCHAIN=local go vet ./...
CGO_ENABLED=0 GOTOOLCHAIN=local GOOS=openbsd GOARCH=amd64 go vet ./...
CGO_ENABLED=0 GOTOOLCHAIN=local GOOS=freebsd GOARCH=amd64 go vet ./...
for t in linux/amd64 linux/arm64 darwin/arm64 openbsd/amd64 openbsd/arm64 freebsd/amd64 freebsd/arm64; do
  CGO_ENABLED=0 GOTOOLCHAIN=local GOOS="${t%/*}" GOARCH="${t#*/}" go build ./cmd/ndx-pg-proxy
done
CGO_ENABLED=0 GOTOOLCHAIN=local go test -v -count=1 ./...
python3 tools/bundle_docs.py
```

When modifying `README.md` or `docs/*.md`, run the `ndx-ste` linter and rebuild `notebooklm/` via `python3 tools/bundle_docs.py`.
Append a session entry under `.progress/general/` following `.progress/README.md`.
