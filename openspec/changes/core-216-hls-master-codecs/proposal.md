# Declare exact CODECS in the live HLS master for software H.264 rungs

## Ticket

CORE-216 (first step: software encoder path only)

## Why

The live master playlist declares only BANDWIDTH and RESOLUTION. Players choose variants better
and reject unplayable ones earlier when CODECS is present, but a wrong CODECS value makes a
player refuse a variant that would play. libx264 chooses its own profile and level, and each
hardware encoder chooses its own, so no exact value could be promised until the encode is pinned.

## What changes

- Pin the libx264 rendition to High profile; for renditions of 1080p or smaller, also pin level 4.2.
- Declare `CODECS="avc1.64002a,mp4a.40.2"` on an encoded H.264 rung of 1080p or smaller when the
  session's H.264 encoder is libx264 and its audio is AAC.
- Verify the value against the avcC box of a real libx264 init segment.

## What does not change

- No CODECS for hardware-encoded sessions, HEVC, copied video, audio-only, or source-size rungs.
  Covering hardware encoders needs the encoder threaded into the master and each path pinned.
- AVERAGE-BANDWIDTH and FRAME-RATE, and the precomputed-output master, are unchanged.
