## ADDED Requirements

### Requirement: Sibling scan roots follow BEAMFALL_SIBLINGS_ROOT

When `BEAMFALL_SIBLINGS_ROOT` is set, `featurecheck` SHALL resolve every sibling scan root under
that directory instead of beside the core checkout, and SHALL write the commit of each sibling
scan root it reads to stderr before scanning.

#### Scenario: Fresh layout

- **WHEN** `featurecheck` runs with `BEAMFALL_SIBLINGS_ROOT` naming a layout that holds
  `beamfall-web`
- **THEN** it credits web cells from that layout and logs `scan root <layout>/beamfall-web at <sha>`

### Requirement: The gate refuses stale sibling checkouts

Before taking the gate slot, the gate SHALL check every present sibling scan root against its
GitHub main and SHALL refuse to start, naming the repository, when a sibling's HEAD is not that
commit. With `BEAMFALL_SIBLINGS_MATCH=contains` the check SHALL instead require HEAD to contain
GitHub main. When the remote cannot be read within a time limit or the root is not a checkout,
the check SHALL fail rather than pass.

#### Scenario: Stale shared checkout

- **WHEN** the shared `beamfall-web` checkout is behind GitHub main
- **THEN** the gate exits before taking the slot and names `beamfall-web`, its head and main

#### Scenario: Merge-train layout

- **WHEN** `BEAMFALL_SIBLINGS_MATCH=contains` and a sibling's HEAD is a merge of GitHub main and a
  PR under test
- **THEN** the check passes

### Requirement: The gate scans only the sibling commits it verified

Uncommitted or untracked files in a sibling SHALL fail the freshness check, and SHALL only warn
under `BEAMFALL_SIBLINGS_MATCH=contains`. The gate SHALL pass the commits it verified to the
coverage ratchet, which SHALL refuse a sibling whose commit has changed since.

#### Scenario: Untracked test file

- **WHEN** a sibling holds an untracked test file
- **THEN** the freshness check fails and lists the file

#### Scenario: Sibling moves while the gate waits

- **WHEN** a sibling checkout changes commit after gate entry checked it
- **THEN** the coverage ratchet fails, naming the sibling and both commits
