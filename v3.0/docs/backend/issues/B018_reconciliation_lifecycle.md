# B018 - Transactional reconciliation lifecycle

## Resolution

Task expiry, command ACK timeout, command expiry, max-attempt failure, task terminal state, and assignment release now operate on bounded, ordered, skip-locked claims. Each externally meaningful transition writes its audit record and outbox event before the transaction commits. Status guards and row locks make repeated or concurrent reconciliation idempotent.

## Verification

Live PostgreSQL integration coverage drives concurrent pending-task expiry and max-attempt command failure, then checks terminal states, assignment release, and exactly one audit/outbox representation for each affected entity. The full Compose command recovery proof and 1,000-device soak also passed.
