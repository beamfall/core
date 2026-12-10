# Tune a Live Source as a server-proxied live HLS stream

Ticket: CORE-3775 (`queue:core:main`), the live tune seam of ADR-0244 D4.

## Why

Live Libraries now store a lineup and guide (CORE-3771, CORE-3773, CORE-3774), but a viewer cannot
watch a channel: playback reports every Live Source unavailable. Live TV needs a tune path that
keeps the origin private, shares one encode between viewers, and respects the tuner count the
provider declares.

## What Changes

- Playback info for a live Media tunes it: core resolves the locator through the Library's
  live-source plugin at tune time, opens the origin through the egress SSRF gate (a pinned origin
  refuses redirects), and pipes it into FFmpeg over stdin. The answer is an HLS stream on
  `/api/media/live/{token}/{rendition}/{file}` with a `media-live` stream token.
- One FFmpeg session per (Live Source, rendition) is shared by every viewer. The rendition is a
  remux only when the source is known H.264 and the client profile takes it; otherwise a transcode.
  Output is a rolling fMP4 window with no tee and no archive.
- A session stops 60 s after its last viewer's last request. A playlist request after that tunes
  again under the same limits.
- A new session is refused with the typed reason `live-tune-limit` (HTTP 429 on the stream route)
  when the Library already runs the provider's maximum concurrent tunes; joining a running session
  is always admitted. Running sessions hold a governor transcode lease.
- The origin URL and its headers never reach a client, a log line or an error string.
- Live plays record live-context engagement with no position and no duration, so they never
  create resume points or Continue Watching rows.
- No wire contract change: the stream reuses the existing playback info shape.

## Non-goals

- Plain-http and LAN origins (the egress gate is https and public only; CORE-3777).
- Codec probing of the origin, so remux is not chosen yet in practice.
- HLS-playlist origins; origins are MPEG-TS byte streams.
- Recording, timeshift and catch-up.
