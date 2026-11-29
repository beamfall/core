## ADDED Requirements

### Requirement: Startup recovery requires exclusive data directory ownership

Serve and offline commands that write through the Store SHALL hold the data directory's
server lock while running startup recovery. Serve SHALL complete recovery before starting
listeners or jobs. Offline Store writers SHALL complete recovery before the requested write
and refuse when another process holds the lock. Inspection openers SHALL leave pending
recovery state untouched and read the existing schema without applying migrations.

#### Scenario: Inspection while serve owns the directory

- **WHEN** a pending recovery record exists and capabilities inspects a running server's data directory
- **THEN** capabilities reads the configured state and leaves the recovery record untouched

#### Scenario: Owner startup or offline write

- **WHEN** serve or an offline Store writer acquires the server lock
- **THEN** it completes startup recovery before exposing the server or performing the requested write

#### Scenario: Restore drill

- **WHEN** a restore drill verifies a private restored copy
- **THEN** it also runs startup recovery on that copy

#### Scenario: Offline restore replaces the data directory

- **WHEN** an offline restore replaces a data directory
- **THEN** it holds the original lock and uses the restore journal to exclude other owners until it locks the restored directory or completes rollback

#### Scenario: Pre-migration snapshot retention

- **WHEN** an owner opens the store for an offline write or server startup fails before binding the HTTP listener
- **THEN** the migration snapshot retention counter does not advance
- **AND** a server that binds its listener successfully records one boot under the data directory lock
