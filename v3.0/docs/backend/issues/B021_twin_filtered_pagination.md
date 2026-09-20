# B021 - Twin connectivity pagination

## Resolution

Twin listing now walks stable, tenant-scoped registry pages until it fills the requested filtered page, reaches the end, or reaches a 1,000-device safety budget. The external opaque cursor advances by the last registry identity actually examined, so no candidate is silently skipped when the first unfiltered page has no matching connectivity state. A safety-budget stop truthfully returns `has_more=true`.

## Consistency semantics

Connectivity is a changing Redis projection, so pages are eventually consistent rather than snapshot-isolated. Cursor structure and registry traversal remain deterministic; a device whose connectivity changes between requests can enter or leave later page membership.
