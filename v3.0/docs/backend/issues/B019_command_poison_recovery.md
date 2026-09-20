# B019 - Poison command recovery

## Resolution

Malformed, unsupported-schema, and identity-invalid command notifications are converted to a bounded quarantine envelope on `device.command.dead-letter.v1`. It contains only attributable source metadata and extractable identities, never the source payload. Publication is retried with cancellation and the source offset is committed only after DLQ success.

PostgreSQL remains command authority. Reconciliation emits a deterministic, version-specific notification for due pending commands, so an already-connected device can recover without a second command or a reconnect. Repeated and concurrent scans are duplicate-safe through the outbox event identity.

## Verification

Tests cover poison classification, payload redaction, metadata, supported envelopes, and duplicate-safe durable re-notification. The Compose topic bootstrap includes the command DLQ.
