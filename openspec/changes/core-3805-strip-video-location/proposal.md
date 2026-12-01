# Strip location from Live Photo motion parts and photo-library videos

Ticket: follow-up to CORE-3805 (`core-3805-strip-photo-metadata`) and CORE-3806
(`core-3806-photoexport-strip-metadata`); the owner files its own ticket.

## Why

With `privacy.strip_photo_metadata` on, the direct byte route and the bulk photo export strip
location from photo stills, but a Live Photo's QuickTime motion part and the phone videos in a
photo Library still carry the position they were shot at: QuickTime `©xyz` user data,
`com.apple.quicktime.location.ISO6709` in `mdta` keys/ilst metadata, and `mebx` timed metadata
tracks that sample the location while recording.

## What Changes

- `photometa.Strip` recognises ISO BMFF / QuickTime (`.mov`, `.mp4`; not HEIF, not CR3) and blanks,
  in place and at the same size, the location and device metadata it finds: `©xyz`, `loci`, XMP,
  `©mak`/`©mod`/`©swr` atoms in `udta`/`meta`; the values of sensitive `mdta` keys (location,
  ISO6709, make, model, software, lens, serial) in `ilst`; and the sensitive items inside every
  sample of a `mebx` timed metadata track, located through `stsz`, `stsc` and `stco`/`co64`.
- In-place blanking rather than removing atoms: a removed atom moves every later byte, so moov
  before mdat would need every `stco`/`co64` entry rewritten (and `co64` promotion when offsets
  overflow), fragmented files `tfhd`/`trun`/`sidx` fixups. Blanking (atom retyped to `free`,
  payload zeroed; `data` values zeroed behind their kept header; mebx item values zeroed) moves
  nothing, so no table changes, the output length equals the input length, HTTP Range and
  Content-Length stay exact, and the view streams the original through `io.ReaderAt` without
  loading multi-GB files. Only moov and the mebx samples are read.
- Creation date, title and the still-image-time marker are kept.
- Fail closed as the image formats do: compressed `cmov`, atoms overrunning their parent or the file,
  a fragmented file whose metadata track carries location, `stz2` sample sizes and implausible
  tables are `ErrMalformed`, so the byte route answers 404 and the export fails.
- A Live Photo's motion part is an image-class Media part, so it is stripped wherever stills are.
- A video-class Media is stripped (byte route and export, files and manifest location fields) only
  when its Library is a photo Library: one whose plugin declares the image media class. Videos in
  other Libraries are untouched.
