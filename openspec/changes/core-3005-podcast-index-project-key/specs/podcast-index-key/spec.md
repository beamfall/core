## ADDED Requirements

### Requirement: Official builds carry a Beamfall Podcast Index key pair

An official release build SHALL carry the Beamfall Podcast Index key and secret, injected at
build time from the release secure store and never committed. A build without them SHALL carry no
key and SHALL make no Podcast Index request. Neither value SHALL appear in the graph, the logs or
git.

#### Scenario: Release build

- **WHEN** the release build runs with `PI_KEY` and `PI_SECRET` from the release secure store
- **THEN** the server signs Podcast Index requests with that pair

#### Scenario: Source build

- **WHEN** the server was built without the pair and the operator saved none
- **THEN** podcast search, trending and categories make no Podcast Index request

### Requirement: An operator key pair overrides the bundled pair

The server SHALL use the operator's Podcast Index key and secret from the 0600 secrets directory
when the operator saved either half, and the bundled pair only when the operator saved neither. It
SHALL never sign with one operator half and one bundled half.

#### Scenario: Operator saves a key

- **WHEN** the operator saves a key and secret
- **THEN** Podcast Index requests use the operator pair, and clearing both restores the bundled pair

#### Scenario: Operator saves only a key

- **WHEN** the operator saves a key without a secret
- **THEN** the server makes no Podcast Index request rather than pairing it with the bundled secret

### Requirement: A refused or rate-limited key falls back to iTunes with a Manager notice

When Podcast Index answers 401 or 403, the server SHALL stop using that pair until a different
pair is configured. When it answers 429, the server SHALL stop using the pair for one hour. While
a pair is stopped, podcast search, trending and categories SHALL use only the keyless iTunes
directory, and the owning plugin's status in the Manager SHALL show a degraded
`directory-podcast-index` row that carries no credential. Podcast Index requests SHALL spend the
per-server feed request budget.

#### Scenario: Revoked key

- **WHEN** Podcast Index answers 401
- **THEN** later requests skip Podcast Index, categories use the iTunes directory and the Manager
  shows the degraded row

#### Scenario: Rate limited

- **WHEN** Podcast Index answers 429
- **THEN** the server skips Podcast Index for one hour, then tries it again
