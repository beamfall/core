## MODIFIED Requirements

### Requirement: Landlock dependency upgrades preserve the installed policy

The server SHALL construct FFmpeg and local-inference Landlock rulesets with an
ABI-compatible ruleset structure whose handled filesystem mask is exactly the
existing ABI-derived mask. Updating the generated `x/sys` binding SHALL NOT
drop an access bit, add a grant, or change required-kernel behavior. Core SHALL
pass the exact current generated structure size with every non-filesystem field
zero, preserving the kernel's extensible-structure contract.

#### Scenario: Current kernel ABI is enforceable

- **WHEN** either confinement profile creates its Landlock ruleset
- **THEN** the kernel receives the complete ABI-derived handled access mask
- **AND** path grants remain bounded to the profile's existing declared roots

#### Scenario: Generated binding changes

- **WHEN** the coherent `golang.org/x/*` graph selects `x/sys` v0.49 or later
- **THEN** compile-time and hostile behavior tests prove both profiles still
  create the exact intended ruleset rather than bypassing confinement
