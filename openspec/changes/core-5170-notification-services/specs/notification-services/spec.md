## ADDED Requirements

### Requirement: Server-approved notification services
Core SHALL accept a bounded service application for one Profile, optional enrolled Device and exact event type. Applicants SHALL present fresh random service credentials over a protected connection. Core SHALL store only the credential digest and return the request ID. Pending applications SHALL expire after 24 hours. Changes SHALL require a Manager admin session and CSRF protection. An approval SHALL expire after 90 days.

#### Scenario: Explicit approval
- **WHEN** a service registers and attempts to publish before administrator approval
- **THEN** Core refuses the publish and shows the pending request and ID to the administrator for out-of-band verification without credential material

#### Scenario: Revocation and denial
- **WHEN** an administrator revokes an approval or denies a pending request
- **THEN** Core refuses subsequent publishes and refuses approval of that closed request

### Requirement: Bounded external publishing
A service SHALL only publish informational notifications of its approved event type to its approved destination. Core SHALL require an idempotency key, recheck authority at insertion, enforce quotas, audit the operation, honor recipient delivery preferences and keep credentials and content out of operational logs. Service credentials SHALL grant no read, control or management access.

#### Scenario: Delivery and retries
- **WHEN** an approved service submits a valid notification twice with the same idempotency key
- **THEN** Core accepts a single inbox item and never treats the event as a playback command

#### Scenario: Out of bounds
- **WHEN** an applicant attempts to change its destination or event type, exceeds its send budget or presents an expired approval
- **THEN** Core refuses the publish without writing an inbox item
