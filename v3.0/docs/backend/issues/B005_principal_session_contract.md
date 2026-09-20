# B005 — Principal session contract

## Problem
Clients had to guess their authenticated role and tenant.

## Root cause
The backend had authorization middleware but no safe current-principal projection.

## Design
`GET /api/v1/me` returns principal ID, authoritative role, scope, permission names, tenant membership for tenant roles, and a separate optional selected tenant for global platform admins.

## Files changed
Authorization policy, Registry API, tests, and frontend contract inventory.

## Schema/API impact
New read endpoint; no schema change and no secrets are returned.

## Tenant/security impact
Client presentation can now follow server authority. Platform identity never pretends to be tenant-owned.

## Tests
All tenant roles, permission mapping, and platform selected-tenant separation.

## Verification
Focused and full Go suites passed on 2026-09-12.

## Compatibility
Existing routes and authentication remain unchanged.

## Remaining risk
The frontend must adopt this endpoint rather than retaining local role selection.
