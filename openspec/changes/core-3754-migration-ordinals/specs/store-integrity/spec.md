## ADDED Requirements

### Requirement: Migration ordinals are unique per database

The store SHALL validate every embedded migration set before opening its databases. The migration loader SHALL require filenames in the form `<numeric ordinal>_<name>.sql`, with a nonempty name, and reject malformed filenames before touching the database. It SHALL reject duplicate numeric ordinals within each set and identify both conflicting filenames in the error.

#### Scenario: Two migration files claim the same ordinal

- **WHEN** two migration files in one set share an ordinal
- **THEN** the store refuses to open, and the error names both files

#### Scenario: A migration filename has no ordinal separator

- **WHEN** a migration set contains `0146_first.sql` and `0146-second.sql`
- **THEN** the store refuses to open, and the error identifies `0146-second.sql` as malformed
