## Why
CORE-4642 requires a Mac to serve selected local media through Tower. ADR-0123 and ADR-0129 require a single main authority, mutual identity confirmation and a reverse connection.

## What Changes
- Extend the existing node host with operator-bound read-only enrollment, index publication and bounded direct byte-range transport.
- Run the attached worker without a listener or local catalog. Scope files to a selected root and authenticated library. Reject unsupported operations.
- Keep the main server responsible for all stream grants, access checks and catalog rows.

## Impact
Core nodehostd, app composition, catalog binding, direct delivery and attached command. No change to Media wire fields. Disabled until explicitly configured.

CORE-4642 follow-up covers bound-node upgrades, stream inventory, live index refresh and committed media events. Preserve both catalog migrations and all existing pin checks.
