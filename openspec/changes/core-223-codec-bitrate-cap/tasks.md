## 1. Ladder contract

- [x] 1.1 Carry H.264 and HEVC bitrate ceilings in `ladderCaps` and signed HLS grants
- [x] 1.2 Filter known- and unknown-dimension live rungs by whole advertised peak
- [x] 1.3 Synthesize a cap-fitting single-rung floor under a sub-floor ceiling
- [x] 1.4 Fail closed before grant issuance when audio plus mux overhead leaves no positive video budget

## 2. Cached renditions

- [x] 2.1 Apply the matching codec capability's `MaxBitrate` to ready precomputed renditions
- [x] 2.2 Fall back to live HLS when a cached rendition exceeds the ceiling

## 3. Verification

- [x] 3.1 Cover H.264/HEVC just-under, at, and over cases plus independent codec ceilings
- [x] 3.2 Prove signed-grant reconstruction matches playback-info ladder filtering
- [x] 3.3 Cover H.264/AAC and HEVC/E-AC-3 cap-fitting floors and audio/mux-only refusal for known and unknown dimensions
- [ ] 3.4 Run focused playback tests, strict OpenSpec validation, and repository gates
- [ ] 3.5 Publish the additive grant fields only in the coordinated consumer-first client-core wire 3.19 batch
