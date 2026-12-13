## ADDED Requirements

### Requirement: A download the media folder cannot take goes to the managed store

When the media folder refuses the write, or the Library is Custodial or Encrypted, the server SHALL
store a downloaded subtitle in the managed subtitle store under the data directory, record it as a
managed sidecar caption row so the track is available at once, and report `managed: true`. It
SHALL leave nothing beside the media file.

#### Scenario: Read-only share

- **WHEN** a viewer downloads a subtitle for Media on a read-only folder
- **THEN** the download succeeds, the track is listed and plays, and no file is written beside the
  media

#### Scenario: Custodial Library

- **WHEN** a viewer downloads a subtitle for Media in a Custodial Library
- **THEN** the subtitle is stored in the managed store, not in the Library folder

### Requirement: An Encrypted Library's subtitle is never written in plaintext

For an Encrypted Library the server SHALL seal the subtitle from memory under the Library's key,
SHALL keep its caption rows on the Library's encrypted plane, SHALL serve it by decrypting in
memory, and SHALL refuse the download when no cipher is available. A search SHALL NOT send the
file hash or size.

#### Scenario: Stored member

- **WHEN** a viewer downloads a subtitle for Media in an Encrypted Library
- **THEN** the stored member is ciphertext bound to that Library and no plaintext copy exists on
  disk

#### Scenario: Row cannot be recorded

- **WHEN** the Library's encrypted plane is not available
- **THEN** the download fails and the sealed member is removed

### Requirement: A managed subtitle is removable and every change is audited

`POST /api/media/subtitle-remove` SHALL remove a managed subtitle's rows on every Version of the
Media and its stored member once no row names it, under the same permission as download. Every
managed download and removal SHALL write an activity row (`subtitle.download`,
`subtitle.remove`). A scanned sidecar SHALL NOT be removable through this route.

#### Scenario: Remove

- **WHEN** a permitted viewer removes `managed/<name>`
- **THEN** the track is no longer listed, the member is deleted and a `subtitle.remove` row names
  the Media

#### Scenario: Scanned sidecar

- **WHEN** the request names a file beside the media
- **THEN** the server answers 404 and the file is untouched
