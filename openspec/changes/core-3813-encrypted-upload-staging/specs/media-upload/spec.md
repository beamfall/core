## ADDED Requirements

### Requirement: Encrypted Libraries hold no plaintext upload staging

Staged upload bytes are plaintext, so the system SHALL keep no upload session staged for an
Encrypted Library. Creating a session for an Encrypted Library SHALL be refused. When a Library
turns Encrypted, the system SHALL remove every session staged for it once the change commits, and
any later access to such a session SHALL remove its files and answer not found without writing a
chunk. The periodic upload sweep SHALL repeat the removal. Sessions for unencrypted Libraries are
unaffected.

#### Scenario: Library turns Encrypted during an upload

- **WHEN** an upload session holds staged bytes and its Library is then made Encrypted
- **THEN** the session's staged files are removed and no plaintext from it remains on disk
- **AND** a later status, append or commit for that session answers not found and writes nothing

#### Scenario: Interrupted removal

- **WHEN** a session's files for an Encrypted Library remain after the change (the process stopped
  or a removal failed)
- **THEN** the next periodic sweep, or the next access to the session, removes them

#### Scenario: Create in an Encrypted Library

- **WHEN** an admin opens an upload session for an Encrypted Library
- **THEN** the request is refused and nothing is staged
