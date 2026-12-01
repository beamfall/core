## ADDED Requirements

### Requirement: Resumable backup upload sessions

The server SHALL let a Profile-bound `backup` scoped key open an upload session for one asset in a
Photo Backup Library it can see, declared by its SHA-256, size and content type, and SHALL return
the existing session with its committed offset when the same asset is declared again.

#### Scenario: Create

- **WHEN** a Profile-bound backup key declares a new asset
- **THEN** the server returns 201 with the upload ID, offset 0 and the chunk size limit

#### Scenario: Resume after losing the upload ID

- **WHEN** the same Profile declares the same SHA-256 and size again
- **THEN** the server returns 200 with the same upload ID and its committed offset

#### Scenario: Already backed up

- **WHEN** the declared asset is already Media in the Library
- **THEN** the server returns the session complete and deduplicated with its Media ID

#### Scenario: Wrong credentials

- **WHEN** a key without the backup scope, or a backup key not bound to a Profile, calls any
  upload session route
- **THEN** the server refuses it with 403 and reads or writes nothing

### Requirement: Chunks commit only in order and only after they are durable

The server SHALL accept a chunk only when it starts at the committed offset, carries a matching
`Upload-Chunk-SHA256` and is at most 64 MiB, and SHALL advance the committed offset only after the
chunk is written and synced. Resending an already committed range with the same hash SHALL succeed
without change.

#### Scenario: Interrupted and resumed

- **WHEN** a chunk is cut off mid-body or the server restarts during an upload
- **THEN** the session keeps the last committed offset, `GET` or `HEAD` reports it, and the client
  continues from there

#### Scenario: Out-of-order chunk

- **WHEN** a chunk starts past the committed offset or conflicts with committed bytes
- **THEN** the server returns 409 with `Upload-Offset` set to the committed offset

#### Scenario: Corrupt chunk

- **WHEN** a chunk's bytes do not match its `Upload-Chunk-SHA256`
- **THEN** the server returns 400 and the committed offset does not move

### Requirement: Finalize verifies the whole asset

The server SHALL finalize a session only when every declared byte is committed and the bytes match
the declared SHA-256, and SHALL then encrypt and register the asset through the backup ingest path.

#### Scenario: Hash mismatch

- **WHEN** the committed bytes do not match the declared SHA-256
- **THEN** the server returns 422, discards the session and its staged bytes, and registers nothing

#### Scenario: Missing bytes

- **WHEN** finalize is called before every byte is committed
- **THEN** the server returns 409 with the committed offset

#### Scenario: Finalize twice

- **WHEN** a complete session is finalized again
- **THEN** the server returns it unchanged

### Requirement: Upload sessions are bounded

The server SHALL expire a session 24 hours after its last accepted chunk and delete its staged
bytes, SHALL cap open sessions per Profile at 32, SHALL refuse a declared size over 64 GiB, and
SHALL count open sessions' declared sizes against the backup quota and disk headroom.

#### Scenario: Abandoned session

- **WHEN** a session sees no chunk for 24 hours
- **THEN** the sweep deletes it and its staged bytes, and its ID returns 404

#### Scenario: Over quota

- **WHEN** a new session would push committed plus reserved bytes past the Profile's quota
- **THEN** the server returns 507 and opens nothing

### Requirement: Staged backup bytes are encrypted at rest

The server SHALL encrypt every staged upload chunk, and the multipart backup route's scratch copy,
under the Library's media key with a fresh nonce per object and an identity bound to the session
and byte range, SHALL authenticate each staged object when it reassembles the asset, and SHALL
refuse to stage bytes when the Library key is unavailable.

#### Scenario: Staging directory holds no plaintext

- **WHEN** a client has uploaded some chunks of an asset, or finalize is sealing it
- **THEN** no file under the server's backup directory contains the uploaded plaintext bytes

#### Scenario: Library key sealed

- **WHEN** a chunk, finalize or multipart backup arrives while the Library key is sealed or not provisioned
- **THEN** the server returns 423, stages nothing, and leaves the committed offset unchanged

#### Scenario: Tampered staged chunk

- **WHEN** a staged chunk file is altered or swapped with another before finalize
- **THEN** authentication fails and finalize registers nothing
