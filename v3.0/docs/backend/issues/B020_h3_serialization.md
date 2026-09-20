# B020 - Browser-safe H3 serialization

## Resolution

Mobility keeps H3 cells as an efficient 64-bit value internally but marshals the public contract as a canonical lowercase hexadecimal string. Public decoding requires a quoted hexadecimal value and rejects numbers, nulls, malformed text, empty values, and overflow. Frontend `SpatialState.h3_cell` is now `string`.

## Verification

The contract test round-trips the maximum 64-bit value exactly and covers invalid forms. The complete Mobility test suite passes.
