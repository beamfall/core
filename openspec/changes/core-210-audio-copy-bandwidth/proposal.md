# Advertise the selected source rate for copied-video HLS

Ticket: CORE-210 (`queue:core:main`).

## Why

The audio-only transcode and container-remux paths copy the source video, but their HLS master and
playback-info response always advertise the 8.256 Mbit/s fallback used by the top H.264 encode
rung. A high-bitrate source can therefore be understated by an order of magnitude. Clients use
`BANDWIDTH` for selection and network admission, so the false value can produce avoidable stalls.

## What Changes

- When the selected file's duration and size make its bitrate known, the audio-copy rendition
  advertises at least that whole-file bitrate plus the existing audio/mux allowance. It never
  advertises less than the legacy fallback.
- Playback negotiation carries the resulting value in the signed HLS grant. The byte layer uses
  that signed value when it reconstructs the session and master playlist, so playback info and
  the served playlist agree and a client cannot raise or lower it.
- A legacy grant, or a source whose bitrate is unknown, retains the existing fallback.

## Non-goals

- Probing packet-level peak bitrate or changing the source video bytes.
- Changing encoded-video ladder rates, segment duration, or admission policy.

