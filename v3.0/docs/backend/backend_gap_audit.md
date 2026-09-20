# Polaris v3 Backend Gap Audit

**Audit date:** 2026-09-12  
**Scope:** `backend/`, backend-facing Compose configuration, PostgreSQL schema, Redis/Kafka flows, and API contracts consumed by the frontend  
**Mode:** first-run audit only; no production code was changed  
**Baseline verification:** `go test ./...` passed; `docker compose --env-file backend/deployments/.env.example -f backend/deployments/docker-compose.yml config --quiet` passed (the sandbox could not read the user's Docker CLI config, but Compose rendered successfully).

## Executive summary

Polaris v3 has a substantial, coherent backend foundation: authenticated Protobuf telemetry ingress, a canonical versioned event envelope, vehicle-identity Kafka partitioning, partition-aware manual commits, idempotent PostgreSQL archival, atomic Redis latest-state projection, distributed connection ownership, tenant-scoped registry and orchestration APIs, transactional outbox publication, task planning, durable commands, H3/R-tree spatial search, A*/Dijkstra road routing, live traffic overlays, health endpoints, Compose packaging, and regression tooling.

The backend is not yet safe to call production-ready. One endpoint has a confirmed cross-tenant data leak. Several other high-risk defects can violate tenant ownership, credential revocation, eventual processing, scheduling fairness, or recoverability. The green test suite does not cover those paths. The recommended approach is sequential: close the critical isolation defect first, then identity/schema boundaries, then worker recovery and starvation, then API and operational gaps.

Severity totals in this audit:

| Classification | Count |
|---|---:|
| Critical defect | 1 |
| High-risk defect | 23 |
| Medium/low defect or operability gap | 15 |
| Optional feature gap | 4 |
| Explicitly not needed now | 2 |

## Current architecture and data flow

1. A registered device obtains a short-lived connection ticket through the engine API and opens the gateway telemetry WebSocket.
2. The gateway consumes the ticket, revalidates device/tenant/credential state, enforces connection identity, validates each Protobuf frame, wraps it in the canonical telemetry envelope, and publishes to `telemetry.ingress` keyed by `tenant_id:device_id`.
3. Independent Kafka consumer groups archive telemetry in PostgreSQL, update Redis latest state and dashboard Pub/Sub, update in-memory spatial indexes, and derive shared traffic observations.
4. The engine exposes tenant-aware registry, twin, spatial, route, task, command, audit, and health APIs.
5. Registry and orchestration mutations write PostgreSQL state plus audit/outbox records in one transaction. The outbox relay publishes lifecycle and command events to Kafka.
6. The dispatcher resolves the device's fenced gateway lease, publishes a command through Redis Pub/Sub, and the owning gateway writes it to the device WebSocket. ACK/result frames advance durable command/task state.
7. The gateway relays normalized Redis dashboard events to tenant-filtered dashboard WebSockets.

## Controls confirmed as implemented

- Raw telemetry ordering uses `tenant_id:device_id`, not H3, as the Kafka partition key.
- Telemetry has deterministic event identity, boot identity, sequence, schema version, observation/ingestion time, correlation/causation, producer, tracing, and payload fields.
- Invalid frames and identity spoofing are rejected before Kafka publication.
- Telemetry archive inserts are idempotent with event and device-boot-sequence uniqueness.
- Redis state comparison/publication is atomic and classifies accepted, duplicate, out-of-order, new-boot, retired-boot, and boot-conflict events.
- The spatial consumer batches per partition, flushes on size/time, and manually commits the highest processed partition offset.
- Task, assignment, command, audit, and outbox state is durable in PostgreSQL.
- Device connection ownership is fenced by monotonically changing epochs.
- Registry and most orchestration repository reads include tenant predicates.
- Digital twins merge durable registry metadata with Redis reported state and distinguish never-connected, online, stale, and offline.
- Compose defines the application and infrastructure containers, health checks, dependency conditions, persistent volumes, restart policies, and log rotation.

## Detailed issue inventory

### B001 — Predicted-zone endpoint leaks telemetry across tenants

- **Area / status:** Security, tenancy, analytics API / CLOSED (2026-09-12; focused and full Go suites passed).
- **Current behavior:** `GET /api/v1/zones/predicted` authenticates a reader but does not pass the principal tenant. The query aggregates every row in `telemetry_history`, and returned zones are hard-coded to `alpha_logistics` (`cmd/engine/main.go:213`, `internal/application/orchestrator/predictive_strategy.go:32-71`).
- **Expected behavior / root cause:** Every analytics query must be scoped to the authoritative tenant. The strategy interface and SQL were written without a tenant parameter.
- **Severity / risk:** **CRITICAL**. A tenant can infer another tenant's fleet density and locations; platform behavior also attributes mixed data to the wrong tenant.
- **Affected components / impact:** Engine API, PostgreSQL telemetry history, predicted-zone feature, frontend map. This breaks the mandatory tenant-isolation boundary and can display foreign hotspots.
- **Suggested fix:** Resolve the tenant from the authenticated principal, change the strategy contract to require it, add `WHERE tenant_id=$1`, return that tenant in every zone, propagate request context, and standardize the response envelope.
- **Required tests / dependencies:** Seed two tenants with distinct coordinates; assert each tenant sees only its own clusters and a platform principal must explicitly select a tenant. No dependency on another issue. This is the first issue to fix.

### B002 — Suspended or deactivated tenants can retain operator API access

- **Area / status:** Authentication and tenant lifecycle / CLOSED (2026-09-12; policy matrix and full Go suite passed).
- **Current behavior:** `ResolveOperator` validates only the operator-key row. Unlike device authentication, it does not join or check `tenants.status` (`postgres_registry.go:91-109`).
- **Expected behavior / root cause:** Tenant-scoped keys must be rejected unless their tenant is ACTIVE. Tenant lifecycle and operator authentication were implemented independently.
- **Severity / risk:** **HIGH**. Suspension does not actually revoke registry, twin, task, routing, or dashboard access for existing tenant keys.
- **Affected components / impact:** All protected engine APIs and dashboard authentication; the frontend can continue operating a suspended tenant.
- **Suggested fix:** Join tenant state during operator resolution and ticket consumption; make tenant deactivation an authorization failure while preserving platform-admin access.
- **Required tests / dependencies:** ACTIVE/SUSPENDED/DEACTIVATED matrix for each role and dashboard ticket. Fix after B001.

### B003 — Project foreign keys permit cross-tenant device and task associations

- **Area / status:** PostgreSQL schema and tenant integrity / CLOSED (2026-09-12; migration and repository/HTTP integration tests passed).
- **Current behavior:** `devices.project_id` and `tasks.project_id` reference globally unique `projects(project_id)` without a composite tenant foreign key (`init.sql:94,163`). A caller can bind a tenant-A device/task to a known tenant-B project UUID.
- **Expected behavior / root cause:** `(tenant_id, project_id)` must reference the same pair in `projects`. Application filtering does not replace relational integrity.
- **Severity / risk:** **HIGH**. It creates cross-tenant associations, corrupts project filters and eligibility, and weakens every future join.
- **Affected components / impact:** Registry, tasks, candidate selection, PostgreSQL, project-scoped frontend views.
- **Suggested fix:** Add `UNIQUE(tenant_id,project_id)` and composite foreign keys; validate project ownership before insert and return a stable 4xx error.
- **Required tests / dependencies:** Attempt cross-tenant and same-tenant device/task creation at repository and HTTP levels; add forward-migration coverage.

### B004 — One-time connection tickets are not re-bound to current credential state

- **Area / status:** Device/dashboard authentication and revocation / CLOSED (2026-09-12; live lifecycle integration and full Go suites passed).
- **Current behavior:** Device and operator ticket consumption verifies the ticket row/hash/expiry but does not re-check the referenced credential/key status and expiry; operator tickets also omit tenant status (`postgres_registry.go:466-527`).
- **Expected behavior / root cause:** Revocation must invalidate both existing sessions and any unconsumed ticket immediately. Ticket state is treated as a snapshot of authority.
- **Severity / risk:** **HIGH**. A ticket issued just before revocation can establish a session during its TTL.
- **Affected components / impact:** Engine ticket APIs, gateway WebSockets, dashboard WebSocket.
- **Suggested fix:** Consume tickets transactionally with joins and current-state predicates; mark invalid tickets unusable; retain continuous device-session revalidation.
- **Required tests / dependencies:** Issue, revoke/suspend, then consume; test expiry and one-time semantics. B002 should be included in the operator path.

### B005 — No authoritative operator-session endpoint

- **Area / status:** API contract and frontend authorization / CLOSED (2026-09-12; role/scope/permission matrix and full Go suites passed).
- **Current behavior:** There is no `/api/v1/me` (or equivalent) that returns authenticated key identity, role, tenant scope, and permissions. The frontend must infer or locally select these values.
- **Expected behavior / root cause:** The server must be the source of truth for session scope and permitted actions.
- **Severity / risk:** **HIGH** because client-side role assumptions can produce misleading access controls, even though server middleware still blocks forbidden mutations.
- **Affected components / impact:** Registry middleware, frontend bootstrap, navigation/action gating, platform-admin tenant selection.
- **Suggested fix:** Add a read-only session endpoint derived solely from the authenticated principal and central authorization policy.
- **Required tests / dependencies:** Role/tenant/permission matrices; never echo token material. Depends on B002 for inactive-tenant semantics.

### B006 — Operator credentials cannot be provisioned, rotated, or revoked through supported APIs

- **Area / status:** Identity administration / CLOSED (2026-09-12; lifecycle, hierarchy, secret-storage, and full Go suites passed).
- **Current behavior:** The schema supports operator API keys, but runtime creation is limited to a bootstrapped platform-admin token; there are no supported management endpoints.
- **Expected behavior / root cause:** Platform admins should create tenant admins; tenant admins should manage allowed tenant roles; secrets should be shown once, hashed, expirable, rotatable, revocable, and audited.
- **Severity / risk:** **HIGH** operational/security gap. Teams otherwise need direct database changes and cannot reliably demonstrate the Phase 2 role lifecycle.
- **Affected components / impact:** Registry API/store, audit/outbox, frontend administration.
- **Suggested fix:** Implement a small key-management surface using the existing token primitives and authorization matrix; avoid a generalized IAM subsystem.
- **Required tests / dependencies:** Scope, role-escalation denial, secret hashing, rotation/revocation, active-session/ticket reaction. Depends on B002/B004.

### B007 — Mutating APIs lack idempotency keys

- **Area / status:** API reliability / CLOSED (2026-09-12; concurrent repository and HTTP replay suites passed).
- **Current behavior:** Retried create requests generate new tenants/projects/devices/tasks/credentials rather than replaying the original outcome.
- **Expected behavior / root cause:** Network retries of non-idempotent mutations should produce the same stored result for the same actor/tenant/idempotency key and reject payload mismatch.
- **Severity / risk:** **HIGH**. Client timeouts can duplicate work, especially task creation and secret issuance.
- **Affected components / impact:** Registry and orchestration APIs, PostgreSQL, frontend retry behavior.
- **Suggested fix:** Add a bounded PostgreSQL idempotency ledger for selected POST operations, storing request fingerprint and response/result reference.
- **Required tests / dependencies:** Concurrent duplicate request, completed replay, conflicting payload, tenant/actor isolation, expiry policy. Schema migration work should follow B003.

### B008 — Task creation can return failure after the task was durably created

- **Area / status:** Orchestration transaction boundary / CLOSED (2026-09-12; durable deferred outcome and full Go suites passed).
- **Current behavior:** the service persists a PENDING task, then performs eligibility/assignment. A Redis/module/assignment error can make the HTTP call fail although the task remains stored; a retry then creates another task.
- **Expected behavior / root cause:** The API should return the durable PENDING task when immediate assignment is unavailable, or use a clearly recoverable asynchronous contract.
- **Severity / risk:** **HIGH**. Users receive ambiguous outcomes and duplicate tasks.
- **Affected components / impact:** Task service/handler, Redis, module registry, frontend task composer.
- **Suggested fix:** Treat post-persistence assignment failure as deferred scheduling unless validation itself failed; pair with B007.
- **Required tests / dependencies:** Fail Redis/candidate provider after insert and assert a single visible PENDING task with a successful deterministic response. Depends on B007 for retry safety.

### B009 — Connectivity scans permanently starve devices after the first 100 expired members

- **Area / status:** Digital-twin lifecycle / CLOSED (2026-09-12; 235-device live Redis sweep, race, and full Go suites passed).
- **Current behavior:** the detector always reads the oldest 100 expired members with offset zero, but transitioned members remain in the sorted set (`connectivity.go:54`). Subsequent scans repeatedly inspect the same members.
- **Expected behavior / root cause:** Every due member must eventually be processed; unchanged OFFLINE entries must not block the scan cursor.
- **Severity / risk:** **HIGH**. At fleet scale, devices after the first page never become STALE/OFFLINE and remain in spatial eligibility.
- **Affected components / impact:** Redis lifecycle detector, mobility eviction, twin status/events, task assignment, frontend fleet status.
- **Suggested fix:** drain/paginate by score and remove or reschedule terminal entries atomically; preserve new telemetry races with compare-and-set semantics.
- **Required tests / dependencies:** More than 100 devices, concurrent heartbeat during scan, repeated scans, transition-event uniqueness.

### B010 — Gateway Redis subscribers do not reconnect and readiness cannot detect their loss

- **Area / status:** Real-time delivery / CLOSED (2026-09-12; reconnect/state/cancellation and full Go suites passed).
- **Current behavior:** dashboard and command subscribers run one `Subscribe`/channel loop and exit when the subscription closes (`gateway/main.go:166-174`, `device_connections.go:199-230`). Gateway readiness only pings Redis.
- **Expected behavior / root cause:** Long-lived subscribers must reconnect with bounded backoff and expose loop health/progress.
- **Severity / risk:** **HIGH**. After a transient Redis outage, telemetry dashboards or live commands can remain dead while `/readyz` is green until gateway restart.
- **Affected components / impact:** Gateway, Redis Pub/Sub, dashboard WebSocket, device command delivery.
- **Suggested fix:** managed subscriber loops with context-aware retry/backoff, health state, last-message/last-reconnect metrics, and shutdown waits.
- **Required tests / dependencies:** Force Pub/Sub disconnect/restart Redis, assert automatic recovery and readiness degradation.

### B011 — Spatial Kafka consumer exits permanently on a fetch error

- **Area / status:** Telemetry stream recovery / CLOSED (2026-09-12; retry/recreation/offset and full Go suites passed).
- **Current behavior:** a non-cancellation `FetchMessage` error is sent to the loop and causes `Start` to return instead of retrying/recreating the reader.
- **Expected behavior / root cause:** transient broker/network failures should pause processing and recover without a process restart while preserving partition order.
- **Severity / risk:** **HIGH**. Spatial/Redis state can silently stop advancing.
- **Affected components / impact:** Engine consumer group, Redis projection, spatial engine, dashboard and matching.
- **Suggested fix:** classify fetch errors, retry with jittered backoff, recreate the reader when necessary, and report progress health.
- **Required tests / dependencies:** Inject transient/repeated fetch failures, recover, verify no unsafe commits and graceful cancellation.

### B012 — Valid telemetry is DLQ'd after a short dependency outage with no replay path

- **Area / status:** At-least-once failure semantics / CLOSED (2026-09-12; transient retry/commit/DLQ regression suite passed).
- **Current behavior:** projection retries are short and bounded; exhaustion publishes otherwise valid telemetry to the DLQ and commits past it. No supported replay/quarantine workflow restores state.
- **Expected behavior / root cause:** permanent validation failures belong in a DLQ; transient dependency failures need durable delayed retry or an operationally complete replay path.
- **Severity / risk:** **HIGH**. A Redis outage can create permanent gaps in latest state, spatial state, routing traffic, and dashboards.
- **Affected components / impact:** Kafka consumer, Redis, DLQ, engine, operations.
- **Suggested fix:** use retry topics with backoff or block the partition under a configurable retry budget; add a safe replay tool and DLQ reason schema before committing exhausted transient failures.
- **Required tests / dependencies:** Long Redis outage, recovery, ordering, retry exhaustion, replay idempotency, multiple partitions.

### B013 — Redis state loss has no automated reconstruction from durable telemetry

- **Area / status:** Disaster recovery / CLOSED (2026-09-12; archive ordering, boot retirement, batching, cancellation, and repeat-rebuild integration passed).
- **Current behavior:** mobility startup rebuilds from Redis twins. PostgreSQL has archived telemetry, but no recovery job reconstructs Redis/latest spatial state if Redis persistence is lost.
- **Expected behavior / root cause:** Redis is a projection and must be reproducibly rebuildable from a durable authority.
- **Severity / risk:** **HIGH**. Redis volume loss empties twins and spatial state until every device emits again.
- **Affected components / impact:** Redis, telemetry archive, mobility startup, dashboard/twins/matching.
- **Suggested fix:** add a bounded per-tenant latest-telemetry reconstruction workflow with the same boot/sequence comparison semantics.
- **Required tests / dependencies:** Delete projection state, rebuild from archive, verify retired boots/out-of-order safety and fleet-scale batching. Benefits from B012 replay tooling.

### B014 — Pending task reconciliation can starve later tasks indefinitely

- **Area / status:** Scheduler fairness / CLOSED (Phase 2 remediation).
- **Current behavior:** each pass selects the same top 50 PENDING tasks ordered by priority/time (`postgres_orchestration.go:73-79`). Ineligible high-priority tasks remain PENDING and can occupy the window forever.
- **Expected behavior / root cause:** every eligible pending task must eventually be reconsidered without violating priority.
- **Severity / risk:** **HIGH**. Later tasks may never assign.
- **Affected components / impact:** Reconciler, tasks, frontend task queue.
- **Suggested fix:** use a retry/next-evaluation timestamp, skip-locked claims, fair cursor, or bounded priority aging; record why/when a task will be retried.
- **Required tests / dependencies:** More than 50 permanently ineligible tasks followed by an eligible task; concurrent reconcilers and expiry.

### B015 — Candidate truncation can report no eligible device when one exists

- **Area / status:** Assignment correctness / CLOSED (Phase 2 remediation).
- **Current behavior:** raw/proposed candidates are capped (default 50) before all operational eligibility checks. Offline/busy early candidates can hide an eligible later device.
- **Expected behavior / root cause:** limits should bound cost without changing “eligible exists” into a false negative.
- **Severity / risk:** **HIGH** at fleet scale. Tasks remain pending despite available devices.
- **Affected components / impact:** Eligibility repository, candidate providers, mobility matching, scheduler.
- **Suggested fix:** push lifecycle/capability/project/assignment predicates into candidate selection, paginate candidate evaluation, and cap only after eligibility.
- **Required tests / dependencies:** More than 50 candidates where only a later device qualifies; spatial and non-spatial providers.

### B016 — Thermal scan tasks require a capability absent from the catalog

- **Area / status:** Capability/task contract / CLOSED (Phase 2 remediation).
- **Current behavior:** command policy maps scan tasks to `thermal_scan`, but `init.sql` does not seed that capability.
- **Expected behavior / root cause:** every built-in task type's required capability must exist and be assignable.
- **Severity / risk:** **HIGH** feature defect. Thermal scans cannot be configured or scheduled in a clean deployment.
- **Affected components / impact:** Schema seed, device capabilities, task planner/composer.
- **Suggested fix:** add the catalog entry through a migration and add a contract test enumerating built-in task-capability mappings.
- **Required tests / dependencies:** Fresh and upgraded database; assign capability; create and deliver a thermal scan.

### B017 — Permanently failed outbox events are invisible and unrecoverable

- **Area / status:** Transactional outbox operations / CLOSED (Phase 2 remediation; Compose recovery verification passed).
- **Current behavior:** after ten attempts events become `FAILED`; there is no API, metric, alert state, or supported retry operation. The relay is absent from engine health/readiness (`postgres_registry.go:597-602`, `engine/main.go:220-265`).
- **Expected behavior / root cause:** durable publication failures must be observable and safely retryable.
- **Severity / risk:** **HIGH**. Registry/command lifecycle events can remain permanently unpublished while services report ready.
- **Affected components / impact:** Outbox relay/store, Kafka, health, frontend lifecycle views.
- **Suggested fix:** expose authenticated outbox status/metrics, include relay progress in readiness, add audited retry for FAILED records, and use jittered backoff.
- **Required tests / dependencies:** Broker outage past max attempts, health/metrics, authorized replay, duplicate-safe publication.

### B018 — Reconciliation transitions bypass audit and outbox lifecycle events

- **Area / status:** Durable lifecycle consistency / CLOSED (Phase 2 remediation).
- **Current behavior:** expiry, timeout, and some reconciler-driven task/command transitions are bulk SQL updates without matching audit/outbox records.
- **Expected behavior / root cause:** externally meaningful lifecycle changes should use one transactional transition primitive that also records audit/outbox state.
- **Severity / risk:** **HIGH**. Durable rows change without recoverable events; operators and future live UIs miss failures/expiry.
- **Affected components / impact:** Reconciliation store, tasks/commands, audit, Kafka lifecycle topics.
- **Suggested fix:** process bounded claimed rows and write transitions plus outbox/audit atomically.
- **Required tests / dependencies:** ACK timeout, task expiry, max retries, cancellation/retry event sequences. Coordinate with B017.

### B019 — Corrupt command events are committed without a command DLQ

- **Area / status:** Command dispatcher recovery / CLOSED (Phase 2 remediation).
- **Current behavior:** malformed/invalid command envelopes can be skipped and committed. PostgreSQL remains authoritative, but an already connected device may receive no new notification until another reconciliation trigger.
- **Expected behavior / root cause:** poison command events need an attributable DLQ/quarantine record; durable pending work must be re-notified.
- **Severity / risk:** **HIGH** for recoverability and diagnostics.
- **Affected components / impact:** Kafka dispatcher group, command topic, online device delivery.
- **Suggested fix:** publish a command DLQ envelope before commit and have reconciliation republish due durable commands safely.
- **Required tests / dependencies:** Corrupt JSON/schema, DLQ failure, commit ordering, recovery without reconnect.

### B020 — H3 identifiers are serialized as unsafe JavaScript numbers

- **Area / status:** Spatial API contract / CLOSED (Phase 2 remediation).
- **Current behavior:** mobility state declares `H3Cell uint64 json:"h3_cell"` (`model/model.go:28`). H3 IDs can exceed JavaScript's exact integer range.
- **Expected behavior / root cause:** opaque 64-bit identifiers must cross JSON as strings.
- **Severity / risk:** **HIGH** API correctness. Browser rounding can change cells and break comparisons/map overlays.
- **Affected components / impact:** Mobility APIs, task planning payloads, frontend map/state.
- **Suggested fix:** serialize H3 cells canonically as hexadecimal/string values and accept only the documented form.
- **Required tests / dependencies:** Maximum-range round trip through JSON and frontend type contract.

### B021 — Twin connectivity filtering happens after page truncation

- **Area / status:** Fleet API correctness / CLOSED (Phase 2 remediation).
- **Current behavior:** `listTwins` fetches one device page, builds each twin, then applies `connectivity_status`. Matching devices after that page are invisible.
- **Expected behavior / root cause:** filters must be applied before a stable page is formed, with a cursor over the filtered result.
- **Severity / risk:** **HIGH**. “online/offline fleet” views can be incomplete or empty.
- **Affected components / impact:** Registry API, Redis, fleet frontend.
- **Suggested fix:** maintain/query connectivity as an indexed projection or paginate internally until a full filtered page is produced; return cursor metadata.
- **Required tests / dependencies:** Mixed statuses across multiple pages and concurrent updates. Align with B023.

### B022 — Twin listing performs N+1 PostgreSQL and Redis operations

- **Area / status:** Query scalability / CLOSED (Phase 2 remediation).
- **Current behavior:** after listing devices, each twin re-fetches its device, capabilities, and Redis hash.
- **Expected behavior / root cause:** fleet pages should use bounded bulk queries/pipelines.
- **Severity / risk:** **MEDIUM**. Latency and dependency load grow linearly with several round trips per device.
- **Affected components / impact:** Registry store/API, PostgreSQL, Redis, frontend fleet load time.
- **Suggested fix:** bulk capability query plus Redis pipeline; reuse the already-fetched device records.
- **Required tests / dependencies:** Query-count assertion and 100-device latency/load test. Best done with B021/B023.

### B023 — Collection APIs do not provide reliable pagination metadata

- **Area / status:** API consistency / CLOSED (Phase 2 remediation; containerized frontend build passed).
- **Current behavior:** devices/tasks/commands return raw arrays, silently replace invalid limits, and generally omit `next_cursor`/`has_more`; projects/audit are fixed at 100.
- **Expected behavior / root cause:** bounded collections need validated parameters, deterministic sort, and explicit continuation metadata.
- **Severity / risk:** **MEDIUM**. Frontends cannot distinguish end-of-data from truncation and can skip/duplicate rows.
- **Affected components / impact:** Registry, twins, tasks, commands, audit, frontend tables.
- **Suggested fix:** standardize a cursor-page envelope and stable `(sort_key,id)` cursors; return 400 for invalid limits.
- **Required tests / dependencies:** Empty/exact/overfull pages, equal timestamps, invalid/tampered cursors, tenant isolation.

### B024 — Command attempt history is incomplete and not queryable

- **Area / status:** Command diagnostics / OPEN.
- **Current behavior:** `command_attempts` is written on delivery preparation but is not finalized consistently for write failure, ACK/result, timeout, or reconciliation and has no API.
- **Expected behavior / root cause:** each attempt should have a complete outcome/timing/error record.
- **Severity / risk:** **MEDIUM**. Operators cannot explain retries, delivery latency, or terminal failure.
- **Affected components / impact:** Gateway delivery, orchestration repository, admin UI.
- **Suggested fix:** finalize attempt records in the same durable transition operations and add tenant-scoped command-attempt reads.
- **Required tests / dependencies:** Successful, lost ACK, socket failure, timeout, manual retry, wrong-device ACK.

### B025 — Device-supplied ACK/result timestamps are accepted without sanity checks

- **Area / status:** Command data integrity / OPEN.
- **Current behavior:** devices can report arbitrary `received_at`/`completed_at` values, which are stored in lifecycle state.
- **Expected behavior / root cause:** server receipt time must be authoritative; device time may be retained separately after bounded validation.
- **Severity / risk:** **MEDIUM**. Malicious or skewed clocks corrupt durations and ordering.
- **Affected components / impact:** Gateway protocol, commands/tasks, metrics and UI timelines.
- **Suggested fix:** record server timestamps, validate optional device timestamps against creation/now bounds, and expose both explicitly if needed.
- **Required tests / dependencies:** Far past/future, before command creation, missing timestamp, normal skew.

### B026 — Derived spatial/traffic projection failures are silently discarded

- **Area / status:** Projection consistency / OPEN.
- **Current behavior:** state fanout and traffic consumption ignore projector errors. Primary state may commit while mobility rejects capacity/quality/update and no health state exposes divergence.
- **Expected behavior / root cause:** optional projections may not block the authoritative pipeline, but failure must be measured, logged with identity, and recoverable.
- **Severity / risk:** **MEDIUM**. Matching/routing can silently diverge from latest state.
- **Affected components / impact:** State fanout, mobility spatial manager, traffic manager, readiness/metrics.
- **Suggested fix:** classify projection outcomes, add counters/last-error/degraded state, and provide rebuild/retry behavior.
- **Required tests / dependencies:** Capacity, invalid observation, stale update, traffic refresh error, recovery.

### B027 — Mobility readiness misreports spatial rebuild failure

- **Area / status:** Module readiness contract / OPEN.
- **Current behavior:** startup marks the module DEGRADED when Redis rebuild fails but does not fail startup when `Required=true`; the component map still reports spatial READY based only on configuration.
- **Expected behavior / root cause:** required component failure must affect readiness consistently, and component status must reflect real initialization.
- **Severity / risk:** **MEDIUM**. Deployment can route traffic to an empty spatial index under misleading health detail.
- **Affected components / impact:** Mobility module, engine `/readyz`, orchestration matching.
- **Suggested fix:** track component states separately; fail required startup or readiness until rebuild succeeds; offer controlled retry.
- **Required tests / dependencies:** Loader failure for required/optional module, later successful rebuild, component/top-level agreement.

### B028 — Traffic-derived routing is globally shared across tenants

- **Area / status:** Multi-tenant architecture / OPEN.
- **Current behavior:** only `SHARED_TRUSTED` traffic scope is implemented; all road telemetry can influence every tenant's route costs (`config.go:92-93`).
- **Expected behavior / root cause:** production multi-tenant deployments need an explicit isolation choice. Shared traffic is acceptable only for mutually trusted/public aggregate inputs.
- **Severity / risk:** **HIGH** integrity concern. One tenant can influence another tenant's routes through false speed observations.
- **Affected components / impact:** Traffic consumer/manager, routing engine, all route/task consumers.
- **Suggested fix:** retain shared mode as explicit opt-in and implement a simple tenant-private overlay mode or disable telemetry-derived overlays in untrusted multi-tenant deployments.
- **Required tests / dependencies:** Tenant-A observation cannot change tenant-B route in private mode; config/readiness clearly reports scope.

### B029 — Connectivity transition publication errors are ignored

- **Area / status:** Lifecycle event reliability / OPEN.
- **Current behavior:** after changing Redis connectivity state, the detector discards Kafka writer errors (`connectivity.go:79`).
- **Expected behavior / root cause:** a recoverable state transition event must be retried/outboxed or failure must leave a durable retry marker.
- **Severity / risk:** **HIGH**. A transition can be permanently absent from Kafka even though state changed.
- **Affected components / impact:** Connectivity detector, Kafka lifecycle consumers, audit/real-time UI.
- **Suggested fix:** persist transition events to PostgreSQL outbox or a Redis durable retry structure and publish idempotently.
- **Required tests / dependencies:** Kafka outage at transition, recovery, duplicate scan, single event identity. Coordinate with B018/B017.

### B030 — Health endpoints check dependencies, not critical loop progress

- **Area / status:** Health/observability / OPEN.
- **Current behavior:** several workers are absent from probes; dispatcher health is initialized without demonstrating consumption progress; Redis subscriber loss is invisible.
- **Expected behavior / root cause:** liveness should show internal loop progress/deadlock, while readiness should show ability to fulfill the service's assigned responsibilities.
- **Severity / risk:** **HIGH** operational defect. A green instance may not publish, consume, dispatch, or stream.
- **Affected components / impact:** Engine/gateway probes, outbox, dispatcher, reconciler, detector, subscribers, orchestration.
- **Suggested fix:** shared worker-health model with started/running/last-success/last-error/lag timestamps and responsibility-aware readiness.
- **Required tests / dependencies:** Kill/stall each loop independently and assert probe transitions/recovery. Incorporates B010/B011/B017.

### B031 — Internet-facing HTTP/WebSocket hardening is incomplete

- **Area / status:** Transport security / OPEN.
- **Current behavior:** wildcard origins, permissive WebSocket origin checks, unauthenticated gateway metrics, and HTTP servers without header/read/idle limits are used. Cross-origin allowed headers also omit request/correlation/tracing headers the clients may send.
- **Expected behavior / root cause:** deployment-configured origins, bounded server timeouts/header sizes, protected operational endpoints, and consistent preflight headers.
- **Severity / risk:** **MEDIUM** (HIGH if directly internet exposed without a trusted reverse proxy).
- **Affected components / impact:** Engine/gateway, browsers, dashboards, deployment ingress.
- **Suggested fix:** explicit origin configuration, strict WebSocket origin validation, server timeout/size settings, metrics authentication/network restriction, and documented proxy/TLS trust boundary.
- **Required tests / dependencies:** Allowed/denied origin, preflight with tracing headers, slow-header connection, metrics authorization.

### B032 — Database changes use one mutable SQL script instead of versioned migrations

- **Area / status:** Deployment and schema evolution / OPEN.
- **Current behavior:** `init.sql` contains both fresh schema and forward edits and is reapplied by deployment scripts, without a migration ledger or ordered immutable versions.
- **Expected behavior / root cause:** releases should apply once, record version/checksum, and be testable from every supported prior schema.
- **Severity / risk:** **MEDIUM**. Complex ALTER/backfill changes can be partially applied or become difficult to reason about and roll forward.
- **Affected components / impact:** PostgreSQL deployment, Compose startup, all schema fixes.
- **Suggested fix:** adopt a minimal numbered migration runner and retain a generated/validated fresh-schema path.
- **Required tests / dependencies:** Empty database, upgrade from current schema, repeat run, interrupted migration. Needed before riskier B003/B007 migrations.

### B033 — Request/correlation context is inconsistent at HTTP boundaries

- **Area / status:** API tracing / OPEN.
- **Current behavior:** request IDs are created lazily by response helpers, incoming values are accepted without length/format policy, background contexts replace request context in predicted zones, and CORS omits correlation/tracing headers.
- **Expected behavior / root cause:** one middleware should establish sanitized request/correlation/trace context before handlers and return it on every response/log/event.
- **Severity / risk:** **MEDIUM**. Incident traces and causality break across API, outbox, Kafka, and logs.
- **Affected components / impact:** All handlers, audit/outbox, logs, frontend error reporting.
- **Suggested fix:** global middleware with bounded IDs, W3C trace propagation, response headers, and structured access logs.
- **Required tests / dependencies:** Valid/invalid/oversize IDs, errors/panics, audit/outbox propagation, CORS.

### B034 — Kafka/DLQ/outbox/consumer lag lacks a supported operational view

- **Area / status:** Operability / OPEN.
- **Current behavior:** runtime tools/scripts can call broker utilities, but the application exposes no bounded status for group lag, DLQ counts/reasons, failed outbox records, or projection age.
- **Expected behavior / root cause:** operators need a secure summary and controlled workflows, not public raw Kafka access.
- **Severity / risk:** **MEDIUM**. Backlog and poison events are discovered late.
- **Affected components / impact:** Kafka, engine admin API/metrics, deployment runbooks, admin frontend.
- **Suggested fix:** authenticated aggregate status backed by broker/admin clients or metrics; keep detailed inspection/replay in scripts initially.
- **Required tests / dependencies:** Authorization, bounded response, unavailable broker, high cardinality, no payload/secret exposure. B017/B030 first.

### B035 — Audit API is fixed-size and weak for investigations

- **Area / status:** Audit UX / OPEN.
- **Current behavior:** only the newest 100 tenant records are returned; no cursor, actor/action/resource/outcome/time filtering, and mutation audit metadata is generally empty.
- **Expected behavior / root cause:** tenant-isolated, paginated, filterable immutable audit records with meaningful metadata.
- **Severity / risk:** **MEDIUM** operational/compliance gap.
- **Affected components / impact:** Registry store/API, admin frontend, incident review.
- **Suggested fix:** cursor pagination and bounded filters; populate non-secret before/after/reason metadata for security-sensitive mutations.
- **Required tests / dependencies:** Tenant isolation, compound filters, pagination stability, secret redaction.

### B036 — Graceful shutdown does not wait for every background worker or WebSocket

- **Area / status:** Shutdown correctness / OPEN.
- **Current behavior:** engine waits for selected consumers but not relay/reconciler/detector; gateway stops HTTP and signals the command subscriber but does not wait for both Redis subscribers or explicitly drain hijacked WebSockets.
- **Expected behavior / root cause:** stop intake, cancel, flush/commit, wait with bounded deadlines, close sessions, then close dependencies.
- **Severity / risk:** **MEDIUM**. Deployments can interrupt publication/delivery and produce avoidable recovery churn.
- **Affected components / impact:** Engine/gateway lifecycle, Kafka/Redis/PostgreSQL, devices/dashboard.
- **Suggested fix:** a worker group with `Wait`, explicit dashboard/device session close, and ordered dependency shutdown.
- **Required tests / dependencies:** Pending telemetry/outbox/command, connected sockets, deadline exceeded, restart replay.

### B037 — Retired boot metadata grows without retention

- **Area / status:** Redis memory / OPEN.
- **Current behavior:** each old boot ID remains in a per-device retired set indefinitely.
- **Expected behavior / root cause:** replay protection needs a documented bounded retention horizon or compact epoch policy.
- **Severity / risk:** **LOW/MEDIUM** for long-lived frequently rebooting fleets.
- **Affected components / impact:** Redis projection memory and disaster-recovery semantics.
- **Suggested fix:** retain a configurable bounded number/age of retired boots without allowing delayed accepted boots to regress state.
- **Required tests / dependencies:** Many boots, delayed retired event within/outside retention, memory bound documentation.

### B038 — Expired connection ownership leaves stale per-gateway membership

- **Area / status:** Redis lease hygiene / OPEN.
- **Current behavior:** graceful release removes gateway-set membership, but expiry cleanup cannot reliably remove it after the ownership hash has expired.
- **Expected behavior / root cause:** secondary indexes must be cleaned or derived from authoritative leases.
- **Severity / risk:** **LOW** today because delivery checks the fenced owner, but stale indexes grow and mislead diagnostics.
- **Affected components / impact:** Redis ownership store and gateway operations.
- **Suggested fix:** encode gateway ID in expiry members or eliminate/rebuild the secondary set; add periodic bounded cleanup.
- **Required tests / dependencies:** Abrupt gateway death, TTL expiry, cleanup, reconnect fencing.

### B039 — Command reconciliation uses unbounded transactional result sets

- **Area / status:** Database scalability / OPEN.
- **Current behavior:** due delivered commands and expired tasks can be selected/updated in large global transactions.
- **Expected behavior / root cause:** workers should claim bounded rows with `SKIP LOCKED`, commit quickly, and support multiple instances.
- **Severity / risk:** **MEDIUM**. A backlog can hold locks, spike latency, and delay unrelated tenant work.
- **Affected components / impact:** PostgreSQL orchestration repository, reconciler, APIs.
- **Suggested fix:** bounded claim loops and indexes on due-time/status; emit lifecycle records per claimed batch.
- **Required tests / dependencies:** Large backlog, concurrent reconcilers, lock duration, fairness. Pair with B018.

### B040 — Telemetry history read API is absent

- **Area / status:** Product API / OPTIONAL FEATURE GAP.
- **Current behavior:** telemetry is archived but not exposed through a tenant-scoped, bounded history endpoint.
- **Expected behavior / root cause:** only needed when the product requires playback, charts, or incident inspection.
- **Severity / risk:** **OPTIONAL**, not a correctness blocker.
- **Affected components / impact:** PostgreSQL, future frontend history views.
- **Suggested fix:** add cursor/time-window/device-scoped queries with strict maximum range and point count; do not expose unrestricted history.
- **Required tests / dependencies:** Tenant isolation, time bounds, pagination/downsampling. B003/B023/B032 first.

### B041 — Fleet/spatial/traffic aggregate APIs are absent

- **Area / status:** Product API / OPTIONAL FEATURE GAP.
- **Current behavior:** point lookup/nearby/routing exist, but no viewport-bounded spatial listing, fleet summary, or traffic overlay read model exists.
- **Expected behavior / root cause:** add only for concrete map/operations screens; avoid unbounded global endpoints.
- **Severity / risk:** **OPTIONAL**.
- **Affected components / impact:** Mobility module, frontend map/overview.
- **Suggested fix:** bounded tenant-aware viewport/zoom aggregates and coarse traffic geometry, with caching and response caps.
- **Required tests / dependencies:** Bounds/zoom/limit, tenant scope, antimeridian, load. B020/B026/B028 first.

### B042 — Candidate preview and rejection diagnostics are absent

- **Area / status:** Product/operations API / OPTIONAL FEATURE GAP.
- **Current behavior:** assignment returns a task/result but not a structured explanation of considered candidates and rejection reasons.
- **Expected behavior / root cause:** useful for operator confidence and debugging, but not required for command correctness.
- **Severity / risk:** **OPTIONAL**.
- **Affected components / impact:** Orchestration service, task composer/detail UI.
- **Suggested fix:** expose bounded, permission-checked diagnostics with normalized reason codes and no cross-tenant data.
- **Required tests / dependencies:** Reason accuracy, caps/redaction. B014/B015 first.

### B043 — Browser task/command lifecycle streaming is absent

- **Area / status:** Product API / OPTIONAL FEATURE GAP.
- **Current behavior:** Kafka lifecycle topics exist, but browser clients poll REST and only telemetry has a dashboard WebSocket projection.
- **Expected behavior / root cause:** optional push projection for responsive task/command UIs.
- **Severity / risk:** **OPTIONAL**.
- **Affected components / impact:** Outbox/Kafka, gateway/engine, frontend orchestration pages.
- **Suggested fix:** after B017/B018, project tenant-filtered lifecycle events through SSE or an authenticated multiplexed WebSocket with replay cursor.
- **Required tests / dependencies:** Tenant filtering, reconnect/replay, duplicate event IDs, backpressure.

### B044 — Persisted route history

- **Area / status:** Routing product scope / NOT NEEDED NOW.
- **Current behavior:** route calculation is an ephemeral bounded query; task/command payloads persist the actionable plan where needed.
- **Expected behavior / rationale:** no demonstrated backend correctness or current frontend requirement needs a separate route-history store.
- **Severity / risk:** **NOT NEEDED**; adding it now creates retention, privacy, and migration complexity.
- **Affected components / impact:** None until a product requirement exists.
- **Suggested fix / tests / dependencies:** Document the decision; revisit only for explicit replay, compliance, or analytics requirements.

### B045 — Public raw Kafka or generic DLQ mutation API

- **Area / status:** Operations surface / NOT NEEDED NOW.
- **Current behavior:** broker state is inspected with deployment tooling rather than a general product endpoint.
- **Expected behavior / rationale:** raw payload browsing/replay should not be exposed to normal frontend roles. A narrow aggregate status and audited replay workflow are enough.
- **Severity / risk:** **NOT NEEDED** and security-sensitive.
- **Affected components / impact:** Kafka/DLQ and platform administration.
- **Suggested fix / tests / dependencies:** Implement B034's bounded summaries and script/admin-only replay; do not build a generic Kafka console into Polaris.

## Test and evidence gaps

The existing suite covers core envelope validation, partition batching/commit behavior, Redis idempotency, registry transitions, command lifecycle basics, routing algorithms, spatial indexes, module contracts, architecture boundaries, and the B001-B011 stabilization evidence. It does **not** currently prove:

- every remaining fleet path above its 50/100 candidate or page cap (the B009 connectivity sweep is covered);
- outbox permanent-failure visibility and replay;
- Redis projection reconstruction from PostgreSQL;
- H3 browser-safe serialization;
- private-tenant traffic overlays;
- full lifecycle audit/outbox completeness;
- bounded graceful shutdown of every background loop.

`go test ./...` passing is therefore a useful regression baseline, not proof that these production behaviors are correct.

## Approved implementation progress

**B001 through B011 are closed.** Each item has a dedicated report under `docs/backend/issues/`, focused regression coverage, a passing full dependency-backed Go suite, and Compose configuration validation. Runtime verification additionally covered healthy PostgreSQL, Redis, Redpanda, Gateway and Engine containers, application probes, Redis subscriber interruption/recovery, and graceful consumer shutdown. The next queued issue is B012; it was intentionally not started in this phase.
