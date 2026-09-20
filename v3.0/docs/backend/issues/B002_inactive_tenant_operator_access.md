# B002 — Inactive tenant operator access

## Problem
Tenant-scoped operator keys remained valid when their tenant was suspended or deactivated.

## Root cause
Operator resolution read only `operator_api_keys` and never joined current tenant lifecycle.

## Design
Authoritative key resolution now joins `tenants`. TENANT_ADMIN, OPERATOR, and VIEWER keys require an existing ACTIVE tenant. A global PLATFORM_ADMIN remains valid so it can administer inactive tenants.

## Files changed
PostgreSQL registry repository and authority policy tests.

## Schema/API impact
No schema or response-shape change. Inactive tenant keys now receive the existing unauthenticated response.

## Tenant/security impact
Tenant suspension/deactivation is now an authorization boundary across every API using RegistryAPI middleware.

## Tests
Policy matrix covers ACTIVE, SUSPENDED, and DEACTIVATED for every supported role, missing tenant scope, and global platform administrators.

## Verification
The repository policy test and `go test ./...` passed on 2026-09-12.

## Compatibility
ACTIVE tenants and platform-admin administration are unchanged.

## Remaining risk
Unconsumed operator tickets are handled separately by B004.
