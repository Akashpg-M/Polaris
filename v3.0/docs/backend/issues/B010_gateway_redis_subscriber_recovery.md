# B010 - Gateway Redis subscriber recovery

## Scope and root cause

The dashboard and gateway-command subscribers each created one Redis Pub/Sub subscription and ranged its channel. If that subscription terminated, the goroutine exited permanently while readiness continued to report Redis as healthy based only on `PING`.

## Design decision

A shared resilient subscriber lifecycle now confirms each subscription, consumes messages, records failures, waits with bounded exponential jitter, and resubscribes until application cancellation. It exposes running, connected, last-success, last-error, and reconnect-count state. Gateway readiness requires both the dashboard and command subscribers to be running and connected. Command delivery retains its fixed worker pool and per-device hash routing, so reconnects do not create duplicate runaway workers.

## Files changed

- `backend/internal/adapter/repository/redis_subscriber.go`
- `backend/internal/adapter/repository/redis_subscriber_test.go`
- `backend/internal/adapter/handler/device_connections.go`
- `backend/cmd/gateway/main.go`

## Schema, security, and tenancy

No schema or public API authorization changes were made. The command channel remains gateway-specific and existing envelope tenant/device validation and delivery controls remain in place.

## Verification

Focused tests inject consecutive subscription and connection failures, prove eventual recovery and message delivery, verify state transitions, and prove cancellation interrupts a long backoff. Both production subscriptions use the tested supervisor, and the full Go suite passed on 2026-09-12.

## Rollback and remaining risk

Rollback is code-only. Redis Pub/Sub remains an ephemeral notification path; durable command reconciliation and Redis latest-state/API reads remain the recovery mechanisms for missed notifications.
