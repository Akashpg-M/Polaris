# B001 — Predicted-zone tenant isolation

## Problem
The predicted-zone endpoint aggregated all archived telemetry and labeled mixed results with a hard-coded tenant.

## Root cause
The route did not resolve tenant scope and the strategy contract/query had no tenant parameter.

## Design
The protected handler now resolves authoritative tenant scope, requires an explicit tenant for platform admins, passes request context and tenant into the strategy, and the SQL enforces `tenant_id = $1`. The existing grid-density heuristic is unchanged.

## Files changed
Engine route wiring, predicted strategy, handler and strategy tests.

## Schema/API impact
No schema change. The endpoint now uses the standard `{data,request_id}` envelope and returns `400 TENANT_REQUIRED` or `503 PREDICTION_UNAVAILABLE` rather than an unscoped/false-success response.

## Tenant/security impact
Zone coordinates and counts are derived only from the selected authoritative tenant.

## Tests
Tenant principal cannot override scope; platform principal must select scope; cancellation propagates; opt-in PostgreSQL test proves isolated aggregation.

## Verification
Focused and full-suite results are recorded in the phase completion update.

## Compatibility
Consumers already reading `data` remain compatible; the obsolete top-level `status` field is removed.

## Remaining risk
The heuristic is intentionally simple and is not machine learning.
