---
okf_version: "0.2"
---

# Overview

* [ndx-pg Overview](../docs/index.md) - Architecture, transport invariants, and deployment scope for PostgreSQL over NDX-IP.

# Guide

* [Getting Started with ndx-pg-proxy](../docs/getting-started.md) - Enroll a PostgreSQL service, start ndx-pg-proxy serve and connect, and test with psql.
* [Embedding pgconn with pgx/v5](../docs/pgx-tutorial.md) - Dial PostgreSQL directly from Go applications and NDX Sentinel services without a local TCP bridge.

# Playbook

* [Security and Operations Playbook](../docs/security-and-ops.md) - Hardening rules for pg_hba.conf, loopback guards, live revocation, connection caps, and PostgreSQL replication.

# Reference

* [API and CLI Reference](../docs/api-reference.md) - Go package signatures, ndx-pg-proxy CLI flags, and private device state JSON schema.

# Generated

* [ndx-pg Documentation](ndx-pg.md) - Hierarchical concatenation of the ndx-pg manual for NotebookLM.
