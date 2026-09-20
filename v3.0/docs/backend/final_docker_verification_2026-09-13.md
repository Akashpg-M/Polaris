# Final Docker verification - 2026-09-13

## Result

PASS. The Compose deployment builds, becomes healthy, processes the complete telemetry and command paths, recovers from dependency and process interruptions, and remains healthy after the full Phase 4.2 load profile.

## Executed verification

- Full backend `go test ./...` with live PostgreSQL and Redis integration tests, followed by `go vet ./...`.
- Frontend TypeScript/Vite production build in the Docker multi-stage build.
- `smoke-test.ps1`: Simulator -> Gateway -> Kafka -> Engine -> Redis -> PostgreSQL -> Dashboard; 1.303 seconds for the first proof and repeat proofs between 1.232 and 1.241 seconds.
- `reliability-test.ps1`: replay idempotency, transient retry, commit failure replay, unsupported-schema DLQ, graceful shutdown, fetch recovery, and consumer recreation.
- `phase2-identity-test.ps1`: registry, credentials, revocation, session invalidation, tenancy, audit, and outbox.
- `phase3-command-test.ps1`: durable delivery resume, engine/gateway restart, Redpanda outage/recovery, idempotency, RBAC, and tenant isolation.
- `phase4-mobility-test.ps1`: spatial state, road-graph routing, and durable navigation planning.
- `phase4-mobility-rebuild-test.ps1`: restart/rebuild, freshness, eligibility exclusions, uniqueness, and tenant isolation.
- `phase4-module-isolation-test.ps1`: core telemetry and generic command operation with Mobility disabled.
- `phase4-routing-overload-test.ps1`: bounded overload, unrelated telemetry/task progress, and route recovery.
- `phase4-closure-soak.ps1`: the full default profile of 1,000 heterogeneous devices for 45 seconds and 120 tasks.
- Deployment configuration resolution, service probes, Kafka topic/group inspection, PostgreSQL verification, Redis verification, and fatal-log scan.

## Final runtime evidence

- Gateway, Engine, Frontend, PostgreSQL, Redis, and Redpanda: healthy.
- Migration and Kafka initialization jobs: exited successfully with code 0.
- Engine and Gateway `/healthz`: live; `/readyz`: ready.
- Mobility spatial and routing components: ready; routing queue empty after the run.
- Kafka engine, archive, and command dispatcher groups: stable with total lag 0 across all three partitions.
- PostgreSQL: 8,586 telemetry rows, 1,286 devices, 136 tasks, and 134 commands accumulated across the verification runs.
- Transactional outbox: 0 pending and 0 failed rows after recovery/drain.
- Redis: 1,910 keys after the run. A zero live subscriber count on the dashboard Pub/Sub channel is expected when no browser is connected; smoke verification independently observed the projected dashboard event.
- Recent Gateway, Engine, and Frontend logs: no panic, fatal, segmentation-fault, data-race, or uncaught-exception signatures.
- Frontend root: HTTP 200.

## Full soak outcome

- 1,000/1,000 connections established; 0 connection errors.
- 8,500 telemetry frames sent.
- 120 tasks created; 120 commands delivered; 120 physical executions.
- 0 duplicate deliveries and 0 duplicate physical executions.
- 0 identity mutations.
- 0 server, transport, or unexpected errors.
- The 58 classified request outcomes were expected bounded-overload responses/timeouts; the system recovered and its route queue returned to zero.

The Gateway's cumulative database wait count increased during the deliberately ramped 1,000-connection load. It returned ready with no in-use connections and caused no failed connections or telemetry. This is capacity-sizing evidence, not a functional failure. The Engine held roughly 0.9 GiB early in the soak because the Chennai road graph contains about 690,000 nodes and 1.44 million edges; production memory limits should account for the selected graph.

## Evidence files

- `FINAL_DOCKER_CHECK_SOAK_RESULT.json`
- `FINAL_DOCKER_CHECK_CONTAINER_STATS.jsonl`
- `PHASE_4_2_MOBILITY_REBUILD_RESULT.json`
- `PHASE_4_2_ROUTING_OVERLOAD_RESULT.json`

An automated dashboard screenshot was not produced because the available in-app browser runtime rejected its own plugin dependency as outside its configured trusted path. This is a tooling boundary outside the Polaris containers. Dashboard delivery itself was verified by the end-to-end smoke test, Redis projection assertion, frontend container health, and HTTP 200 response.
