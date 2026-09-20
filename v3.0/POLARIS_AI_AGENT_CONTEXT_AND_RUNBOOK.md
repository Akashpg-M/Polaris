# Polaris v3 — AI Agent Context and From-Scratch Runbook

**Current implementation boundary:** Phase 0 through Phase 4.2 plus backend remediation B001–B023.  
**Use this document as the primary repository handoff.** It describes the active system, its invariants, public contracts, operational topology, and how to run it. It is intentionally specific enough for an AI agent to reason about changes without first reading the entire codebase.

> Historical note: `TECHNICAL_REPORT.md` predates the repair and implementation phases and describes failures that have since been addressed. Do not treat it as a description of current runtime behavior. `BACKEND_FEATURE_AND_LOGIC_CONTEXT.md` is the deeper backend companion to this document.

## 1. What Polaris is

Polaris is a multi-tenant control plane for connected devices. It accepts authenticated device telemetry, maintains a current digital twin, archives telemetry, lets operators register and manage devices, and turns durable task intent into ordered device commands. Its first domain module is Mobility: it adds spatial discovery, traffic-aware road routing, and NAVIGATE/RELOCATE planning for compatible road vehicles.

The system is deliberately split between durable authority and fast derived state:

| Concern | Authoritative store | Derived or transient layer |
|---|---|---|
| Telemetry transport/order | Kafka-compatible Redpanda | consumer state |
| Telemetry archive, registry, tasks, commands, audit, outbox | PostgreSQL/PostGIS | API response models |
| Latest accepted device state and freshness | Redis atomic state machine | Engine spatial/Mobility indexes |
| Live socket ownership | Redis leased/fenced record | Gateway process memory |
| Road topology | immutable Mobility graph per Engine process | 3-D KD-tree node index |
| Traffic costs | immutable routing snapshot | map-matched traffic observations |

The delivery model is **at-least-once with idempotent consumers**. Polaris does not claim exactly-once processing. Kafka/Redis/PostgreSQL failures can cause replay; stable identities, unique constraints, boot/sequence comparisons, and guarded transitions make replay safe.

## 2. Runtime architecture

```text
Devices / simulator                                      Operators / browser
        |                                                           |
        | WebSocket: binary Protobuf telemetry                      | HTTPS + WebSocket
        v                                                           v
  Gateway :6080 ---------------------------------------> Frontend/Nginx :5173
  - authenticates credentials/tickets                            - same-origin reverse proxy
  - validates and envelopes telemetry                            - tenant-scoped dashboard
  - owns fenced device sockets
        | key = tenant_id:device_id
        v
 Redpanda / Kafka: telemetry.ingress (3 partitions)
       |                     |                         |
       |                     |                         +--> traffic consumer --> immutable cost snapshots
       |                     +--> archive consumer --> PostgreSQL/PostGIS telemetry_history
       v
 engine consumer --> Redis Lua latest-twin transition --> spatial fanout/Mobility --> Engine REST :6081
                       |                  |
                       |                  +--> Redis Pub/Sub spatial:updates --> Gateway dashboard sockets
                       +--> connectivity index

PostgreSQL transaction: registry/task/command mutation + audit row + outbox row
                                                           |
                                                           v
                                            embedded outbox relay --> Kafka lifecycle/command topics
                                                           |
                                                           v
                                  command dispatcher --> fenced Redis Gateway notification --> device socket
                                                           |
                                               ACK / RESULT frames return through Gateway
                                                           |
                                                           v
                                      PostgreSQL command/task reconciliation, retry and expiry
```

There are two Go services:

| Service | Active responsibilities |
|---|---|
| `backend/cmd/gateway` | Device and dashboard WebSockets, device authentication, telemetry validation/envelope publishing, connection leases/fencing, command delivery to a live device, Redis-backed dashboard broadcast. |
| `backend/cmd/engine` | Kafka consumers, Redis latest-state projection, PostgreSQL archival, registry/twin/task/command REST APIs, outbox relay, reconciliation, connectivity detection, spatial compatibility state, and optional Mobility module. |

The Compose infrastructure is Redpanda, Redis 7, PostgreSQL 16 with PostGIS, a migration job, a Kafka topic-init job, Gateway, Engine, and the Nginx-served React frontend.

## 3. Repository map

| Path | Meaning |
|---|---|
| `backend/cmd/gateway` | Gateway process entrypoint. |
| `backend/cmd/engine` | Engine process entrypoint and production dependency wiring. |
| `backend/internal/core` | Domain models and contracts: auth, registry, tasks, commands, telemetry envelope, extension contracts. |
| `backend/internal/application` | Application workflows: stream processing, orchestration, dispatch, outbox, reconciliation, twins, spatial compatibility engine. |
| `backend/internal/adapter/handler` | Gin HTTP/WebSocket handlers, RBAC middleware, pagination and idempotency handling. |
| `backend/internal/adapter/repository` | PostgreSQL, Redis, Kafka adapters. |
| `backend/internal/modules/mobility` | Optional Mobility module: spatial index, routing, traffic, matching and planning. |
| `backend/api/proto/v1/spatial.proto` | Device-owned binary telemetry frame contract. |
| `backend/deployments` | Docker Compose, SQL schema, lifecycle/verification PowerShell scripts. |
| `frontend/src` | React/TypeScript operator console. |
| `chennai_map` and `backend/data/chennai-metro.osm.pbf` | Road-graph input/data for Mobility. |
| `docs/backend` and `docs/frontend` | Design evidence, remediation records, frontend contracts, and verification reports. |

## 4. Identity, tenancy and authorization

### 4.1 Tenant model

Every durable business entity belongs to a tenant. The main hierarchy is:

```text
Tenant -> Project -> Device -> Credentials / Capabilities / Twin state
                         -> Tasks -> Exclusive assignment -> Commands -> Attempts
```

Registry, task, command, twin, audit, and query operations are tenant-scoped. A request cannot use a payload field to change its authoritative tenant. Platform administrators select their working tenant through `X-Tenant-ID`; tenant-scoped operator keys derive scope from the key itself.

### 4.2 Operator keys and roles

Operator API keys are hashed in PostgreSQL. The one development platform-admin token is injected as `DEV_PLATFORM_ADMIN_TOKEN` on startup, bootstrapped as a hashed key, and must never be committed or exposed in UI source.

The API middleware resolves the key, tenant status, role, and permissions before a protected endpoint runs. Important permission classes are read, registry mutation, orchestration mutation, audit access, and administrative retry. Browser role selection is presentation context only; backend authorization is authoritative.

### 4.3 Device credentials and tickets

Device secrets are cryptographically generated, returned only when issued or rotated, and stored only as hashes plus a non-secret prefix. A device must be registered, active, and have an active credential before it can connect.

Browser simulators can obtain a short-lived one-use connection ticket from an authorized operator. Both direct credentials and tickets are revalidated against tenant/device/credential lifecycle during an active session, so revocation, suspension, or decommissioning affects the next frame rather than only the next connection.

### 4.4 Anti-spoofing rule

The device frame carries tenant/device fields for interoperability, but those fields are redundant. Gateway authentication supplies the authoritative tenant/device identity. It rejects a mismatch and builds the Kafka envelope using only the authenticated principal identity.

## 5. Telemetry contract and ingestion path

### 5.1 Device frame

Devices send the `SpatialObject` Protobuf message from `backend/api/proto/v1/spatial.proto` over `/ws/telemetry`. It contains spatial/operational information such as device identity, tenant identity, node type, latitude, longitude, velocity, heading, battery, timestamp, boot/session identity, and sequence. The binary frame is device-owned; the device does not set platform ingestion metadata.

### 5.2 Canonical platform envelope

Gateway wraps a valid frame in a versioned canonical telemetry event. The active logical fields are:

`event_id`, `event_type`, `schema_version`, `tenant_id`, `device_id`, `device_boot_id`, `sequence_number`, `boot_started_at`, `observed_at`, `ingested_at`, `correlation_id`, `causation_id`, `producer`, `traceparent`, and `payload`.

Kafka partition key is exactly:

```text
tenant_id + ":" + device_id
```

This preserves raw order for one device even when it crosses H3 cells. H3 is deliberately downstream-only for spatial partitioning, aggregation, routing, congestion, and handover logic.

### 5.3 Gateway validation

Before publication, Gateway verifies maximum frame size and validates supported schema, authenticated tenant/device identity consistency, boot ID, non-negative sequence, latitude/longitude range, battery, velocity, device type, and observation timestamp. Invalid events are rejected before Kafka.

The Gateway also handles versioned JSON control messages in the same bidirectional connection:

- device `COMMAND_ACK` means the command was received/accepted;
- device `COMMAND_RESULT` means execution completed/failed;
- server commands are versioned JSON, while telemetry remains binary Protobuf.

## 6. Kafka, replay and failure semantics

Topics are created with three partitions by Compose:

| Topic | Purpose |
|---|---|
| `telemetry.ingress` | Canonical telemetry envelope. |
| `telemetry.dead-letter.v1` | Permanent/retry-exhausted telemetry failures. |
| `device.lifecycle.v1` | Registry and credential lifecycle events. |
| `device.connectivity.v1` | ONLINE/STALE/OFFLINE events. |
| `task.lifecycle.v1` | Durable task state changes. |
| `device.command.v1` | Durable, ordered device commands. |
| `device.command.ack.v1` / `device.command.result.v1` | ACK and completion observations. |
| `device.command.dead-letter.v1` | Poison command event diagnostics. |

Principal groups are `polaris_engine_group`, `polaris_archive_group`, `polaris_traffic_group`, and `polaris-command-dispatcher`.

Consumers fetch without automatic commit. For each Kafka partition, they process offsets in order, flush at a bounded record count or time interval, and commit only the highest contiguous successfully processed offset. A later offset is never committed past a failed earlier offset. Graceful shutdown flushes and commits pending successful work.

Failure classification:

- **Transient:** PostgreSQL/Redis unavailability, network timeout, broker commit failure. Retry the failed offset; do not DLQ or skip it.
- **Permanent:** malformed/corrupt envelope, unsupported schema, invalid identity/coordinates, irrecoverable payload. Publish the original event and failure metadata to the proper DLQ first, then commit past it only after DLQ success.

Consequences intentionally accepted by the design:

```text
Redis/PostgreSQL succeeds -> Kafka offset commit fails -> replay occurs -> idempotent processing classifies it safely
```

## 7. Latest state, archive, twin and connectivity

### 7.1 Redis state machine

The latest twin key is `polaris:twin:{tenant_id}:{device_id}`. A Redis Lua transition atomically compares boot and sequence metadata, stores newer reported state/components, updates `last_seen_at`, updates the connectivity index, publishes the normalized dashboard event, and returns a classification:

`ACCEPTED`, `DUPLICATE`, `OUT_OF_ORDER`, `NEW_BOOT`, `RETIRED_BOOT`, or `BOOT_CONFLICT`.

Same boot rule: higher sequence applies; equal is duplicate; lower is out of order. A valid newer boot retires the previous boot; delayed events from retired boots cannot reclaim state.

Redis is updated before volatile in-memory spatial state. Therefore replay after a crash can rebuild volatile state from an idempotent Redis projection rather than regress it.

### 7.2 PostgreSQL archive

`telemetry_history` is the durable PostGIS archive. It includes platform identity/timing fields and enforces both `UNIQUE(event_id)` and `UNIQUE(tenant_id, device_id, device_boot_id, sequence_number)`. Inserts use `ON CONFLICT DO NOTHING`; archive replay is a successful terminal result, not a database error.

Spatial history has indexes for device/time, rebuild scans, predictive queries, and PostGIS geometry.

### 7.3 Digital twins

A twin combines durable registry metadata and configured capabilities from PostgreSQL with current reported state and freshness from Redis. It distinguishes:

- `NEVER_CONNECTED` — registered but no accepted telemetry;
- `ONLINE` — last seen within the live threshold;
- `STALE` — missed live threshold but before offline threshold;
- `OFFLINE` — exceeds offline threshold.

Connectivity scanning uses a Redis time-ordered last-seen index, not a full key scan. Redis twin pages are bulk-hydrated to avoid device-by-device N+1 reads. Collection responses use validated bounded limits and signed opaque cursors.

## 8. Registry, audit and transactional outbox

Durable entities include tenants, projects, device types, devices, capabilities, device-capability assignments, device credentials, operator keys, connection tickets, audit events, idempotency records, outbox events, tasks, assignments, command sequences, commands, and command attempts.

Security-sensitive and externally meaningful changes perform one database transaction containing:

1. the business mutation;
2. an audit record with actor, action, resource, request ID, outcome and metadata;
3. an outbox record with stable event identity and serialized payload.

The embedded outbox relay later publishes outbox records to Kafka. It uses retry/backoff and preserves event identity. Failed outbox records are observable through the protected outbox status endpoint; privileged users can request a safe audited retry. Engine readiness fails when the relay is stopped or terminal outbox failures exist.

Mutation endpoints support idempotency records for safe HTTP retries where applicable. Request IDs are preserved from `X-Request-ID` or generated and returned in the standard response envelope.

## 9. Tasks, assignment and commands

### 9.1 Task intent

A task represents desired work, not a socket message. It includes tenant/project scope, task type, priority, requirements, target, planning mode, timestamps and expiry. Examples map to capabilities such as `navigate`, `receive_relocation_command`, `capture_image`, `run_model`, and `thermal_scan`.

Task states cover pending/assigned/terminal outcomes. Pending tasks receive durable next-evaluation timing and bounded backoff so a repeatedly unschedulable task cannot starve later work.

### 9.2 Eligibility and deterministic selection

The candidate path filters/rechecks tenant, project, lifecycle, active capability configuration, assignment availability, connectivity, device type, battery/distance requirements, and any module-specific criteria. Mobility can propose candidates ranked by spatial/route logic, but the core revalidates authoritative eligibility before committing.

Tie-breaking is deterministic: domain score/distance, battery, then stable device ID. Candidate repositories are page-walked rather than cut off at a fixed first page, avoiding false no-match results.

### 9.3 Exclusive assignment and immutable command

PostgreSQL is the final arbiter. A partial unique index permits at most one active assignment for `(tenant_id, device_id)`. In the same transaction Polaris creates the assignment, increments the per-device sequence, persists the immutable command, writes audit/outbox rows, and exposes the resulting command identity.

Commands are ordered by tenant/device sequence and published to `device.command.v1` using the same `tenant_id:device_id` key. Delivery retry retains the same command ID, sequence and immutable payload. A device/simulator must deduplicate completed command IDs so replayed ACK/result activity does not repeat physical work.

### 9.4 Planning modes

- `DEVICE_LOCAL`: generic planner can send high-level execution intent, such as a destination.
- `POLARIS_REQUIRED`: compatible module planner is mandatory. If absent, return `PLANNER_UNAVAILABLE`; never silently fall back.

For Mobility routing, an immutable route plan captures schema, road graph version, traffic snapshot version, origin/destination, waypoints, distance, duration, validity and generation time. Delivery retry never recalculates an existing route. A task retry can deliberately create a new plan.

### 9.5 Delivery, fencing, ACK/result and reconciliation

Redis holds only ephemeral live connection ownership: Gateway ID, lease, and monotonically increasing fencing epoch. PostgreSQL plus Kafka remain durable sources. The command dispatcher uses the lease to publish a transient notification to the owning Gateway. Gateway verifies ownership/fencing around delivery and writes the command to that socket.

If a pub/sub notification is lost or the device is offline, durable reconciliation discovers the pending command and re-notifies when possible. The reconciler handles ACK timeouts, max-attempt failure, expiration, assignment release, and retry. It writes state, audit, and outbox transitions transactionally. Commands already delivered cannot be falsely cancelled as if device execution stopped.

## 10. Capability modules and Mobility

The core has explicit extension contracts. A module has lifecycle (`Start`, `Ready`, `Close`), may provide candidates, and may provide a task planner. Modules do not directly bypass core authorization, PostgreSQL assignment, outbox, command sequencing, or Gateway delivery. There is no runtime Go-plugin loader or hidden registration.

Mobility is enabled by default but can be disabled with `POLARIS_MODULE_MOBILITY_ENABLED=false`. Core telemetry, twins, generic tasks/commands, image capture and compute work continue without it.

### 10.1 Spatial state

Mobility projects accepted observations into tenant-separated H3 regional shards and an exact packed STR R-tree. H3 identifiers cross JSON as strings, not JavaScript-unsafe integers. A Haversine post-filter guarantees correct radial results.

Index movement occurs on a configured distance threshold, H3 transition, or maximum age; reported state can update more frequently. Suspended, decommissioned, inactive-tenant, stale, and offline devices are evicted. Engine restart rebuilds from Redis components and revalidates registry lifecycle in PostgreSQL.

### 10.2 Routing

Road topology is loaded from the bundled Chennai OSM PBF and stays immutable for an Engine lifetime. A 3-D KD-tree snaps coordinates to road nodes. A* produces routes; Dijkstra is retained as a correctness oracle/test comparison. One request reads one immutable routing-cost snapshot identified by graph version and traffic snapshot version.

Routing is bounded by worker count, queue capacity, per-tenant concurrent-route limit, timeout and max expansion settings. It returns explicit `ROUTING_BUSY`, `ROUTING_TIMEOUT`, `ROUTING_UNAVAILABLE`, `NO_ROUTE`, or unsupported-profile errors rather than blocking indefinitely.

Current road routing is implemented for `ROAD_VEHICLE`. Drones and ground robots may participate in spatial discovery but do not receive global road routes. Low-level steering, collision avoidance, motor control and flight control are device responsibilities, not Polaris responsibilities.

### 10.3 Traffic

Authenticated road telemetry is map-matched, smoothed with an EWMA-style observation model and transformed into a shared/trusted traffic overlay. The overlay is refreshed as an immutable cost slice; topology is not copied on refresh. It is intentionally not tenant-private.

## 11. HTTP and WebSocket interface

All control APIs are under `/api/v1`. Except health/readiness and Gateway connection metrics, they require a bearer operator key. Successful responses use a stable data envelope; failures use a stable error envelope. Collections use `items`, `next_cursor`, and `has_more`, with cursor signatures binding resource and tenant/scope.

| Area | Active endpoints |
|---|---|
| Probes | Gateway/Engine `GET /healthz`, `GET /readyz` |
| WebSockets | Gateway `GET /ws/telemetry`, `GET /ws/dashboard` |
| Identity | `GET /me`; operator-key issue/list/revoke/rotate |
| Registry | tenants, projects and devices: create/read/list/update; device activate/suspend/decommission |
| Device configuration | capability catalog; device capability PUT/DELETE; credential issue/list/revoke/rotate |
| Tickets/twins | connection ticket, dashboard ticket, one twin, twin list, audit list |
| Operations | task create/list/read/cancel/retry; command list/read/cancel/retry |
| Admin recovery | Redis projection rebuild; outbox status and failed-event retry |
| Spatial/routing | compatibility node match, nearby devices, `POST /routes`, legacy `GET /routes/calculate`, predicted zones |
| Metrics | Gateway connections/orchestration and authenticated Engine orchestration metrics |

Frontend Nginx proxies browser routes instead of embedding direct localhost service URLs:

- `/api/engine/*` -> Engine;
- `/api/gateway/*` -> Gateway;
- `/ws/*` -> Gateway WebSockets.

## 12. Frontend

The frontend is a React 19, TypeScript, Vite and Nginx operator console. It is tenant-scoped and uses authenticated API calls plus a dashboard WebSocket ticket.

Implemented surfaces include fleet/twin inventory and detail, projects, registry administration, capabilities, credentials, tasks, commands, command route inspection, Mobility nearby search and route explorer, health/observability/audit/failure views, developer architecture/trace/simulator views, and Leaflet map visualizations. It uses REST polling for task/command lifecycle because the dashboard socket carries telemetry updates, not a durable orchestration event stream.

The backend remains authoritative: client-side role UI is not security; no frontend state is a source of truth for device lifecycle, task status, or command completion.

## 13. Health, readiness, observability and shutdown

`/healthz` is liveness. `/readyz` is responsibility readiness.

- Gateway readiness checks Kafka publishing, Redis, registry PostgreSQL, dashboard Redis subscriber, and command subscriber.
- Engine readiness checks state consumer/Kafka/Redis, archive consumer/PostgreSQL, registry DB, outbox relay status/terminal failure count, and enabled module readiness.
- Engine readiness reports Mobility routing/spatial status plus graph/snapshot/queue details and DB/goroutine diagnostics.

Engine graceful shutdown cancels workers, flushes pending telemetry batches, waits for consumer/routing shutdown and closes clients in a deadline. Gateway stops subscribers, shuts down HTTP and tears down sockets. Redis Pub/Sub is an accelerator only and never the durable source for commands or lifecycle events.

Observability is currently diagnostic rather than a full telemetry platform: readiness data, container logs, lightweight connection/orchestration/routing counters, and test evidence exist. Prometheus, trace export, alerting and backup automation are not implemented.

## 14. Supported deployment and security posture

The supported reproducible environment is one Docker Desktop/Compose host. Containers run non-root where applicable, use health-gated dependencies, persistent named volumes, JSON log rotation and an isolated bridge network. Only frontend port `5173` is public by default; Gateway, Engine and infrastructure diagnostics bind to loopback.

The deployment `.env` is generated by `start.ps1` under `backend/deployments/.env` with random PostgreSQL password, platform-admin token and cursor-signing secret. It is ignored by Git. Do not copy it into source control, tickets, agent prompts or screenshots.

For an internet-facing deployment, put TLS and an authenticated ingress in front of the frontend/Gateway, restrict CORS and WebSocket origins, manage secrets outside Compose `.env`, define backups/retention, and size Engine memory for the selected road graph. The current CORS/WebSocket settings are development-friendly and too permissive for direct public exposure.

## 15. Explicit non-goals and important limits

Do not describe the current project as providing:

- exactly-once delivery;
- Kubernetes/multi-host/multi-region failover or distributed H3 ownership;
- hot road-graph replacement;
- road routing for drones or ground robots;
- physical autonomy/control, collision avoidance, steering or flight attitude;
- an active autonomous rebalancer or ML demand prediction;
- tenant-private traffic overlays;
- dashboard event replay/history through Redis Pub/Sub;
- external SSO/identity provider, full tracing/alerting, TLS termination or backup automation.

The repository contains compatibility/research scaffolding, such as legacy route/match/zone behavior and old simulation concepts. Do not wire them into a production path without explicitly replacing the current authority model. The active production ingress is the authenticated canonical Kafka publisher; the active Mobility authority is the explicit module.

## 16. Verified implementation evidence

The Docker verification completed on 2026-09-13 and passed:

- backend tests including live PostgreSQL/Redis integrations and `go vet`;
- frontend production build inside Docker;
- complete simulator -> Gateway -> Kafka -> Engine -> Redis -> PostgreSQL -> dashboard smoke flow;
- Phase 1 replay/DLQ/manual-commit reliability proof;
- Phase 2 identity, credential, tenant-isolation, audit/outbox and twin proof;
- Phase 3 durable command, fencing, restart, broker outage/recovery and RBAC proof;
- Phase 4 Mobility, rebuild, disablement and bounded routing-overload proof;
- full default soak: 1,000 device connections, 8,500 telemetry frames, 120 commands delivered and physically executed, zero duplicate physical executions, zero server/transport/unexpected errors, and zero pending/failed outbox rows after drain.

See `docs/backend/final_docker_verification_2026-09-13.md` and the JSON/JSONL evidence files in the repository root. This establishes invariants on the tested development machine; it is not a general production throughput SLA.

## 17. From-scratch runbook (recommended: Docker Compose)

### 17.1 Prerequisites

Use Windows PowerShell from the repository root. Install and start Docker Desktop with Linux containers and Compose v2. Allocate enough Docker memory for Redpanda, PostgreSQL and the Chennai routing graph; 4 GiB is a practical minimum for the verified development configuration, with more headroom preferred.

Verify prerequisites:

```powershell
docker version
docker compose version
```

No manually installed Go, Node, PostgreSQL, Redis or Kafka is required for the Docker-first flow. The first image build needs network access to pull images and install frontend dependencies.

### 17.2 First clean start

From `C:\Users\akash\PROJECTS\Polaris\v3.0`:

```powershell
.\backend\deployments\start.ps1
```

What it does:

1. creates `backend/deployments/.env` from `.env.example` if absent;
2. generates secure local PostgreSQL, platform-admin and cursor-signing secrets;
3. validates resolved Compose configuration;
4. builds Gateway, Engine and Frontend images;
5. starts Redpanda, Redis and Postgres;
6. waits for migration and Kafka-topic initialization jobs;
7. waits for Gateway, Engine and Frontend readiness checks.

Open `http://localhost:5173` after it prints success. Direct diagnostics are normally:

```text
Gateway:    http://127.0.0.1:6080/readyz
Engine:     http://127.0.0.1:6081/readyz
PostgreSQL: 127.0.0.1:5432
Redis:      127.0.0.1:6379
Kafka:      127.0.0.1:9092
```

The UI needs an operator key and tenant context. Read the generated local token only from `backend/deployments/.env`; do not share it. A new database contains no tenant fleet. Run the smoke test below to create and validate a demo flow.

### 17.3 Validate the complete flow

```powershell
.\backend\deployments\smoke-test.ps1
```

This is the fastest reproducible functional proof. It brings up the stack, authenticates a simulator, sends a Protobuf telemetry frame, waits for Kafka/Engine/Redis/dashboard propagation, confirms the engine match result and verifies the PostgreSQL archive row.

Check the operating stack:

```powershell
.\backend\deployments\status.ps1
.\backend\deployments\logs.ps1 -Service engine -Tail 200
.\backend\deployments\logs.ps1 -Service gateway -Follow
```

### 17.4 Stop, retain, or reset data

Normal stop keeps PostgreSQL, Redis and Redpanda volumes:

```powershell
.\backend\deployments\stop.ps1
```

Start again without rebuilding:

```powershell
.\backend\deployments\start.ps1 -NoBuild
```

To intentionally erase all local runtime data, volumes and the test database:

```powershell
.\backend\deployments\stop.ps1 -RemoveVolumes
```

This is destructive. The next `start.ps1` initializes a fresh stack. It does not delete the generated deployment `.env`; remove or rotate that file manually only if you deliberately need new local credentials.

### 17.5 Full verification commands

Run a deployment package check:

```powershell
.\backend\deployments\verify-deployment.ps1 -EndToEnd
```

Run focused phase proofs:

```powershell
.\backend\deployments\reliability-test.ps1
.\backend\deployments\phase2-identity-test.ps1
.\backend\deployments\phase3-command-test.ps1
.\backend\deployments\phase4-mobility-test.ps1
.\backend\deployments\phase4-mobility-rebuild-test.ps1
.\backend\deployments\phase4-module-isolation-test.ps1
.\backend\deployments\phase4-routing-overload-test.ps1
```

The full soak is intentionally heavier:

```powershell
.\backend\deployments\phase4-closure-soak.ps1 -Devices 1000 -DurationSeconds 45 -Tasks 120
```

## 18. Direct development workflow (optional)

Use Docker Compose for infrastructure even when running Go/React directly. The root `.env` is for direct-process local development; Compose uses `backend/deployments/.env` and container hostnames.

1. Start infrastructure/services through Compose as above.
2. Install Go 1.25+ and Node.js 22+ if not already installed.
3. Run backend quality checks:

```powershell
cd backend
go test ./...
go vet ./...
```

4. Run frontend locally in a second shell:

```powershell
cd frontend
npm ci
npm run dev
```

Vite proxies to Gateway `127.0.0.1:6080` and Engine `127.0.0.1:6081`. For direct Go process execution, configure `POSTGRES_URL`, `REDIS_URL`, `KAFKA_BROKER_URL`, ports, a valid `DEV_PLATFORM_ADMIN_TOKEN`, and a non-empty `PAGINATION_CURSOR_SECRET`; the root `.env` provides local defaults but should not be confused with the generated Compose secret file.

Direct execution commands are:

```powershell
cd backend
go run ./cmd/gateway
go run ./cmd/engine
```

Run them in separate shells after ensuring Docker ports are available; either stop the equivalent Compose service or select different local ports. Docker Compose remains the canonical end-to-end environment because it also configures initialization jobs, volumes, network names and readiness ordering.

## 19. Agent change rules

When changing Polaris, preserve these invariants:

1. Never trust telemetry payload tenant/device identity over authenticated connection identity.
2. Keep Kafka telemetry and command keying on `tenant_id:device_id`.
3. Keep H3 downstream-only; it must not become raw telemetry partition identity.
4. Never commit a Kafka offset across an unprocessed/failed earlier offset in the same partition.
5. Treat replay as normal. New consumers must be idempotent before being considered reliable.
6. Put security-sensitive/lifecycle mutations, audit rows and outbox intent in one PostgreSQL transaction.
7. PostgreSQL remains the authority for assignment, command order and durable lifecycle; Redis Pub/Sub is only acceleration.
8. A module may propose candidates/plans but must not bypass tenant checks, authoritative eligibility, exclusive assignment or command/outbox creation.
9. Keep API collections tenant-scoped, bounded and cursor-safe.
10. Keep direct diagnostics loopback-bound by default; never commit generated `.env` files or actual tokens.

For deeper component behavior, inspect `BACKEND_FEATURE_AND_LOGIC_CONTEXT.md`; for current deployment proof, inspect `docs/backend/final_docker_verification_2026-09-13.md`; for concrete request/response types, inspect `backend/api/proto/v1/spatial.proto`, handler request models, and `frontend/src/types`.
