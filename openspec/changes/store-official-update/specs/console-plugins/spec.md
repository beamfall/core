## ADDED Requirements

### Requirement: Update official packages in place
The Plugin Store SHALL offer Update for a trusted active first-party registry package when a fresh official catalog from its signer offers a strictly newer SDK-compatible version and the package has no staged changes.

#### Scenario: Update without removal
- **WHEN** the owner chooses Update
- **THEN** the Store requests the displayed package version from its registry through the verified install path and indicates pending activation on success

#### Scenario: Unavailable or failed update
- **WHEN** an entry is stale, incompatible, built in, already staged or not newer
- **THEN** the Store offers no update action

#### Scenario: Verification failure
- **WHEN** the requested update fails verification
- **THEN** the current package remains installed and the Store reports the failure
