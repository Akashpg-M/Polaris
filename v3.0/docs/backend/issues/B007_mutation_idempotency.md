# B007 — Mutation idempotency

## Problem
Network retries of creation and secret-issuance POSTs could create duplicate durable outcomes.

## Root cause
Mutations had no durable request identity beyond generated resource IDs.

## Design
An optional `Idempotency-Key` is scoped by authoritative principal, tenant, and operation. A canonical request fingerprint is claimed in PostgreSQL before mutation. Completed non-secret operations replay their original status/data; different payload reuse returns 409. Concurrent duplicates wait briefly for first completion. Claims expire after 24 hours. Secret operations store only safe metadata and return `SECRET_ALREADY_ISSUED` on replay instead of storing or revealing raw secrets.

## Files changed
Schema, idempotency repository/handler guard, selected Registry/task endpoints, tests, and frontend contract inventory.

## Schema/API impact
Adds `idempotency_records` and optional `Idempotency-Key` handling to tenant/project/device/task creation and device/operator key issuance/rotation.

## Tenant/security impact
Keys cannot collide across principals or tenant scopes. Raw secrets are never stored in replay records.

## Tests
Same request replay, payload conflict, concurrent duplicate, tenant isolation, expiry, generated-ID replay, and secret replay denial.

## Verification
Focused live-PostgreSQL repository/HTTP tests and the full dependency-backed Go suite passed on 2026-09-12.

## Compatibility
Calls without the header retain prior behavior.

## Remaining risk
A process crash between the business transaction and replay completion leaves an IN_PROGRESS claim until expiry; removing that narrow window requires moving each mutation and completion into one shared transaction.
