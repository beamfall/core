## ADDED Requirements

### Requirement: Startup recovery requires exclusive data directory ownership

Serve and offline commands that write through the Store SHALL hold the data directory's
server lock while running startup recovery. Serve SHALL complete recovery before starting
listeners or jobs. Offline Store writers SHALL complete recovery before the requested write
and refuse when another process holds the lock. Inspection openers SHALL leave pending
recovery state untouched.

#### Scenario: Inspection while serve owns the directory

- **WHEN** a pending recovery record exists and capabilities inspects a running server's data directory
- **THEN** capabilities reads the configured state and leaves the recovery record untouched

#### Scenario: Owner startup or offline write

- **WHEN** serve or an offline Store writer acquires the server lock
- **THEN** it completes startup recovery before exposing the server or performing the requested write

#### Scenario: Restore drill

- **WHEN** a restore drill verifies a private restored copy
- **THEN** it also runs startup recovery on that copy
