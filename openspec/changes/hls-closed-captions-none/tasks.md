# Tasks

- [x] Declare `CLOSED-CAPTIONS=NONE` on encoded and audio-only rungs in `masterPlaylist`.
- [x] Declare it in `PrecomputeMasterPlaylist`.
- [x] Drop A53 captions with `-a53cc 0` on libx264 and h264_videotoolbox re-encodes.
- [x] Tests: master playlist attribute per rung kind, precompute master, encoder arguments.
- [ ] tvOS simulator check that the subtitle menu lists no phantom CC entry (client proof).
