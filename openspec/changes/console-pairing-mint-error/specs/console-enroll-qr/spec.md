## ADDED Requirements

### Requirement: Add a device reports a failed pairing-code mint

When minting a pairing code fails, Console "Add a device" SHALL show the localized
`couldNotMintPairingCode` message, SHALL NOT show a stale code, and SHALL leave the mint buttons
enabled.

#### Scenario: The server rejects the mint

- **WHEN** the owner clicks "Viewer code" and the server answers HTTP 500
- **THEN** the panel shows "Could not mint a pairing code." as an alert
- **AND** the mint buttons are enabled
