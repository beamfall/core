## 1. Tune seam

- [x] 1.1 Store: Live Source tuning facts under the caller's filter; live plays excluded from resume
- [x] 1.2 Egress: open a resolved origin through the SSRF gate, pinned origins refuse redirects
- [x] 1.3 FFmpeg: live HLS packager reading stdin into a rolling fMP4 window
- [x] 1.4 `internal/livetune`: shared sessions, idle grace, tune limit, governor lease, cleanup
- [x] 1.5 Playback info tunes live Media; typed `live-tune-limit` refusal
- [x] 1.6 Stream route `/api/media/live/` with `media-live` tokens; app wiring and shutdown

## 2. Verification

- [x] 2.1 Unit tests with a fake provider, opener and encoder (sharing, limit, grace, origin secrecy)
- [x] 2.2 io_e2e journey: looping MPEG-TS origin, live playlist, shared second viewer, idle stop

## 3. Review fixes

- [x] 3.1 Live tune owns live Media ahead of the proxy passthrough, which stays unwired (D4: no tee)
- [x] 3.2 Live sessions and playback transcodes share the transcode cap, both directions
- [x] 3.3 The `media-live` grant binds the tuned rendition; the route refuses any other
- [x] 3.4 Attached-node authority is refused before a tune opens an origin
