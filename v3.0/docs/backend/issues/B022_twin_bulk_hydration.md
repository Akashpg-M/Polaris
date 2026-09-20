# B022 - Twin bulk hydration

## Resolution

Twin pages reuse already-selected device rows, fetch capabilities for all page device IDs in one bounded tenant-scoped SQL query, and fetch Redis hashes in one pipeline. Component parsing, missing state, connectivity classification, unknown components, lifecycle metadata, and tenant isolation retain the single-twin semantics.

## Performance boundary

Each internal page uses the registry list query, one capability query, and one Redis pipeline rather than two database calls and one network call per device. Work remains bounded to 100 devices per internal page and the 1,000-device filtered traversal budget; no production performance claim is inferred from development timing.
