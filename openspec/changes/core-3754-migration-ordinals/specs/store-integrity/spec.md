## ADDED Requirements

### Requirement: Migration ordinals are unique per database

The store SHALL validate every embedded migration set before opening its databases. The migration loader SHALL reject duplicate numeric ordinals within each set before touching the database and identify both conflicting filenames in the error.

#### Scenario: Two migration files claim the same ordinal

- **WHEN** two migration files in one set share an ordinal
- **THEN** the store refuses to open, and the error names both files
