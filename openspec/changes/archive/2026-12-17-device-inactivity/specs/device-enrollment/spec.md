## ADDED Requirements
### Requirement: Device inactivity policy
The server SHALL allow administrators to turn automatic device revocation off (default) or choose 30, 90 or 180 days. Successful authentication refreshes activity. Unknown history gets a full grace period. Active playback is protected.
#### Scenario: Forgotten device
- **WHEN** a device reaches the configured inactivity interval without active playback
- **THEN** the server revokes and audits its credential without requiring an open Console and refuses renewal
#### Scenario: Policy disabled
- **WHEN** the administrator selects Off
- **THEN** no further devices expire through inactivity and previously revoked credentials remain revoked
