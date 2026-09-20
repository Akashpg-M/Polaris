# B013 - Redis projection rebuild

## Problem and root cause

Redis latest-state loss required every device to emit new telemetry. The archive also lacked explicit boot-start metadata, so a safe reconstruction could not distinguish a newer boot from a delayed retired boot.

## Chosen design

An operator-triggered bounded reconstruction streams archived telemetry in deterministic tenant/device, boot-start, boot-ID, sequence, and row order and applies every candidate through the existing atomic Redis comparison script. It supports platform-wide, tenant, and tenant/device scopes, cancellation, configurable progress batches, repeat-safe execution, and no dashboard replay flood. Reconstructed `last_seen_at` uses durable ingestion time rather than rebuild time.

## Alternatives rejected

Selecting only the latest observation timestamp was rejected because it violates boot retirement and sequence semantics. Automatic full replay on every Engine start was rejected as expensive and unpredictable.

## Files and schema

Changed `init.sql`, the archiver, Redis projector, Registry API wiring, Engine bootstrap, and added the rebuild service/integration test. `telemetry_history.boot_started_at TIMESTAMPTZ NOT NULL` and a bounded-rebuild ordering index were added. Existing rows are backfilled with the earliest observation per device boot.

## API

`POST /api/v1/admin/projections/redis/rebuild` accepts optional `tenant_id`, `device_id`, and `batch_size` (1-1000). Platform administrators may run all scopes; tenant administrators are forced to their authoritative tenant. Tenant-scoped runs are audited.

## Recovery, security, and tests

PostgreSQL remains authority and Redis remains derived. Tests delete Redis state and rebuild multiple devices with out-of-order insertion, two boots, a delayed retired boot, sequence ordering, repeat execution, batching, cancellation, and empty history. The idempotent migration was executed against the Phase 1 database and focused tests passed.

## Compatibility and remaining risk

The endpoint is additive. Legacy schema-version-zero rows are intentionally excluded because they cannot satisfy the canonical envelope contract; their inferred boot timestamp is retained only for migration completeness.
