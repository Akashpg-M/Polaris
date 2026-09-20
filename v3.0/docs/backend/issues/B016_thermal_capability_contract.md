# B016 - Built-in thermal capability contract

## Resolution

The authoritative capability catalog now seeds `thermal_scan`. A contract test enumerates every built-in task/command mapping so planner policy cannot silently reference a capability absent from a clean database.

## Verification

The migration was applied twice to the upgraded Compose database without duplicate rows. Integration tests verify catalog membership, exact built-in mappings, assignment of `thermal_scan` to a device, and thermal device eligibility.

## Compatibility

The seed uses conflict-safe insertion and is safe for fresh and upgraded deployments. No frontend-only special case was introduced.
