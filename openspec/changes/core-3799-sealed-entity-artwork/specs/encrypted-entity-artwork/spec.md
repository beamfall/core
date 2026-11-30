## ADDED Requirements

### Requirement: Sealed Library Entity artwork is removed at startup

At startup, before any Encrypted Library is unsealed, the server SHALL remove the shared-plane
artwork of every Entity that neither the shared catalog nor an open Encrypted Library plane holds,
so an Encrypted Library has no plaintext Entity artwork at rest while it is Sealed. The server SHALL
keep the artwork of every Entity in the shared catalog, including Entities of plaintext Libraries
and Entities shared with them.

#### Scenario: Sealed passphrase-mode Library encrypted before the purge existed

- **WHEN** a passphrase-mode Library's plane holds an Entity whose plaintext artwork was written
  before the Entity purge existed, and the server starts with the Library Sealed
- **THEN** that Entity's artwork directory is removed and the Library stays Sealed

#### Scenario: Shared Entities keep their artwork

- **WHEN** an Entity of the shared catalog is related to a plaintext Library or owned by one
- **THEN** the startup sweep keeps its artwork
