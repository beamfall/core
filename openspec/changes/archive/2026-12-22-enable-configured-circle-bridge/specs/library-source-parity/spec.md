## ADDED Requirements
### Requirement: Explicit production bridge
The production web viewer SHALL enable linked and merged libraries only with an explicit opt-in and valid public peer configuration. An optional loopback guest SHALL forward only authorized requests to configured owners over mutual TLS. The browser SHALL receive no guest keys or owner session cookies.

#### Scenario: Default installation
- **WHEN** no bridge is configured or public configuration is invalid
- **THEN** the viewer uses the local library without peer requests

#### Scenario: Configured installation
- **WHEN** a configured user opens a linked or merged library
- **THEN** the same viewer runs through the guest with profile checks and the approved owner permissions

#### Scenario: Unauthorized request
- **WHEN** a caller presents an incorrect origin or inactive profile
- **THEN** the guest rejects the request before contacting the owner
