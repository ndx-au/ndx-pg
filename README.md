<!-- ndx-ste-mode: description -->

# ndx-pg

`ndx-pg` connects PostgreSQL servers and clients across an `ndx-ip` overlay network (`github.com/ndx-au/ndx-ip`).
The repository supplies a pure-Go `pgx/v5` dialer, a byte-transparent proxy library, and the static `ndx-pg-proxy` CLI.
Every binary compiles with `CGO_ENABLED=0` across Linux, OpenBSD, FreeBSD, and macOS.

## What `ndx-pg` does

PostgreSQL stays untouched on its host and listens on a loopback socket or Unix domain socket.
`ndx-pg` carries the unmodified PostgreSQL v3 wire stream across userspace IPv6 ULA WireGuard and mandatory hybrid post-quantum TLS 1.3 (`X25519MLKEM768` or `SecP384r1MLKEM1024`) with ALPN `ndx-stream-v1`.
The proxy contains zero SQL parsers and never falls back to plain TCP.

- `pgconn`: embeds an overlay dialer directly in Go applications and NDX Sentinel services that use `github.com/jackc/pgx/v5`.
- `proxy`: runs `Server` beside PostgreSQL and `ClientBridge` beside non-Go clients such as `psql`, Python `psycopg`, Node `pg`, or Graphile.
- `cmd/ndx-pg-proxy`: packages both roles into one static binary with Mode 0 signed bundles and Mode 1 or Mode 2 live directory streams.

## Security guarantees

`ndx-pg` enforces strict transport and admission boundaries before a byte reaches PostgreSQL:

- Mandatory hybrid TLS 1.3: every connection rejects plaintext streams, classical TLS, TLS resumption, and wrong ALPN values such as `h2`.
- Default-deny admission: peers connect only when a signed `ServiceGrant` and `IPCapability` authorize the target device, port, and action.
- Live revocation teardown: revoking a peer closes active overlay and upstream connections immediately and blocks new dials.
- Loopback-by-default guards: `serve` restricts TCP upstreams to `127.0.0.1` or `::1` unless `--allow-non-loopback` is set, and `connect` always requires loopback TCP or a `0600` Unix socket.
- Independent PostgreSQL authentication: `ndx-pg` replaces network exposure only and never replaces PostgreSQL roles, SCRAM-SHA-256 passwords, or `pg_hba.conf` rules.

## Quick build

<!-- ndx-ste-mode: procedure -->

Build the static `ndx-pg-proxy` binary from the repository root:

```bash
CGO_ENABLED=0 go build -o ndx-pg-proxy ./cmd/ndx-pg-proxy
./ndx-pg-proxy --version
```

Run the test suite on a host with socket access:

```bash
CGO_ENABLED=0 go test -count=1 ./...
```

<!-- ndx-ste-mode: description -->

## Documentation

Read the complete manual under [docs/](docs/README.md):

- [Overview](docs/index.md): architecture, threat boundaries, and scope.
- [Getting started](docs/getting-started.md): run `ndx-pg-proxy serve` and `ndx-pg-proxy connect` in Mode 0, Mode 1, and Mode 2.
- [Go and pgx/v5 tutorial](docs/pgx-tutorial.md): embed `pgconn.NewDialer` in Go services and NDX Sentinel integrations.
- [Security and operations](docs/security-and-ops.md): `pg_hba.conf`, live revocation, connection caps, and replication.
- [API and CLI reference](docs/api-reference.md): Go packages, CLI flags, and private state JSON schema.
- [Coding agent implementation guide](AGENTS-IMPLEMENT.md): non-STE technical guide for coding agents.
- [NotebookLM bundle](notebooklm/ndx-pg.md): single-file documentation bundle rebuilt with `python3 tools/bundle_docs.py`.

## License

Apache License 2.0. See [LICENSE](LICENSE).
