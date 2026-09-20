# Polaris v3 Backend Resolution Queue

**Generated:** 2026-09-12  
**Source:** [backend_gap_audit.md](backend_gap_audit.md)  
**Policy:** fix exactly one approved issue per implementation run; add one issue-specific report under `docs/backend/issues/`; run focused tests plus the applicable regression suite; do not silently bundle unrelated cleanup.

## Priority order

| Order | ID | Severity | Category | Short title | Dependencies | State |
|---:|---|---|---|---|---|---|
| 1 | B001 | CRITICAL | Security/tenancy | Predicted zones leak cross-tenant telemetry | None | CLOSED — focused and full Go suites passed |
| 2 | B002 | HIGH | Authentication | Inactive tenants retain operator access | None | CLOSED — focused and full Go suites passed |
| 3 | B003 | HIGH | Data integrity | Cross-tenant project foreign keys | B032 recommended | CLOSED — migration, repository/HTTP integration, and Go suites passed |
| 4 | B004 | HIGH | Authentication | Tickets survive credential/key revocation | B002 | CLOSED — revocation, suspension, expiry, and reuse integration tests passed |
| 5 | B005 | HIGH | API/security | Missing authoritative `/me` contract | B002 | CLOSED — role/scope/permission matrix and full suite passed |
| 6 | B006 | HIGH | Identity admin | No supported operator-key lifecycle API | B002, B004 | CLOSED — lifecycle, hierarchy, hashing, and ticket invalidation tests passed |
| 7 | B007 | HIGH | API reliability | Mutation idempotency absent | B032 recommended | CLOSED — repository concurrency and HTTP replay tests passed |
| 8 | B008 | HIGH | Orchestration | Ambiguous task-create outcome | B007 | CLOSED — durable deferred outcome and idempotent retry tests passed |
| 9 | B009 | HIGH | Twin lifecycle | Connectivity scan starves after 100 | None | CLOSED — 235-device Redis sweep and heartbeat-race tests passed |
| 10 | B010 | HIGH | Gateway reliability | Redis subscribers do not recover | None | CLOSED — reconnect/state/cancellation tests and readiness wiring passed |
| 11 | B011 | HIGH | Kafka reliability | Spatial consumer exits on fetch error | None | CLOSED — transient recovery, recreation, cancellation, and offset tests passed |
| 12 | B012 | HIGH | Failure semantics | Valid telemetry is DLQ'd on transient outage | B011; B034 useful | CLOSED — valid events retry without DLQ or unsafe commit |
| 13 | B013 | HIGH | Disaster recovery | Redis projections cannot be rebuilt durably | B012 useful | CLOSED — controlled archive-to-Redis rebuild implemented and tested |
| 14 | B014 | HIGH | Scheduling | Pending-task starvation | None | CLOSED — durable due-time/backoff fairness implemented and tested |
| 15 | B015 | HIGH | Assignment | Candidate cap causes false no-match | None | CLOSED — bounded page-walking evaluation implemented and tested |
| 16 | B016 | HIGH | Capability contract | Missing `thermal_scan` catalog entry | B032 recommended | CLOSED — catalog seed and mapping contract test implemented |
| 17 | B017 | HIGH | Outbox | FAILED events invisible/unrecoverable | B030 useful | CLOSED — visibility, audited retry, readiness, and Compose broker recovery passed |
| 18 | B018 | HIGH | Lifecycle | Reconciliation bypasses audit/outbox | B017 | CLOSED — bounded transactional transitions implemented |
| 19 | B019 | HIGH | Command recovery | Corrupt command events lack DLQ | B034 useful | CLOSED — DLQ-before-commit and durable re-notification implemented |
| 20 | B020 | HIGH | API correctness | H3 IDs unsafe in browser JSON | None | CLOSED — hexadecimal string contract implemented |
| 21 | B021 | HIGH | Fleet API | Twin connectivity filter after pagination | B023 | CLOSED — filtered page walking with resumable cursor implemented |
| 22 | B028 | HIGH | Tenant integrity | Shared traffic allows cross-tenant influence | None | Queued |
| 23 | B029 | HIGH | Event reliability | Connectivity publication failures ignored | B017/B018 useful | Queued |
| 24 | B030 | HIGH | Operations | Health does not represent worker progress | B010/B011/B017 inform design | Queued |
| 25 | B022 | MEDIUM | Performance | Twin list N+1 queries | B021/B023 | CLOSED — bounded SQL bulk read and Redis pipeline implemented |
| 26 | B023 | MEDIUM | API consistency | Pagination metadata/contracts missing | None | CLOSED — signed collection contracts and frontend container build passed |
| 27 | B024 | MEDIUM | Diagnostics | Command-attempt history incomplete | None | Queued |
| 28 | B025 | MEDIUM | Data integrity | Device timestamps trusted | None | Queued |
| 29 | B026 | MEDIUM | Projection health | Mobility/traffic errors hidden | B030 useful | Queued |
| 30 | B027 | MEDIUM | Readiness | Spatial rebuild status is misleading | B030 useful | Queued |
| 31 | B031 | MEDIUM | Transport security | CORS/origins/server limits incomplete | None | Queued |
| 32 | B032 | MEDIUM | Deployment | No versioned migration framework | None | Queued early before schema work |
| 33 | B033 | MEDIUM | Observability | Request/correlation propagation inconsistent | B031 useful | Queued |
| 34 | B034 | MEDIUM | Operations | No bounded Kafka/DLQ/lag status | B017/B030 | Queued |
| 35 | B035 | MEDIUM | Audit API | Audit pagination/filtering absent | B023 | Queued |
| 36 | B036 | MEDIUM | Shutdown | Not all workers/sockets are drained | B010/B030 useful | Queued |
| 37 | B039 | MEDIUM | Database scale | Unbounded reconciler transactions | B018 | Queued |
| 38 | B037 | LOW/MEDIUM | Redis memory | Retired boots grow indefinitely | None | Queued |
| 39 | B038 | LOW | Redis hygiene | Stale gateway membership accumulates | None | Queued |
| 40 | B040 | OPTIONAL | History API | Tenant-scoped telemetry playback | B003/B023/B032 | Deferred pending product need |
| 41 | B041 | OPTIONAL | Spatial API | Fleet/viewport/traffic aggregates | B020/B026/B028 | Deferred pending product need |
| 42 | B042 | OPTIONAL | Orchestration UX | Candidate rejection diagnostics | B014/B015 | Deferred pending product need |
| 43 | B043 | OPTIONAL | Realtime UX | Browser task/command stream | B017/B018 | Deferred pending product need |
| 44 | B044 | NOT NEEDED | Routing | Persisted route history | Explicit future requirement | Closed as not needed |
| 45 | B045 | NOT NEEDED | Operations | Public raw Kafka/DLQ API | Use narrow admin workflow | Closed as not needed |

## Per-issue implementation checklist

For each approved queue item:

1. Reconfirm the cited behavior against the current branch and note any intervening changes.
2. Create `docs/backend/issues/<ID>_<short_name>.md` with scope, root cause, design decision, files changed, migrations, security/tenant analysis, tests, rollback/forward-recovery, and remaining risk.
3. Implement only that issue and required supporting changes.
4. Add a regression test that fails before the fix and proves the acceptance condition.
5. Run focused tests, `go test ./...`, Compose configuration validation, and the smallest relevant Compose verification script when Docker is available.
6. Update this queue state and the audit record; stop before starting the next issue.

## First issue acceptance gate

**B001 is complete only when:**

- the authenticated/requested tenant is explicitly passed from the handler to the prediction strategy;
- SQL includes an enforced tenant predicate;
- no response contains a hard-coded tenant ID;
- request cancellation/deadline is propagated;
- tenant A cannot observe coordinates/counts derived solely from tenant B;
- platform-admin behavior requires an explicit valid tenant scope;
- focused tests and the full Go suite pass;
- an issue report is added under `docs/backend/issues/`.
