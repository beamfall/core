# Keep downloaded subtitles in a managed store when the media folder cannot take them

Ticket: CORE-3103 (`queue:core:main`), server part. Follows CORE-1690 and supersedes its
requirement that Encrypted and Custodial Libraries and read-only folders are refused; sealed Media
is still refused. When `core-1690-online-subtitle-search` is archived, that clause goes.

## Why

CORE-1690 writes a downloaded subtitle beside the media file and refuses read-only folders and
Encrypted and Custodial Libraries. Many media shares are mounted read-only, an Encrypted Library
must never gain a plaintext file beside its media, and a Custodial Library's folder is Beamfall's
own canonical copy. Those viewers could not add a subtitle at all.

## What Changes

- A managed subtitle store under the data directory, `<data-dir>/managed-subtitles/<library>/`,
  one directory per Library named by a hash of the Library ID, one member per download with a
  random 32-hex name and mode 0600. A member is opened only through an `os.Root` on the store.
- `POST /api/media/subtitle-download` still writes beside the media file first. When that folder
  refuses the write (permission denied or a read-only filesystem), after removing anything it
  wrote for other Versions, it stores the subtitle in the managed store instead. An Encrypted or
  Custodial Library always uses the managed store. The response gains `managed: true|false`, and a
  managed download's `file` is `managed/<name>`. With no managed store the old 409 stands.
- An Encrypted Library's member is sealed from memory with the Library's object cipher
  (`generated-asset` class, object ID `managed-subtitle/<name>`) and opened in memory to serve; no
  plaintext byte is written to disk. With no cipher wired the download answers 409. Its caption
  rows go to the Library's own encrypted catalog plane.
- Sidecar caption rows gain `managed_library_id` (catalog migration 0195, encrypted-library
  migration 0041). A managed row survives a rescan (the scan only replaces rows it found on disk)
  and reads back through the same subtitle ingest boundary as a scanned sidecar, so the track
  lists, plays, converts to WebVTT and takes a timing offset like any other.
- New `POST /api/media/subtitle-remove` `{mediaId, file}` under the same permission as search and
  download removes a managed subtitle: its rows for every Version, then the member once no row
  names it, and writes a `subtitle.remove` activity row. Scanned sidecars are not removable here
  (404); they are the folder owner's files.
- Subtitle search for an Encrypted Library sends only title-level metadata, never the file hash or
  size.
- Lifecycle: an Encrypted Library's unseal reconcile drops any managed member that is not
  ciphertext; its DEK rewrap rewraps managed members (they cannot be regenerated) instead of
  purging them; purging a Library removes its managed directory. The subtitle-offset prune job
  resolves managed rows inside the managed store.

## Non-goals

- Web UI for removal and the activity label for `subtitle.remove` (follow-up).
- Native client UI (CORE-3104).
- Moving managed subtitles when a plain Library is later made Encrypted (see design.md).
