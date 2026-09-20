# B012 - Transient telemetry failure

## Problem and root cause

Valid telemetry was sent to the permanent DLQ after a small fixed number of Redis or PostgreSQL attempts. The consumer then committed beyond an infrastructure outage, turning a temporary dependency failure into a permanent projection/archive gap.

## Chosen design

Valid events now use partition-blocking retries with cancellation-aware capped exponential backoff and jitter. The retry exponent is bounded but the valid event is never reclassified as poison merely because an outage lasts longer. Invalid envelopes and unsupported schemas remain permanent failures and are quarantined with stable category/code and source coordinates before commit.

## Alternatives rejected

A retry-topic topology was rejected because preserving strict per-device/partition order would add unnecessary routing and replay complexity.

## Files and contracts

Changed the spatial consumer, PostgreSQL archiver, and reliability tests. There is no schema or public API change. DLQ headers now include `failure_category=PERMANENT_EVENT_FAILURE` and a stable `error_code`.

## Tenant, security, and recovery

Partitioning and tenant/device identity are unchanged. No secret metadata is added. A transient failure retains the source offset; replay remains at-least-once and idempotent.

## Tests and runtime verification

Tests cover recovery after repeated projection failures, exact offset commit, prolonged outage, cancellation, no commit beyond a failed event, no transient DLQ, permanent malformed/schema DLQ, replay, and multiple partitions. Focused and full dependency-backed Go suites passed.

## Compatibility and remaining risk

The change removes data-loss behavior but a failed partition can exert backpressure while its dependency is unavailable. Cross-partition worker isolation is intentionally deferred rather than weakening ordering.
