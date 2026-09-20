# Polaris Frontend Phase 1 Contract Inventory

This inventory was derived from the active Gateway and Engine routes and repository behavior. It supersedes assumptions in the frontend phase brief wherever they differ.

## Transport and response conventions

### Phase 2 remediation contract update

Collection endpoints for devices, twins, projects, tasks, commands, credentials, operator keys, and audit events now return `{items,next_cursor,has_more}` inside the standard `data` envelope. Cursors are opaque, signed, resource-specific, and tenant-bound; invalid limits or cursors return stable 400 responses. The frontend API adapter unwraps `items` for existing screens.

Twin connectivity filtering is performed while walking stable registry pages, before the external page is formed. Each internal page is hydrated with one bounded capability query and one Redis pipeline rather than per-device dependency calls. Connectivity can change between requests, so membership is eventually consistent, but a cursor always resumes after the last registry identity examined.

Mobility `h3_cell` is an opaque hexadecimal JSON string throughout browser-facing contracts, never a JSON number. Administrative outbox visibility is available at `GET /api/engine/admin/outbox/status`; a single terminal row can be audited and retried with `POST /api/engine/admin/outbox/:outbox_id/retry` without exposing its payload.

- Container browser traffic is same-origin. Engine REST calls use `/api/engine/*`, Gateway REST calls use `/api/gateway/*`, and Gateway sockets use `/ws/*` through Nginx.
- Engine control APIs accept `Authorization: Bearer <operator-token>`.
- A platform administrator must also select a tenant using `X-Tenant-ID` (or the `tenant_id` query fallback). Tenant-scoped principals derive their tenant in the backend; sending the matching header is harmless, but the frontend must never use it to imply authorization.
- Success responses use `{ "data": <payload>, "request_id": "..." }`.
- Error responses use `{ "error": { "code": "...", "message": "..." }, "request_id": "..." }`.
- The backend preserves caller-provided `X-Request-ID`; otherwise it generates one.
- Supported create/secret mutations accept an optional `Idempotency-Key`. The key is scoped to the authenticated principal, tenant, and operation; an identical completed non-secret request replays its original response, payload reuse returns `IDEMPOTENCY_CONFLICT` (409), and replay of a one-time secret response returns `SECRET_ALREADY_ISSUED` (409) without revealing the secret again. The current covered operations are tenant, project, device, and task creation plus device credential and operator-key issuance/rotation.
- Common errors are `UNAUTHENTICATED` (401), `FORBIDDEN` (403), `TENANT_REQUIRED` or `INVALID_REQUEST` (400), `NOT_FOUND` (404), `CONFLICT` or `INVALID_LIFECYCLE_TRANSITION` (409), and `INTERNAL_ERROR` (500).
- Read access is available to `PLATFORM_ADMIN`, `TENANT_ADMIN`, `OPERATOR`, and `VIEWER`. The backend—not the frontend—is the security boundary.
- Administrative projection recovery is available at `POST /api/engine/admin/projections/redis/rebuild` for platform and tenant administrators. It accepts optional `tenant_id`, `device_id`, and `batch_size`; tenant administrators are always constrained to their authenticated tenant. This is an operator recovery action, not a normal frontend startup call.

## Phase 1 endpoints

| Method | Path | Authentication / role | Tenant scoping | Query / request | Response data | Pagination | Frontend use |
| --- | --- | --- | --- | --- | --- | --- | --- |
| GET | `/api/engine/me` | Bearer; every supported role | Authoritative tenant for tenant roles; optional separate selection for platform role | Optional `X-Tenant-ID` for platform selection | `principal_id`, `role`, `scope`, optional `tenant_id`, optional `selected_tenant_id`, `permissions[]` | None | Authoritative session bootstrap and permission gating |
| POST | `/api/engine/operator-keys` | Platform admin or tenant admin | Platform selects target tenant; tenant admin is fixed to its tenant | `name`, `role`, optional `tenant_id`, optional `expires_at` | `{api_key, secret}`; secret appears once | None | Controlled operator-key issuance |
| GET | `/api/engine/operator-keys` | Platform admin or tenant admin | Platform may filter `tenant_id`; tenant admin sees its tenant | Optional `tenant_id` | Safe key metadata only | Fixed maximum 100 | Credential administration |
| POST | `/api/engine/operator-keys/:api_key_id/rotate` | Authorized platform/tenant admin | Target key scope | None | Replacement `{api_key, secret}` | None | Atomic key rotation |
| POST | `/api/engine/operator-keys/:api_key_id/revoke` | Authorized platform/tenant admin | Target key scope | None | Revoked key ID/status | None | Key revocation |
| GET | `/api/engine/tenants/:tenant_id` | Bearer; any read role | Platform admin may read explicit tenant; other roles may read only their own | Path tenant ID | Tenant: `tenant_id`, `display_name`, `status`, `metadata`, `created_at`, `updated_at` | None | Validate access session; header tenant context |
| GET | `/api/engine/projects` | Bearer; any read role | Current tenant | None | Array of Project: `project_id`, `tenant_id`, `name`, optional `description`, `status`, `metadata`, timestamps | Fixed maximum 100; no cursor metadata | Project filter; Projects page |
| GET | `/api/engine/projects/:project_id` | Bearer; any read role | Current tenant and project ID | Path project ID | One Project | None | Project detail |
| GET | `/api/engine/devices` | Bearer; any read role | Current tenant | `limit` (1–100; invalid becomes 50), `cursor` (exclusive device ID), `project_id`, `device_type`, `lifecycle_status`, `capability` | Array of Device registry records | Forward cursor is inferred from last returned `device_id`; response has no next-cursor/total metadata | Registry-oriented fleet page and project device list |
| GET | `/api/engine/devices/:device_id` | Bearer; any read role | Current tenant and device ID | Path device ID | One Device registry record | None | Device metadata fallback/detail |
| GET | `/api/engine/devices/:device_id/capabilities` | Bearer; any read role | Current tenant and device ID | Path device ID | Array of assigned Capability: `capability_id`, `display_name`, optional `description`, `configuration`, `enabled` | None | Device capabilities |
| GET | `/api/engine/capabilities` | Bearer; any read role | Global catalog behind authenticated API | None | Array of capability catalog records | None | Labels and capability vocabulary |
| GET | `/api/engine/twins` | Bearer; any read role | Current tenant | Same registry filters as devices plus `connectivity_status` | Array of hydrated twins | Same forward device cursor is accepted but not returned; connectivity is filtered after bounded registry selection | Overview aggregation, Devices, Twins, initial map hydration |
| GET | `/api/engine/devices/:device_id/twin` | Bearer; any read role | Current tenant and device ID | Path device ID | DeviceTwin described below | None | Device detail tabs and map drawer hydration |
| POST | `/api/engine/dashboard-ticket` | Bearer; any read role | Current tenant | Empty JSON body accepted | `{ ticket, expires_in_seconds }` | None | Obtain single-use browser-safe WebSocket ticket |
| GET | `/api/gateway/metrics/connections` | No operator middleware on Gateway | Not tenant-scoped | None | `{ active_uplinks }` | None | Optional platform connection diagnostic; not a tenant fleet metric |
| GET | `/api/engine/healthz`, `/api/engine/readyz` | None | None | None | Process/dependency status | None | Not used as full observability; optional startup diagnostics |

## Device twin contract

`GET /devices/:device_id/twin` and each `/twins` element return:

```text
tenant_id, device_id
device: durable registry Device
capabilities: assigned Capability[]
reported_state: null or latest dashboard-shaped telemetry
components: map<string, ComponentEnvelope>
desired_state: currently null
connectivity: { status, last_seen_at }
```

Device fields are `tenant_id`, `device_id`, optional `project_id`, `device_type_id`, `display_name`, `lifecycle_status`, optional firmware/software/model versions, `metadata`, `registered_at`, `updated_at`, and optional `deactivated_at`.

Connectivity values are `NEVER_CONNECTED`, `ONLINE`, `STALE`, and `OFFLINE`. Registry lifecycle is independently `REGISTERED`, `ACTIVE`, `SUSPENDED`, or `DECOMMISSIONED`.

Known component envelopes contain `type`, `schema_version`, `observed_at`, `boot_id`, `sequence_number`, and an opaque `payload`. Current known keys are `spatial/v1` and `battery/v1`; unknown keys are valid future components.

Current reported telemetry contains `event_id`, `schema_version`, `id`, `device_id`, `tenant_id`, `device_boot_id`, `sequence_number`, `boot_started_at`, numeric `type` and `status`, `lat`, `lon`, `velocity_mps`, `heading_deg`, `energy_percent`, `observed_at`, `ingested_at`, and legacy `timestamp`.

## Dashboard WebSocket contract

| Field | Contract |
| --- | --- |
| Path | `/ws/dashboard?ticket=<single-use-ticket>` |
| Authentication | Ticket obtained from authenticated `POST /api/engine/dashboard-ticket` |
| Tenant | Bound into the ticket; Gateway forwards only matching `tenant_id` events |
| Direction | Server-to-browser telemetry stream; browser messages are not part of the product contract |
| Replay | None. Redis Pub/Sub is transient. API hydration is required before connect and after reconnect. |
| Heartbeat | No application heartbeat frame is defined |
| Message | JSON normalized reported telemetry with the fields listed above |
| Failure handling | Malformed messages must be ignored; obtain a new ticket for each reconnect because tickets are single-use |

## Device type values visible in registry

The seeded backend catalog uses `delivery_drone`, `ground_robot`, `connected_vehicle`, `fixed_iot_sensor`, `static_camera`, and `compute_node`. There is no read endpoint for the device-type catalog, so the frontend maintains presentation metadata for these known values and safely displays unknown future IDs.

## Permission model required by Phase 1

| Permission | Platform admin | Tenant admin | Operator | Viewer |
| --- | ---: | ---: | ---: | ---: |
| Read fleet/projects/twins | Yes | Yes | Yes | Yes |
| Manage registry | Yes | Yes | No | No |
| Create/cancel tasks | Yes | Yes | Yes | No |
| Administrative retry | Yes | Yes | No | No |
| Read audit | Yes | Yes | No | No |

Phase 1 is read-only. Permission utilities model future navigation, but no mutation controls are exposed.

## Confirmed contract discrepancies from the proposed plan

- `GET /api/engine/me` returns authoritative principal role, scope, tenant membership, optional platform tenant selection, and permissions. The controlled operator-key API supports issuance, metadata listing, rotation, and revocation.
- There is no tenant-list endpoint. Platform administrators must already know/select a tenant ID.
- Device and twin list responses do not return total counts, `next_cursor`, or `has_more`.
- `/twins` performs server-side hydration but applies connectivity filtering after selecting the bounded device page.
- There is no telemetry-history read endpoint despite durable telemetry storage.
- There is no fleet aggregate, global search, or project-count endpoint.
- Gateway `active_uplinks` is global to that Gateway process and cannot be labelled as tenant online-device count.

## Phase 2 task and command contracts

All Operations endpoints use the Phase 1 bearer and tenant rules and the standard `{data, request_id}` / `{error, request_id}` envelopes.

| Method | Path | Role | Request / filters | Response data | Semantics |
| --- | --- | --- | --- | --- | --- |
| POST | `/api/engine/tasks` | Platform admin, tenant admin, operator | `project_id?`, `task_type`, `priority?`, `requirements`, arbitrary valid JSON `target`, `expires_at?`; optional `X-Correlation-ID` and `Idempotency-Key` | `{task, command?, scheduling, timing?}` | Validates before persistence. After persistence, recoverable scheduling failures return the durable `PENDING` task with `scheduling:{status:"DEFERRED",reason}`; immediate success reports `ASSIGNED`. An idempotent retry identifies the same task. |
| GET | `/api/engine/tasks` | All read roles | `limit` 1–100, exclusive `cursor` task ID, `status`, `device_id` | `Task[]` ordered by task ID | No total, next cursor, task type, priority, project, or date filter. |
| GET | `/api/engine/tasks/:task_id` | All read roles | Path ID | `{task, commands}`; commands bounded to 100 | Tenant-scoped task and its current commands. |
| POST | `/api/engine/tasks/:task_id/cancel` | Platform admin, tenant admin, operator | No body required | `{task_id,status:"CANCELLED"}` | Legal only while task is pending/assigning/assigned and any command is still `PENDING`. It does not claim a delivered physical command stopped. |
| POST | `/api/engine/tasks/:task_id/retry` | Platform admin, tenant admin | `{ttl_seconds?}` | `{task,command?,timing?}` | Legal for `FAILED` or `EXPIRED`; clears assignment/execution state, extends expiry, makes a new assignment decision and may create a new command. |
| GET | `/api/engine/commands` | All read roles | `limit` 1–100, exclusive `cursor` command ID, `status`, `task_id`, `device_id` | `Command[]` ordered by command ID | No total, next cursor, type, project, or date filter. |
| GET | `/api/engine/commands/:command_id` | All read roles | Path ID | One `Command` | Includes aggregate attempts and ACK/result fields but no per-attempt records. |
| POST | `/api/engine/commands/:command_id/retry` | Platform admin, tenant admin | No body required | `{command_id,status:"PENDING"}` | Reuses immutable command ID, device sequence and payload. Supports `DELIVERED`, or administratively reactivates a `FAILED` command/assignment when conflict-free and unexpired. |
| POST | `/api/engine/commands/:command_id/cancel` | Platform admin, tenant admin, operator | No body required | `{command_id,status:"CANCELLED"}` | Delegates to conservative task cancellation and is therefore legal only before delivery. |
| GET | `/api/engine/metrics/orchestration` | All read roles | None | Process-local cumulative counters | Diagnostic, not durable history and not used as entity state. |

### Task document

A task contains `task_id`, `tenant_id`, optional `project_id`, `task_type`, `status`, `priority`, JSON `requirements`, JSON `target`, optional `assigned_device_id`, `correlation_id`, `created_by`, `version`, `created_at`, `updated_at`, optional `assigned_at`, `started_at`, `completed_at`, `failed_at`, `expires_at`, and optional `failure_reason`.

Task states are `PENDING`, `ASSIGNING`, `ASSIGNED`, `IN_PROGRESS`, `COMPLETED`, `FAILED`, `CANCELLED`, and `EXPIRED`. Priorities are `LOW`, `NORMAL`, `HIGH`, and `CRITICAL`.

Requirements support `required_capabilities`, `minimum_battery` (0–100), `allowed_device_types`, `max_distance_meters`, `project_id`, `planning_mode`, and arbitrary `custom_constraints`. Planning mode is valid only for `NAVIGATE` and `RELOCATE`: `DEVICE_LOCAL` sends high-level intent and `POLARIS_REQUIRED` requires a domain planner. The backend automatically adds mandatory capability rules: `NAVIGATE`/`RETURN_HOME` → `navigate`; `RELOCATE`/`STOP` → `receive_relocation_command`; `CAPTURE_IMAGE` → `capture_image`; `RUN_MODEL` → `run_model`; `THERMAL_SCAN`/`START_SCAN` → `thermal_scan`.

Eligibility is authoritative in Core: matching tenant, active lifecycle, optional project/type/capabilities, no active exclusive assignment, online connection/current twin, minimum battery, and optional target distance. Ranking is domain score/proposal order where supplied, then distance, higher battery, and stable device ID. The frontend has no candidate-preview or rejection-diagnostic endpoint.

Creation timing fields, when returned, are microseconds: `candidate_selection_duration_us`, `routing_duration_us`, `persistence_duration_us`, and `total_duration_us`.

### Command document

A command contains `command_id`, `tenant_id`, `device_id`, `task_id`, `command_type`, immutable JSON `payload`, `status`, per-device `sequence_number`, `correlation_id`, `causation_id`, `attempt_count`, `max_attempts`, `version`, `created_at`, `available_at`, optional `sent_at`, `acknowledged_at`, `completed_at`, `expires_at`, optional `ack_status`, arbitrary JSON `result`, and optional `last_error`.

Command states are `PENDING`, `DELIVERED`, `ACKNOWLEDGED`, `COMPLETED`, `FAILED`, `EXPIRED`, and `CANCELLED`. Only the lowest outstanding per-device sequence is deliverable. `DELIVERED` records a durable delivery attempt, `ACKNOWLEDGED` requires an `ACCEPTED` or idempotent `DUPLICATE` ACK, and `COMPLETED` requires a successful result. Delivery reconciliation can return `DELIVERED` to `PENDING` with backoff while retaining command identity.

The command read model does not expose `schema_version` or delivery-observation timing from the transport envelope. It exposes only aggregate attempt count, latest sent time, next available time, and latest error. ACK reason is not stored separately; terminal ACK failure detail is represented through `ack_status`, `last_error`, and command/task failure fields. Result timestamp is `completed_at`.

### Browser update availability

The dashboard WebSocket subscribes only to normalized telemetry from Redis Pub/Sub. Task/command lifecycle outbox events go to Kafka topics but have no browser subscription or durable read-oriented activity endpoint. Operations pages must therefore hydrate through REST and poll only while mounted: active lists/details may refresh modestly; terminal details stop network polling. Activity can only be labelled session/current-state activity, not audit history.

Known orchestration errors include `INVALID_TASK`, `NO_ELIGIBLE_DEVICE`, `ROUTING_BUSY`, `ROUTING_TIMEOUT`, `ROUTING_UNAVAILABLE`, `NO_ROUTE`, `NO_ROAD_NODE`, `UNSUPPORTED_PROFILE`, `OUTSIDE_REGION`, `PLANNER_UNAVAILABLE`, `INVALID_STATE_TRANSITION`, `NOT_FOUND`, `FORBIDDEN`, and `ORCHESTRATION_ERROR`.

## Phase 3 Mobility contracts

All canonical Mobility calls are read-authorized and tenant-scoped by backend middleware. The browser must keep the three spatial mechanisms distinct: canonical Mobility nearby search, road routing, and the legacy in-memory compatibility matcher.

| Method | Browser path | Backend path | Request | Response | Product status |
| --- | --- | --- | --- | --- | --- |
| GET | `/api/engine/spatial/devices/nearby` | `/api/v1/spatial/devices/nearby` | Required `lat`, `lon`; `radius_meters` defaults to 5,000; `limit` defaults to 20 and is bounded by `MOBILITY_MAX_RAW_CANDIDATES` | `{count,devices}` where each item is `{state,distance_meters}` | Canonical nearby device discovery |
| POST | `/api/engine/routes` | `/api/v1/routes` | `{mobility_profile,origin,destination,policy}`; tenant ID in a payload is overwritten by authenticated scope | RouteResult | Canonical exploratory road routing |
| GET | `/api/engine/routes/calculate` | `/api/v1/routes/calculate` | `src_lat`, `src_lon`, `tgt_lat`, `tgt_lon`; always road vehicle + fastest | Legacy success document without the standard envelope | Compatibility only; not used by Phase 3 |
| GET | `/api/engine/nodes/match` | `/api/v1/nodes/match` | Legacy coordinate/radius matching parameters | Runtime in-memory Haversine result with compatibility ETA assumptions | Compatibility only; not the Mobility index |
| GET | `/api/engine/zones/predicted` | `/api/v1/zones/predicted` | None | Zone array: `id`, `lat`, `lon`, `radius_km`, `required_assets`, numeric `target_class`, `tenant_id` | Experimental legacy density heuristic |
| GET | `/api/engine/readyz` | `/readyz` | None | Engine/core readiness, module states/components/details and runtime | Read-only Mobility status and diagnostics; frontend proxy addition required |

### Canonical nearby response

`SpatialState` exposes tenant/device identity, `position` (the indexed position), `reported_position` (latest accepted report), optional heading/speed, exact `mobility_profile`, H3 cell, observation/index timestamps, boot/version identity, and quality `{valid,confidence,anomalies}`. Results are sorted by exact Haversine distance and then stable device ID. The endpoint does not return registry display name, project, battery, lifecycle, or connectivity; those require the existing tenant-scoped twin endpoint for a selected device. It supports no device/profile/project/capability filters.

Coordinates are decimal degrees. Radius is metres. Backend validation allows latitude `[-90,90]`, longitude `[-180,180]`, positive radius up to the deployment-configured maximum (10 km by default), and a limit up to the deployment-configured raw candidate maximum (50 by default). These maxima are not exposed dynamically, so the frontend uses the repository defaults and reports that configuration gap.

### Route request and response

Profiles are `ROAD_VEHICLE`, `GROUND_ROBOT`, `AERIAL_DRONE`, and `STATIC`; current global routing accepts only `ROAD_VEHICLE`. Policies are `SHORTEST` and `FASTEST`. A successful RouteResult contains `route_id`, `road_graph_version`, `snapshot_version`, `policy`, `distance_meters`, Go `time.Duration` JSON in nanoseconds as `estimated_time`, ordered `waypoints` using `{latitude,longitude,altitude_meters?}`, `edge_ids`, and `expanded_nodes`.

The road router uses KD-tree endpoint snapping, bounded workers/per-tenant concurrency, A*, and one immutable cost snapshot throughout a request. `SHORTEST` minimizes distance; `FASTEST` uses the snapshot's current travel costs. Current routing errors are `ROUTING_BUSY` (429), `ROUTING_TIMEOUT` (504), `ROUTING_UNAVAILABLE` (503), `NO_ROUTE`, `NO_ROAD_NODE`, `OUTSIDE_ROUTING_REGION`, and `UNSUPPORTED_MOBILITY_PROFILE` (422). Unknown failures become `ROUTING_ERROR` (500). Standard failures include a request ID.

### Readiness, routing runtime, and traffic metadata

`/readyz` exposes a `mobility` module when enabled. Its state is `STARTING`, `READY`, `DEGRADED`, `FAILED`, or `STOPPED`; components currently contain `spatial` and `routing`. Details, when a graph is loaded, include `road_graph_version`, road node/edge counts, `routing_snapshot_version`, `traffic_scope`, refresh interval, traffic edge-state count, overlay byte estimate, and `routing_runtime` with cumulative request/busy counts, queue depth/capacity, and active tenant limiter count. Worker count, timeout count, active request count, individual limiter occupancy, route latency, and route history are not exposed.

Traffic scope is currently only `SHARED_TRUSTED`. The browser receives snapshot metadata and aggregate internal state counts, but no individual edge speed, confidence, sample count, observation time, cost, or geometry. Therefore Phase 3 must not draw a congestion layer.

### Predicted zones and authority limitation

Predicted zones are a last-hour PostgreSQL telemetry density view grouped by coordinates rounded to two decimals, limited to three cells, with fixed 2 km radius and nominal required asset count. It is a heuristic, not ML, forecasting, or autonomous action. The backend now scopes the query and returned tenant identity authoritatively; platform admins must select a tenant explicitly.

## Phase 4 platform contracts

Phase 4 uses only existing tenant-scoped APIs. Role selection in the browser is presentation policy; the bearer principal remains the backend authority. Platform administrators can create and change tenants. Platform and tenant administrators can mutate projects, devices, capabilities and credentials. Audit access is limited to those administrator roles. Operators and viewers retain read-only platform diagnostics.

### Registry

| Resource | Available operations | Important limits |
| --- | --- | --- |
| Tenant | Create, direct ID lookup, set `ACTIVE`, `SUSPENDED`, or `DEACTIVATED` | No tenant-list endpoint. Tenant mutation is platform-admin only. The API accepts direct status setting and does not publish a stricter transition graph. |
| Project | List/get, create, patch metadata/name/description/status | Status is `ACTIVE` or `ARCHIVED`; the backend permits reactivation. There is no delete. |
| Device | List/get, create, patch versions/metadata, activate/suspend/decommission | Decommissioning is terminal. Registration starts at `REGISTERED`. Device types are identifiers; there is no device-type catalog endpoint. |
| Capability | List catalog, list assignments, PUT assignment/configuration, DELETE assignment | Removing an assignment affects future eligibility, not commands already created. |
| Credential | List metadata, issue, rotate, revoke | Raw secret is returned exactly once on issue/rotation. Hashes and old secrets are never returned. Rotation atomically revokes the selected active credential and issues a replacement. API issuance does not accept expiry configuration. |
| Connection ticket | Issue under an active device with an active credential | Short-lived, one-time gateway WebSocket authentication. Browser WebSocket code uses this instead of placing a long-lived credential in a URL. |

Authentication derives tenant and device identity from the credential or ticket. A telemetry payload cannot select a different tenant/device. Tenant/device suspension and credential revocation are observed by existing sessions during gateway registry revalidation.

### Observability and audit

| Browser path | Runtime source | Semantics |
| --- | --- | --- |
| `/api/gateway/healthz`, `/readyz` | Gateway process | Liveness and dependency readiness. Readiness reports the first failing Kafka, Redis, or registry dependency. |
| `/api/engine/healthz`, `/readyz` | Engine process | Liveness plus Core/module readiness and current runtime details. |
| Gateway `/api/v1/metrics/orchestration` | Gateway memory | Delivery, acknowledgement, connection and related process counters/gauges. |
| Engine `/api/v1/metrics/orchestration` | Engine memory | Task/command counters and pending gauge. Counters reset on restart and are not durable time series. |
| `/api/v1/audit-events` | PostgreSQL | Latest 100 current-tenant events, newest first. There are no server filters, cursor, export, or cross-tenant query. |
| Dashboard WebSocket | Redis normalized projection | Live normalized telemetry only. It is not raw Kafka access or durable history. |

The failures view composes bounded REST reads for failed/expired tasks and commands and stale/offline twins. The event inspector holds at most 100 normalized telemetry events in tab memory. Entity trace performs exact task, command, or twin lookup; the backend exposes neither distributed spans nor arbitrary request-ID lookup.

### Device simulator protocol

The simulator obtains a one-time connection ticket and connects to `/ws/telemetry`. It sends binary Protobuf `SpatialObject` fields 1–15, including boot identity and monotonic sequence. The gateway derives authenticated tenant/device identity and validates the frame before Kafka publication. Incoming command text frames are schema-checked `COMMAND` envelopes. Outgoing text control frames use exact `COMMAND_ACK` and `COMMAND_RESULT` shapes. Delayed replies, duplicate telemetry, lower sequence telemetry, no-ACK behavior and a fresh boot can be exercised; none of this simulator state is persisted.

### Explicitly unavailable

Phase 4 does not fabricate tenant discovery, historical uptime/metrics, Kafka topic browsing, DLQ browsing/replay, server-side audit filters/export, distributed tracing, secret recovery, credential expiry selection, firmware deployment, bulk registry mutation, or notification management. These require new backend contracts.
