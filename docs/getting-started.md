---
type: Guide
title: "Getting Started with ndx-pg-proxy"
description: "Enroll a PostgreSQL service, start ndx-pg-proxy serve and connect, and test with psql."
tags: [ndx-pg, getting-started, cli, mode-0, mode-1, mode-2, psql]
status: stable
---

<!-- ndx-ste-mode: description -->

# Getting Started with ndx-pg-proxy

This guide explains how to expose a local PostgreSQL server over an `ndx-ip` overlay and reach that server from a client host.
Both hosts run the single static `ndx-pg-proxy` binary with zero kernel TUN setup.

## Prerequisites

Before you start, collect these artifacts from your `ndx-ip` enrollment workflow:

- Private state directories with mode `0700` owned by the service user on both hosts.
- Private `state.json` files with mode `0600` containing `DeviceID`, `WG`, `TLS`, `Pin`, `Endpoints`, and `Port`.
- For Mode 0: a signed CBOR bundle (`bundle.cbor`) that publishes the `postgres` service on TCP port `5432` with action `connect` and grants the client peer access.
- For Mode 1 or Mode 2: `Stream`, `CA`, `Cert`, and `Key` fields inside `state.json` pointing to the `ndx-ipd` `/v3/stream` endpoint.

## Step 1: Build the binary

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

## Step 2: Lock private state permissions

Create a private directory on each host and restrict the state file to the owning user:

```bash
mkdir -p -m 0700 /var/lib/ndx-pg
chmod 0600 /var/lib/ndx-pg/state.json
```

<!-- ndx-ste-mode: description -->

`ndx-pg-proxy` rejects startup if the parent directory mode differs from `0700`, if the state file mode differs from `0600`, or if another UID owns either path.
The binary acquires an exclusive non-blocking flock on `state.json.lock` to prevent concurrent pin updates.

## Step 3: Start the server proxy beside PostgreSQL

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

## Step 4: Start the client bridge and connect with `psql`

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

## Step 5: Stop the proxy cleanly

Send `SIGINT` or `SIGTERM` to `ndx-pg-proxy`.
The listener closes immediately, active overlay and upstream connections tear down, and the WireGuard engine exits without leaving stale goroutines.
