# B008 — Task-create outcome

## Problem
A task could be committed and then the API could report failure when immediate scheduling failed.

## Root cause
Task persistence and best-effort immediate assignment shared one error return path.

## Design
All request validation remains before persistence, including Polaris-planned target coordinates and consistent project scope. Once persisted, assignment/provider/dependency/conflict failures return the durable PENDING task with `scheduling:{status:"DEFERRED",reason}`. Successful immediate assignment returns `ASSIGNED`. B007 makes retries identify the same task.

## Files changed
Orchestration service/result contract, validation and integration tests, frontend contract inventory.

## Schema/API impact
Task-create response adds `scheduling`; error behavior changes only after successful persistence.

## Tenant/security impact
No scope changes. The durable task remains tenant-owned and reconcilable.

## Tests
Provider failure after persistence, exactly-one durable task, invalid planned target before persistence, and idempotent HTTP replay.

## Verification
Focused orchestration/HTTP tests and the full dependency-backed Go suite passed on 2026-09-12.

## Compatibility
Existing `task`, optional `command`, and `timing` fields remain.

## Remaining risk
Detailed provider rejection diagnostics remain optional B042 work.
