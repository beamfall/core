# Strip photo metadata

Ticket: CORE-3805 (`queue:core:main`).

## Why

The owner asked for "an option to automatically strip meta data from a photo". The CORE-3805 spike
found that the original bytes of a still served to any Profile with Library access carry the
camera's EXIF, XMP and IPTC fields unchanged: GPS position, camera make, model and serial number,
lens, software and the owner's name. A shared Library therefore discloses where every photo was
taken.

### Spike evidence: routes that served location metadata

| Route | Serves | Location metadata before this change |
|---|---|---|
| `GET /api/media/direct/{token}` (image-class Media, plain and Encrypted Library) | the original file | yes, every byte unchanged |
| `GET /api/media/direct/{token}/parts/{selector}` | an original Part | yes (stills have one Part) |
| `GET /api/media/artwork/{id}/poster?bucket=…` (`w400`, `w1920`, `original`) | FFmpeg derivatives | no: FFmpeg's JPEG/PNG encoder writes no EXIF, XMP or IPTC |
| `GET /api/media/assets/…` | Generated Assets (video only) | no |
| Photo export job (ADR-0045 §2.9 mode 2) | byte-exact originals plus a manifest with EXIF and Location | yes, by design: it is the Profile's own data export |
| Offline Pack content (`/api/pack/content/…`) | ciphertext copies of originals built at pack time | yes, if a still is packed |

## What Changes

- Server configuration gains `stripPhotoMetadata`, read and written through the admin-only
  `consoleConfig` / `setConsoleConfig` operations and stored under the configuration key
  `privacy.strip_photo_metadata`. It defaults to on: an absent key reads as true. No migration.
- When it is on, the direct byte route serves image-class Media with metadata removed on the fly.
  Files on disk are never modified. The served body is a seekable composition of file ranges and
  small rewritten pieces, so `Content-Length`, `Range` and `If-Range` stay exact.
  - JPEG: every APP1 (Exif, XMP, extended XMP), APP13 (Photoshop/IPTC), COM and other APPn
    segment is dropped except APP0 (JFIF), APP2 `ICC_PROFILE` and APP14 (Adobe colour
    transform). A non-default EXIF Orientation is re-emitted as a minimal Exif segment holding
    only that tag. Bytes after the primary image's EOI (MPF secondary images and gain maps, which
    carry their own EXIF) are dropped.
  - PNG: `eXIf`, `tEXt`, `zTXt`, `iTXt` and `tIME` chunks are dropped; `iCCP` and all other
    chunks are kept. A non-default orientation is re-emitted as a minimal `eXIf` in place.
  - WebP: `XMP ` is dropped and `EXIF` is replaced by a minimal orientation-only payload or
    dropped; `ICCP` is kept; the VP8X flags and RIFF size are fixed up.
  - HEIF/HEIC/AVIF: the payloads of `Exif` items and XMP (`mime` `application/rdf+xml`) items are
    overwritten with zeros in place, so no box offset changes. Orientation lives in `irot`/`imir`
    and the colour profile in `colr`, both untouched.
  - TIFF and TIFF-based RAW (`tif`, `tiff`, `dng`, `cr2`, `nef`, `nrw`, `arw`, `pef`, `srw`,
    `3fr`, `orf`, `rw2`): the GPS IFD is zeroed in place. Make and Model stay because RAW decoders
    need them.
  - GIF, BMP, CR3 and RAF are served unchanged: GIF and BMP carry no EXIF, and the CR3/RAF
    containers cannot be rewritten safely here. A follow-up covers them.
  - A recognised container that does not parse is refused (404) rather than served with its
    metadata.
- The Console Server settings page gains a "Strip photo metadata" switch.

## Non-goals

- The photo export job keeps exporting byte-exact originals and their EXIF/Location manifest: it
  is the requesting Profile's own export and its purpose is portability.
- Offline Pack members are built from originals at pack time and are ciphertext at serve time;
  stripping there is a follow-up ticket.
- No change to derivatives, which already carry no metadata.

## Failure modes

- A malformed recognised image is refused while the setting is on; turning the setting off
  serves it unchanged.
- Each stripped request reads the file once to find the primary image's end; large stills cost
  one sequential read per request.

## Acceptance evidence

- Table tests over synthetic JPEG, PNG, WebP, HEIF and TIFF files with GPS fields prove the GPS
  bytes are absent, orientation and ICC survive, and the output length equals the served
  `Content-Length`.
- A handler test proves `/api/media/direct` returns GPS bytes with the setting off and none with
  it on, including under a `Range` request.
- Graph and store tests prove the default is on and the admin write round-trips.

## Rollback

Turn the setting off in the Console, or revert the change. Nothing on disk changes either way.
