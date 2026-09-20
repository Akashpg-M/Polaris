# B017 - Failed outbox visibility and recovery

## Resolution

The Engine exposes tenant-scoped counts, oldest pending time, last durable publish/failure, and relay runtime state without exposing payloads. A narrow administrator retry locks one `FAILED` row, preserves event identity, resets only retry state, and records the request in the same database transaction. Concurrent retries permit one winner. Relay publication uses capped exponential delay with jitter and cancellation; readiness fails only when the worker is stopped or failures have reached the terminal state.

## Verification

Unit/build tests pass and live PostgreSQL integration coverage verifies visibility, atomic concurrent retry, preserved identity, and audit creation. The Compose schema is idempotent. The Phase 3 broker outage proof stopped and restored Redpanda while durable outbox work remained recoverable; the relay drained after recovery, and the final deployment check found zero `PENDING` and zero `FAILED` outbox rows.
