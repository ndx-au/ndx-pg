---
type: Overview
title: "ndx-pg Overview"
description: "Architecture, transport invariants, and deployment scope for PostgreSQL over NDX-IP."
tags: [ndx-pg, ndx-ip, postgresql, post-quantum, wireguard, zero-trust]
status: stable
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
