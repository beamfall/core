## ADDED Requirements

### Requirement: No build carries a Podcast Index key

Podcast Index keys SHALL be per-operator only (owner decision 2026-12-11; Podcast Index terms of
service v1.1 section 4.2.1 forbid a developer key in open-source software). No release, build
script or repository SHALL inject or embed a Beamfall key or secret, and bundled credentials that
name the `podcast-index-key` or `podcast-index-secret` refs SHALL be ignored. Only the operator's
0600 secrets directory resolves the pair, and neither value SHALL appear in the graph, the logs or
git.

#### Scenario: Release build

- **WHEN** the release build runs
- **THEN** it injects no Podcast Index key, and the server makes no Podcast Index request until the
  operator saves their own pair

#### Scenario: Bundled refs

- **WHEN** a build's bundled credentials name the podcast-index refs
- **THEN** the server ignores them and resolves only the operator's pair

### Requirement: The operator registers their own key pair

The operator SHALL save their own Podcast Index key and secret in Manage > Subscriptions, and the
setup copy SHALL link to the api.podcastindex.org signup. The server SHALL use the pair only when
both halves are saved, and SHALL make no Podcast Index request, using iTunes only, otherwise.

#### Scenario: Operator saves a pair

- **WHEN** the operator saves a key and secret
- **THEN** Podcast Index requests use that pair

#### Scenario: Operator saves only a key

- **WHEN** the operator saves a key without a secret
- **THEN** the server makes no Podcast Index request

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
