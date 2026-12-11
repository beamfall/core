# Backup Capture/Upload v1

Core owns this contract for backup-capable native clients. Client kits vendor
`schema.json` and `fixtures.json` one way, then prove their background-transfer
queue honors ADR-0045 section 2.11 while uploading to `/v1/backups/media`.

The endpoint remains the server byte-ingest boundary. This artifact covers the
client capture loop around it: network preference, pause reasons, progress,
resumability, dedup no-op handling, and delete-from-phone gating after confirmed
byte-exact storage.

## Live Photo pairing (1.1.0)

ADR-0045 Amendment A.2.2 adds two optional multipart fields. `pairingKey` is an
opaque key the client shares between the halves of one Live Photo (the Apple
client sends the asset identifier); core compares it only for equality within
the upload's `libraryID`. `partRole` is empty for the still (and for any
ordinary upload) and `motion` for the companion clip, which needs a
`pairingKey`. Whichever half arrives first anchors the Media and the second
joins it as Part 0 or the motion Part, so both uploads answer with the same
`mediaID`. Each half still dedups by its own content fingerprint, a replayed
half changes nothing, and a half whose partner never arrives stays its own
Media until it is paired or deleted. Fixtures carry the fields as `pairing`.
