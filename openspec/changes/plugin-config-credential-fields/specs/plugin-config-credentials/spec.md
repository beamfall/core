## ADDED Requirements

### Requirement: Plugin config fields cannot hold credentials

Core SHALL refuse a plugin bundle or package manifest that declares a config field whose name
names a credential, because config values persist in plaintext operational config.

#### Scenario: Plugin declares an API key config field

- **WHEN** a plugin bundle declares a config field named `api-key`
- **THEN** validation fails and the error points the author to an AuthRef or plugin-scoped secret

#### Scenario: Plugin declares ordinary config

- **WHEN** a plugin bundle declares config fields named `region` or `sort-key`
- **THEN** validation succeeds
