# B009 - Connectivity scan starvation

## Scope and root cause

The lifecycle detector requested only the first 100 members below a last-seen cutoff. Because transitioned members remain in the sorted set for later lifecycle decisions, the same page was selected on every scan and later devices could remain ONLINE forever.

## Design decision

Each scan now walks the sorted set with a bounded Redis scan cursor and filters the returned pages against one fixed cutoff. This avoids offset-shift skips when a concurrent heartbeat changes a member's score. Every transition still uses the existing atomic compare-and-set Lua guard: the hash `last_seen_at` must equal the sorted-set score selected by the scan and the current lifecycle state must permit the transition. A heartbeat that advances `last_seen_at` while an old page is processed therefore wins and cannot be overwritten by that page; an entry moved during iteration is eligible again on the next periodic sweep rather than being permanently starved.

## Files changed

- `backend/internal/application/twin/connectivity.go`
- `backend/internal/application/twin/connectivity_integration_test.go`

## Schema, security, and tenancy

No schema or API changes were needed. Sorted-set members retain the tenant/device compound identity, and transition callbacks/events use that identity without weakening tenant boundaries.

## Verification

A live Redis integration test transitions 235 due devices, repeats the sweep, proves exactly one transition event per device, and directly simulates a fresh-heartbeat race. Focused and full dependency-backed Go suites passed on 2026-09-12.

## Rollback and remaining risk

The code can be rolled back without data migration. A single scan now performs enough bounded page reads to cover the due window; operational scan-duration metrics and very-large-fleet work partitioning remain part of later worker-observability/scaling work.
