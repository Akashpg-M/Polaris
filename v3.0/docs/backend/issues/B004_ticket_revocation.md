# B004 — Ticket revocation

## Problem
An unconsumed device or dashboard ticket could remain usable after its source credential/key was revoked or its tenant became inactive.

## Root cause
Ticket consumption verified only ticket snapshot state and did not join current authority.

## Design
Device ticket issue/consume now requires a matching active, unexpired credential plus active device and tenant. Operator ticket issue/consume revalidates key status, expiry, role, tenant binding and tenant lifecycle for tenant-scoped keys. Consumption remains row-locked, atomic, and one-time.

## Files changed
PostgreSQL registry ticket operations and integration tests.

#### Schema/API impact
No schema or successful response changes. Invalid current authority returns the existing invalid-credential/forbidden behavior.

## Tenant/security impact
Revocation, rotation, suspension, deactivation, and device lifecycle now invalidate outstanding authority snapshots.

## Tests
Valid, already-consumed, expired, revoked credential/key, and suspended-tenant scenarios run against Compose PostgreSQL.

## Verification
Focused live-PostgreSQL integration and full Go suites passed on 2026-09-12.

## Compatibility
Valid tickets remain one-time and retain the configured TTL.

## Remaining risk
Gateway session revalidation remains the control for credentials revoked after a WebSocket is already established.
