# B006 — Operator-key lifecycle

## Problem
Operator keys could only be bootstrapped or changed directly in PostgreSQL.

## Root cause
Phase 2 created the durable key model but no controlled administration API.

## Design
Authorized users can issue, list metadata, rotate, and revoke keys. Platform admins manage global and tenant keys. Tenant admins issue OPERATOR/VIEWER keys in their tenant and manage those keys or their own key. Secrets are random, returned once, and stored only as hashes. Rotation revokes the old key and inserts its replacement transactionally with audit/outbox state.

## Files changed
Registry model/repository/API, policy and PostgreSQL integration tests, frontend contract documentation.

## Schema/API impact
Adds `/api/v1/operator-keys` issue/list and `/:api_key_id/rotate|revoke`. No schema change.

## Tenant/security impact
Role escalation and cross-tenant management are denied; B004 invalidates outstanding tickets after rotation/revocation.

## Tests
Hierarchy policy, tenant boundaries, hash-only storage, authentication, rotate/revoke, metadata listing, and ticket invalidation.

## Verification
Focused live-PostgreSQL integration and the full dependency-backed Go suite passed on 2026-09-12.

## Compatibility
Bootstrap platform-admin behavior remains available for deployment recovery.

## Remaining risk
List pagination is deferred to B023; completed one-time-secret request replay is addressed by B007.
