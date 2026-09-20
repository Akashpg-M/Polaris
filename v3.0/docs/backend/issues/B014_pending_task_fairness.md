# B014 - Pending task fairness

## Resolution

Pending tasks now carry a durable next-evaluation time, attempt count, last scheduling attempt, and reason. The pending scan selects only due work in priority/order sequence. An unsuccessful assignment defers that task with capped exponential backoff, allowing later work to enter the bounded reconciliation window while preserving priority among currently due tasks. Explicit retry resets the scheduling metadata.

## Verification

The integration test places fifty unassignable critical tasks ahead of a normal task, defers the first page, and proves the later task becomes visible. It also verifies diagnostic persistence, due-time reconsideration, and expiry. Database constraints and the existing transactional assignment lock continue to prevent concurrent double assignment.

## Compatibility

The schema update is additive and idempotent. Existing tasks become immediately due, preserving their prior behavior on upgrade.
