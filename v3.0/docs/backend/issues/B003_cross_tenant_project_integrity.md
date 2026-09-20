# B003 — Cross-tenant project integrity

## Problem
Devices and tasks could reference a project owned by another tenant.

## Root cause
Project foreign keys covered only globally unique `project_id`; application creation did not validate tenant ownership.

## Design
Projects now expose a composite unique key and devices/tasks have composite tenant-project foreign keys. Creation checks ownership before insertion and returns the existing stable not-found response. Task-level and requirements-level project scopes are normalized and conflicting inputs are rejected.

## Files changed
Schema, registry/orchestration repositories, task validation, and focused tests.

## Schema/API impact
An idempotent forward-compatible constraint block was added to `init.sql`. Cross-tenant references return 404; conflicting task project declarations return 400.

## Tenant/security impact
PostgreSQL independently enforces tenant ownership even if an application path regresses.

## Tests
Conflicting task scopes fail before persistence. Repository/HTTP database integration is exercised by the Compose verification because no test database was active during implementation.

## Verification
The initial Compose database had zero invalid device and task rows. The migration installed all three constraints. Focused unit, repository/HTTP PostgreSQL integration, and full Go suites passed on 2026-09-12. The migration counts violations and aborts with explicit remediation counts rather than rewriting them.

## Compatibility
Valid same-tenant and null project references remain supported.

## Remaining risk
Historical violations in another environment must be assigned or cleared explicitly before constraints can be applied.
