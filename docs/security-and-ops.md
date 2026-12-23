---
type: Playbook
title: "Security and Operations Playbook"
description: "Hardening rules for pg_hba.conf, loopback guards, live revocation, connection caps, and PostgreSQL replication."
tags: [ndx-pg, security, operations, postgresql, revocation, replication]
status: stable
---

<!-- ndx-ste-mode: description -->

# Security and Operations Playbook

This playbook defines the operational controls required when you deploy `ndx-pg` in front of PostgreSQL.

## Rule 1: Keep PostgreSQL authentication mandatory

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

## Rule 2: Keep loopback guards enabled

`proxy.Server` rejects any TCP upstream outside `127.0.0.1` and `::1` unless `AllowNonLoopbackUpstream` (`--allow-non-loopback`) is explicitly set.
Keep `ndx-pg-proxy serve` co-located on the PostgreSQL host so traffic between the proxy and PostgreSQL never crosses an unencrypted LAN segment.

`proxy.ClientBridge` and `ndx-pg-proxy connect` reject non-loopback TCP listen addresses unconditionally.
This guard prevents operators from exposing an authenticated overlay bridge on `0.0.0.0` or a LAN interface.
When multiple OS users share a client host, bind `connect` to a `0600` Unix socket inside a `0700` directory instead of `127.0.0.1`.

## Rule 3: Plan live revocation and rollback defense

In Mode 1 and Mode 2, `ndx-pg-proxy` streams signed directory views continuously from `ndx-ipd`.
When an operator revokes a client device or removes a `ServiceGrant`:

1. `ndx-ipd` commits a higher generation containing the revocation tombstone.
2. `ndx-pg-proxy serve` activates the new view on the `transport.Engine`.
3. The engine closes all active `ndx-stream-v1` sessions belonging to the revoked peer.
4. `proxy.Server` closes the matching upstream PostgreSQL sockets immediately and rejects all future dials.

In Mode 0, replace the bundle atomically and restart `ndx-pg-proxy` to activate the higher generation.
The persistent pin refuses lower generation numbers and blocks bundle rollback attacks.

## Rule 4: Size connection limits and idle timeouts

Both `proxy.Server` and `proxy.ClientBridge` enforce a bounded connection semaphore (`MaxConnections`, default `256`).
Excess connections close immediately before dialing PostgreSQL, protecting `max_connections` on the database server.

`IdleTimeout` defaults to `0` (disabled) in `proxy.Server` so long-lived `LISTEN` channels and streaming replication sessions stay open during quiet periods.
If you embed `proxy.Server` for short-lived interactive workloads, set a positive `IdleTimeout` to reap stalled clients automatically.

## Rule 5: Configure streaming replication over `ndx-pg`

Physical and logical PostgreSQL replication run over the standard PostgreSQL v3 wire protocol.
To replicate across sites without opening port `5432` to the underlay network:

<!-- ndx-ste-mode: procedure -->

1. Publish a dedicated service such as `postgres-repl` on TCP port `5432` with action `replicate` and grant only the standby device ID.
2. Start `ndx-pg-proxy serve --service postgres-repl --action replicate --upstream 127.0.0.1:5432` on the primary host.
3. Start `ndx-pg-proxy connect --service postgres-repl --action replicate --target pg-primary.prod.ndx.internal --listen 127.0.0.1:15433` on the standby host.
4. Point `primary_conninfo` or `CREATE SUBSCRIPTION` on the standby at `host=127.0.0.1 port=15433`.

<!-- ndx-ste-mode: description -->

Because the primary and standby use separate service grants from application clients, revoking an application peer never disrupts replication.

## Rule 6: Isolate `ndx-pg` from HTTP/2 control planes

`ndx-pg` requires ALPN `ndx-stream-v1` (`transport.StreamALPN`) on both dial and accept paths.
An HTTP/2 client carrying ALPN `h2` cannot connect to `proxy.Server`, and `pgconn.Dialer` cannot dial an `h2` listener such as the NDX Sentinel `/ops/v1/*` server.
Reverse connections from the PostgreSQL server back to a client fail closed at the `ndx-ip` packet gate with `DENIED`.
