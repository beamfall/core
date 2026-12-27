## ADDED Requirements

### Requirement: Identify an older compatible iOS release

Core SHALL identify an update using verified release sequences for the same surface, enrollment role and distribution. It SHALL report the advisory reason `client-update-available` on a compatible iOS decision when a newer eligible release exists. It SHALL NOT trust the caller's version string or fetch update data externally.

#### Scenario: A newer release is available
- **WHEN** a verified iOS release connects and Core has a newer usable, non-revoked release for the same distribution and role
- **THEN** the recorded decision and handshake identify the available update and continue to allow normal use

#### Scenario: No evidence of a newer release
- **WHEN** only developer records, lower or equal sequences, invalid records or ineligible builds could suggest an update
- **THEN** no optional update reason is issued

#### Scenario: An existing decision needs a stronger explanation
- **WHEN** the client is refused, degraded or unauthenticated
- **THEN** the original decision and its reasons are unchanged
