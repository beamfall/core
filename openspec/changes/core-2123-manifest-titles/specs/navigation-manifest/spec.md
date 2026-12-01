## ADDED Requirements

### Requirement: Default manifest titles cover every shipped locale

Every core-served default navigation and Home shelf title in the manifest SHALL carry text for each
shipped locale. Library titles are user data and are exempt.

#### Scenario: A German client reads the default manifest

- **WHEN** the manifest document is built for a Profile with no plugin-bound Library
- **THEN** each default navigation node and Home section title has non-empty en, fr, de, es and pt text
