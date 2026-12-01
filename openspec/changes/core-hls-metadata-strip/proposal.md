# Strip location and device metadata from FFmpeg-produced client media

Ticket: none filed yet (`queue:core:main`); a CORE ticket must be filed and named here before
landing.

## Why

Wire 3.15.0 and `internal/photometa` strip location and device metadata from photo and video bytes
served directly. Every byte stream FFmpeg produces for a client still copies the source's global
metadata by default: an HLS rendition (fMP4 `init.mp4`), a pipe transcode or rendition, an offline
pack download and a preview sample clip all carry the source's `location`, `location-eng`,
`com.apple.quicktime.location.ISO6709`, make, model and software tags, plus per-stream
`creation_time` and `vendor_id`. A client streaming a phone video therefore receives the GPS
position it was recorded at, whatever the direct route does.

## What Changes

- Every FFmpeg command whose output is sent to a client disables global metadata and chapter
  copying (`-map_metadata:g -1 -map_chapters -1`) and deletes the per-stream location, device and
  capture-time tags (`-metadata:s <key>=`). Per-stream `language`, `title` and `handler_name` are
  kept, so audio and subtitle track languages survive.
- Covered: file and loopback HLS (`hlsMuxArgs`, `segmentMuxBase`, which also serve composed
  pictures and Encrypted Library live encodes), pipe transcodes and pipe renditions, pipe and file
  preview sample clips, and offline pack downloads (pack presets carry `StripMetadata`).
- Not covered, on purpose: managed-file conversion (`convertProfiles`), which replaces the owner's
  own Library file, and still images (PNG, MJPEG), whose FFmpeg encoders write no source metadata.
- Stripping is unconditional. On `main` no strip policy exists; on the photometa branch
  `privacy.strip_photo_metadata` governs the direct original-bytes route only. A transcoded or
  segmented rendition is a server-made derivative: clients read metadata from the API, never from
  the rendition's container, so stripping it loses nothing.

## Non-goals

- Changing what the direct byte route serves (photometa owns that).
- Timed metadata tracks (`mebx`): no client-bound command maps data streams.

## Impact

- `internal/ffmpeg`: argument builders only. No wire contract change, no migration.
