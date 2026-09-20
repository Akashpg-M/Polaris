# B011 - Spatial Kafka consumer recovery

## Scope and root cause

The spatial consumer's fetch goroutine returned after any non-cancellation Kafka fetch error. The main loop then flushed and exited, so a transient network or broker incident required an engine restart.

## Design decision

The fetch worker now distinguishes cancellation, explicitly permanent errors, and transient errors. Transient errors mark the worker degraded, wait with bounded exponential jitter, optionally replace the reader, and resume fetching. Replacing a group reader is safe for this at-least-once design: uncommitted offsets may replay, while existing idempotent consumers make replay harmless. Manual commits remain partition-aware and occur only after safe processing of the highest contiguous offset. Fetch-loop running/connected/progress/error state participates in `Healthy()` without expanding into the later general worker-health redesign.

## Files changed

- `backend/internal/application/stream/kafka_consumer.go`
- `backend/internal/application/stream/kafka_consumer_reliability_test.go`

## Schema, security, and tenancy

No schema or external API changes were needed. The partition key and per-partition batching rules are unchanged.

## Verification

Focused tests cover repeated transient errors, recovery and processing, reader recreation and closure, exact committed partition/offset, graceful shutdown, commit failure replay, and cancellation during backoff. The full dependency-backed Go suite passed on 2026-09-12.

## Rollback and remaining risk

Rollback is code-only. Unknown errors are treated as transient unless they implement the explicit permanent-error classification, favoring availability and safe replay. Broader lag and worker diagnostics remain B030/B034 work.
