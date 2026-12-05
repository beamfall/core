## 1. Ladder contract

- [ ] 1.1 Carry H.264 and HEVC bitrate ceilings in `ladderCaps` and signed HLS grants
- [ ] 1.2 Filter known- and unknown-dimension live rungs by whole advertised peak
- [ ] 1.3 Preserve the single lowest-rung fallback under a sub-floor ceiling

## 2. Cached renditions

- [ ] 2.1 Apply the matching codec capability's `MaxBitrate` to ready precomputed renditions
- [ ] 2.2 Fall back to live HLS when a cached rendition exceeds the ceiling

## 3. Verification

- [ ] 3.1 Cover H.264/HEVC just-under, at, and over cases plus independent codec ceilings
- [ ] 3.2 Prove signed-grant reconstruction matches playback-info ladder filtering
- [ ] 3.3 Run focused playback tests, strict OpenSpec validation, and repository gates
