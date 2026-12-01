# Declare no in-band closed captions in HLS master playlists

Ticket: CORE-1959 (`queue:core:main`).

## Why

The HLS master playlist wrote `EXT-X-STREAM-INF` without a `CLOSED-CAPTIONS` attribute. Under the
HLS spec a missing attribute lets the player assume CEA-608/708 captions may be in the video, so
AVPlayer (tvOS, iOS, macOS) can list and auto-select a closed-caption option that does not exist,
next to the client's own subtitle overlay. Beamfall serves subtitles out of band.

## What Changes

- Every variant the server encodes, or that carries no video, declares `CLOSED-CAPTIONS=NONE`.
  This covers the live session ladder, audio-only rungs and precomputed (public and encrypted)
  renditions.
- A variant that copies the source video (`-c:v copy`) makes no claim: its bitstream keeps the
  source SEI, so the player decides.
- Re-encodes pass `-a53cc 0` to encoders known to take it (libx264, h264_videotoolbox) so A53
  caption side data from the source is not written into the output. Other hardware encoders are
  left unchanged, because an unknown option would fail the encode.
