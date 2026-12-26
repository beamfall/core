## ADDED Requirements

### Requirement: Windows relay token file access

On Windows the carrier SHALL verify the opened regular file has a protected DACL with explicit full control only for the process user and Local System, owned by one of those principals. It SHALL read the secret from that same handle and refuse reparse points, indeterminate permissions and empty tokens before dialing.

#### Scenario: Private token

- **WHEN** the operator provides a nonempty NTFS token with the required owner and grants
- **THEN** the carrier can use its trimmed bytes to authenticate

#### Scenario: Unsafe or unavailable token

- **WHEN** the file grants another identity access, permissions cannot be verified, the file is a reparse point or the token is blank
- **THEN** the carrier refuses to dial without exposing the token or its path

#### Scenario: Core saves a connection on Windows

- **WHEN** Core stages a relay connection and commits its secret
- **THEN** the file is private from creation, the staged and saved token pass the same access checks as a dial, and Core refuses unsafe saved tokens
