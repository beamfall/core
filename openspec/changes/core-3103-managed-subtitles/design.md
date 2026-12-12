# Design: managed subtitle store (CORE-3103)

## Where a download goes

| Library | Folder writable | Destination |
|---|---|---|
| plain | yes | beside the media file (CORE-1690, unchanged) |
| plain | no (EACCES/EPERM/EROFS) | managed store, plaintext, 0600 |
| Custodial | any | managed store, plaintext, 0600 |
| Encrypted | any | managed store, sealed under the Library key |

A Custodial Library's folder is the canonical copy Beamfall keeps for the user, so a download never
lands in it. Encrypted is checked first: an Encrypted Custodial Library is sealed.

## Security boundary (Encrypted Libraries)

- The provider response is held in memory, validated as SRT, sealed straight from memory through
  `EncryptObject` and the buffer is cleared. The only bytes written are ciphertext.
- Serving decrypts with `DecryptBytes` into memory and converts in memory; the managed serve path
  never touches the plaintext conversion cache.
- The ciphertext is bound to `{library, generated-asset, managed-subtitle/<name>}`, so a member
  copied to another Library or renamed does not open.
- Caption rows live on the Library's encrypted plane, so file names and languages of a sealed
  Library's subtitles are not in the global catalog. A sealed Library has no plane, so its
  download fails closed and the member is rolled back.
- Search withholds the OSHash and size of an Encrypted Library's file.
- Unseal reconcile removes any member that is not ciphertext; rewrap re-encrypts members under the
  new DEK and removes any plaintext member it finds; purge removes the directory.

## Removal path

`POST /api/media/subtitle-remove {mediaId, file: "managed/<name>"}`, Profile session, adult
Profile or manager device, Media visible and unsealed. It removes the managed rows on every Version
of the Media, writes `subtitle.remove` to the activity log (Media, Library, Profile, device), and
deletes the member once no row names it. A missing name answers 404. Every download writes
`subtitle.download` the same way, so each managed write and removal is audited.

## Known limits and follow-ups

- A plain Library made Encrypted later keeps its managed members as plaintext until its first
  unseal, which has the key. Unseal then seals each member in place (CORE-4480, the artwork seal
  path of CORE-3761): the write is atomic, so a crash leaves a member whole plaintext or whole
  ciphertext and the next unseal finishes it, and the reconcile that follows removes any member the
  seal did not cover, so no plaintext and sealed copy coexist after success. The rows stay in
  catalog.db and keep naming the sealed members; the sweep counts them. The sweep never deletes
  a member of a Library whose rows it cannot list.
- Deleting a Media cascades its managed rows away; the retention sweep and the Media purge remove
  the members no row names (CORE-4480). A Sealed Library is skipped until it unseals.
- Backups copy `<data-dir>/managed-subtitles` with its 0600 modes (CORE-4479).
- Web: a remove action and the activity label for `subtitle.remove`.
