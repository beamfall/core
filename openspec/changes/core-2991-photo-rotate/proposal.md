# Photos: non-destructive rotate

Ticket: CORE-2991 (`queue:core:main`). Builds on `core-0542-web-image-viewer` and the upright
derivatives of `image-previews`.

## Why

A photo whose camera got the orientation wrong, or that carries no orientation tag, shows sideways
everywhere: in grids, in the viewer and in the slideshow. The viewer's R key only turns the view
for the moment; nothing is kept. Rewriting the file is not acceptable: Beamfall never changes a
user's originals, and a rescan must not lose the fix.

## What changes

- **Storage.** A per-Media orientation override, a clockwise quarter turn (90, 180 or 270), in an
  append-only `media_rotation` table (catalog migration 0158, mirrored in the encrypted Library
  plane as 0024). Keyed by Media id, so a rescan of the same file keeps it; 0 clears it.
- **Derivatives.** The still pipeline applies the override after the file's EXIF orientation when
  it renders the preview and its width buckets. The derivative marker records the turn, so a
  changed override re-derives; an item with no override keeps its existing marker and is not
  re-rendered. The original file bytes are never touched.
- **Wire.** New mutation `setMediaRotation(mediaID: String!, rotation: Int!)` returning
  `MediaInfo`, gated like `editMediaMetadata` (session, manager device, adult Profile), reveal and
  Library filtered, refused for non-image Media and turns other than 0/90/180/270. It re-derives
  at once so the next poster request serves the turned image. `MediaInfo.rotation` is filled by
  `media(id)` for images. Wire goldens regenerated; no wire version published.
- **Web viewer.** On a manager device the Rotate control and R save the next quarter turn as the
  override, swap to the re-derived preview, and turn the original to match. A failed save puts the
  turn back and says so. Other devices keep the look-only turn.

## Impact

- `internal/store` (migrations, `media_rotation.go`), `internal/ffmpeg` (rotation filter),
  `internal/artwork` (derive with the override), `internal/graph` (mutation, `MediaInfo.rotation`).
- `internal/web/app` image viewer, its lib and strings in every shipped locale.
