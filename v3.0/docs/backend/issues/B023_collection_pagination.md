# B023 - Standard collection pagination

## Resolution

Devices, twins, tasks, commands, projects, audit events, operator keys, and device credentials return `items`, `next_cursor`, and `has_more` inside the established API response envelope. Limits are explicitly validated from 1 through 100. Opaque HMAC-protected cursors bind resource kind, authoritative tenant/scope, and stable continuation value; cross-tenant, wrong-resource, malformed, and tampered cursors receive a 400 response.

Device/task/command/project/key/credential collections use stable ID order. Audit retains descending `(created_at,audit_id)` order and carries both fields in its signed cursor. Static capability catalogs remain arrays by design. The frontend client unwraps collection items so existing screens continue working while metadata is available for future navigation.

## Verification

Cursor tests cover opacity, exact continuation, tampering, resource mismatch, and tenant mismatch. The backend suite and vet pass. Compose configuration resolves successfully, and the frontend production build passes inside its Docker multi-stage image.
