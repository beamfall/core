## MODIFIED Requirements

### Requirement: Upload routes are admin-only

The server SHALL accept upload routes only from an admin session that sends the CSRF header, or,
on the routes a device upload grant covers, from the session the grant was minted for, and SHALL
refuse API tokens, API keys and integration bearers on every upload route.

#### Scenario: Not an admin

- **WHEN** a non-admin session without a valid upload grant, an API token or an API key calls an
  upload route
- **THEN** the server refuses it with 403 and writes nothing

#### Scenario: Grant on an uncovered route

- **WHEN** a request presents an upload grant on the cancel, proposal, target search or grant
  management routes
- **THEN** the server refuses it with 403

## ADDED Requirements

### Requirement: Device upload grants

An admin in an Admin Session SHALL be able to mint a device upload grant bound to its own session,
device and Profile, one Library and one folder prefix in that Library, with a lifetime of at most
90 days. The server SHALL return the token once and store only its hash. Grants SHALL be refused
for Encrypted and Custodial Libraries.

#### Scenario: Mint

- **WHEN** an admin mints a grant for a plain Library and a non-empty prefix
- **THEN** the server returns the grant and a token, and records a `media_upload_grant.create`
  activity entry

#### Scenario: Non-admin mint

- **WHEN** a session outside an Admin Session asks for a grant
- **THEN** the server refuses it with 403

#### Scenario: Custodial or Encrypted Library

- **WHEN** a grant is minted for, or used against, an Encrypted or Custodial Library
- **THEN** the server refuses it

### Requirement: Grant-scoped uploads

A request that presents a valid grant from its own session, device and Profile SHALL be able to
create, resume, read and commit upload sessions it staged under that grant without an Admin
Session. A commit SHALL land only in the grant's prefix folder, or a folder below it, and SHALL
keep both files on a name clash. Each staged session and each commit SHALL be recorded as a
`media_upload_grant.use` activity entry.

#### Scenario: Import past the admin window

- **WHEN** the Admin Session that minted a grant has lapsed and the device stages and commits an
  upload with the grant
- **THEN** the file is placed under the grant's prefix

#### Scenario: Outside the grant

- **WHEN** a grant request names another Library, a destination outside the prefix, a replace or
  fail conflict mode, or an upload session the grant did not stage
- **THEN** the server refuses that item and writes nothing

#### Scenario: Revoked or expired

- **WHEN** a request presents a revoked or expired grant, or one minted for another session
- **THEN** the server refuses it with 403

### Requirement: Grants are listable and revocable

An admin SHALL be able to list every grant with its Library, prefix, device, expiry, last use and
revocation, and SHALL be able to revoke any grant. Revocation SHALL take effect on the next request
and SHALL be recorded as a `media_upload_grant.revoke` activity entry.

#### Scenario: Revoke

- **WHEN** an admin revokes a grant
- **THEN** later requests presenting it are refused with 403
