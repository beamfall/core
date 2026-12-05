- [x] Reject non-H.264 precompute requests in shared request/spec validation.
- [x] Cover rejection before direct and Library requests can enqueue work.
- [x] Verify the bounded staged fMP4 video sample entry before publication.
- [x] Preserve a prior Ready artifact when a replacement's codec mismatches.
- [x] Refuse duplicate tracks/sample entries and stale source, lease or Sealed
  restoration; cover public and encrypted paths.
- [x] Require a structurally valid H.264 VisualSampleEntry and `avcC` SPS/PPS.
- [x] Run focused and full playback package tests.
- [ ] Run strict OpenSpec validation (CLI unavailable in this checkout).
