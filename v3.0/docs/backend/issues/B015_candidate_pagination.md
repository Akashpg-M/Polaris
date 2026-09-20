# B015 - Candidate pagination correctness

## Resolution

Assignment keeps PostgreSQL lifecycle, capability, project, and availability filtering authoritative, then evaluates operational Redis state in bounded pages. An empty first page of valid state no longer means no eligible device exists: evaluation continues until enough valid candidates are found or the 500-candidate safety budget is exhausted. Mobility remains advisory: it proposes ordered candidates, Core revalidates them, and PostgreSQL commits the assignment.

## Verification

Focused integration coverage creates fifty offline/ineligible candidates followed by an eligible fifty-first device and proves assignment succeeds through both standard and Mobility-style proposal paths. Existing tests cover capability, busy-device, offline-state, and no-match behavior.

## Operational note

The finite search budget deliberately bounds dependency work. Fleets exceeding it are retried by the fair scheduler rather than scanned without limit.
