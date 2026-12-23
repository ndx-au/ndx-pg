# Agent workflow — ndx-pg

`ndx-pg` is the public Apache-2.0 PostgreSQL integration for `github.com/ndx-au/ndx-ip`.
It provides byte-transparent NDX-IP stream proxying (`cmd/ndx-pg-proxy`, `proxy/`) and native
Go `pgx/v5` overlay dialing (`pgconn/`) over userspace WireGuard and mandatory hybrid
post-quantum TLS 1.3 (`ndx-stream-v1`).

## Standards

- **Public Apache-2.0 repository:** Never commit secrets, internal hostnames, private lab wiring,
  or proprietary product dependencies. Run `ndx-public-repo` hygiene checks before pushing.
- **Pure-Go static builds (`CGO_ENABLED=0`):** Keep every package and binary `CGO_ENABLED=0`
  compatible across `linux/{amd64,arm64}`, `openbsd/{amd64,arm64}`, `freebsd/{amd64,arm64}`,
  and `darwin/arm64` on Go `1.27.1+`.
- **Byte-transparent proxy discipline:** Never implement an ad-hoc SQL parser or silently fall
  back to unauthenticated TCP when NDX-IP admission, hybrid PQ TLS 1.3, or ALPN `ndx-stream-v1`
  negotiation fails.
- **PostgreSQL auth independence:** Preserve PostgreSQL's own SCRAM/TLS/role authentication
  layers; never recommend broad `trust` HBA rules solely because NDX-IP authenticated the stream.
- **dotProgress & roadmap:** Track roadmap milestones in [ROADMAP.md](ROADMAP.md) and append
  immutable session records under `.progress/general/` or `.progress/milestone/`.
- **CI runner policy:** Use ephemeral `ubuntu-latest` GitHub-hosted runners with `contents: read`
  and `persist-credentials: false`.
