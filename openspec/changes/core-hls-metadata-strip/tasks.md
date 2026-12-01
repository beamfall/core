## 1. FFmpeg arguments

- [x] 1.1 `clientMetadataStripArgs`: global and chapter copy off, per-stream location, device and capture-time tags deleted, language kept
- [x] 1.2 Apply to HLS mux tails, pipe transcode, pipe rendition, sample clips (file and pipe)
- [x] 1.3 `ConvertProfile.StripMetadata`, set on every offline pack preset and not on conversion presets
- [x] 1.4 Argument tests for every covered builder and the conversion exclusion
- [x] 1.5 FFmpeg-backed test: a GPS-tagged MOV through the HLS args keeps no location and keeps the audio language

## 2. Follow-ups (not in this change)

- [ ] 2.1 File the CORE ticket and name it in the proposal

## 3. Gate and archive

- [ ] 3.1 Gate on the landing head
- [ ] 3.2 `openspec archive core-hls-metadata-strip` after landing
