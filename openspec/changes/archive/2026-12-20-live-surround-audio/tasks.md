## 1. Server

- [x] 1.1 livetune: `remux-surround` and `h264-surround` renditions encode 5.1 E-AC-3
- [x] 1.2 playback: pick a surround rendition under the on-demand E-AC-3 rule, quirks included
- [x] 1.3 Go tests: rendition validity and FFmpeg settings; selection for E-AC-3, stereo-only,
      stereo-downstream and quirk-capped profiles
- [x] 1.4 io journey: both surround renditions package 6-channel E-AC-3 through real FFmpeg

## 2. Device check

- [ ] 2.1 On an Android TV with an AVR, a 5.1 live channel reports 5.1 at the receiver (CORE-0377)
