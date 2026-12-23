# ndx-pg Roadmap

Plan revision: 2026-12-23. Product intent: [README.md](README.md). Workflow: [AGENTS.md](AGENTS.md).

## Scope and Exclusions

- **In scope:** Standalone Apache-2.0 Go tooling connecting PostgreSQL servers and clients over
  `github.com/ndx-au/ndx-ip` (`ndx-stream-v1` over WireGuard + mandatory hybrid PQ TLS 1.3):
  - `proxy/` — byte-transparent server-side (`Server`) and client-side (`ClientBridge`) stream
    proxies with live revocation teardown, bounded concurrency, and loopback/Unix upstream safety.
  - `pgconn/` — reusable Go `pgx/v5` `DialFunc` adapter with fail-closed `resolver.Lookup`,
    out-of-band `CancelRequest` support, and zero TCP fallback.
  - `cmd/ndx-pg-proxy` — pure-Go `CGO_ENABLED=0` CLI (`serve` and `connect`) for Mode 0 static
    bundles and Mode 1/2 live directory streams across Linux, OpenBSD, FreeBSD, and macOS.
- **Out of scope for M0–M1:** Embedding WireGuard or private keys inside PostgreSQL, maintaining
  a PostgreSQL fork, or building an SQL-parsing proxy. An optional zero-key `pg_ndx` RLS/audit
  extension is deferred to M2 pending concrete demand.

## Milestones

### M0 — Core Stream Proxy, `pgx/v5` Dialer, and `ndx-pg-proxy` CLI

- **Phases:** P00, P01
- **Release criterion:** Static `CGO_ENABLED=0` builds across Linux/OpenBSD/FreeBSD/macOS,
  end-to-end real `pgx/v5` wire protocol tests (Startup, Simple/Extended queries, `CancelRequest`,
  `Terminate`), and all negative security controls (unauthorized peer, reverse initiation,
  cross-ALPN `h2` rejection, classical TLS rejection, live revocation stream teardown, rollback,
  connection cap, and zero TCP fallback) pass with zero skips on a socket-enabled host.

### M1 — Live PostgreSQL 17/18/19 & Replication Qualification

- **Phases:** P02
- **Release criterion:** Live qualification against real PostgreSQL (`psql`, `pgx/v5`, Graphile,
  large `COPY`, `LISTEN/NOTIFY`, query cancellation, logical/physical streaming replication, and
  NAT relay failover via `ndx-relay`).

### M2 — Optional `pg_ndx` Verified-Context Extension (Conditional)

- **Phases:** P03 (deferred until a concrete multi-tenant RLS or delegated AI-agent audit
  workload requires database-visible `ndi:` / `cap_id` claims).
