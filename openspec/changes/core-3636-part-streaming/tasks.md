## 1. Core

- [x] 1.1 `ffmpeg.Probe.ExactDurationSeconds` keeps the unrounded runtime
- [x] 1.2 playbackInfo stamps `durationSeconds` and `startSeconds` on multi-Part `parts[]`, probing each Part once per file generation
- [x] 1.3 Direct route serves `/parts/{selector}` under the primary stream's grant; one shared selector service
- [x] 1.4 Access logs redact the selector segment
- [x] 1.5 Wire goldens regenerated; publishing the contract version is left to the landing owner
- [x] 1.6 Tests: 3-Part fixture streams Part 3 by selector with Range; cross-Media, other Version, absent Part, other Profile, expired, foreign-key and garbage selectors answer 404; unknown Part runtime stops later starts
- [x] 1.7 Review fixes: Parts opened from the Library root; one service-wide probe limit with shared in-flight probes; every Part judged for direct play before selectors are issued; multi-Part grants bind the primary file and the Part route requires it; timeline and token lifetime cover the summed Part runtimes; runtime cache keyed on the live file generation; Part Content-Type from its own file
- [x] 1.8 Tests: swapped book directory, unbound grant, last Part two hours in, unplayable later Part, replaced Part file, concurrent requests sharing probes under the limit, Part Content-Type
- [x] 1.9 Narrowed delivery: Parts only for an unencrypted Library, no selected subtitle on video, known runtimes and each later Part's own codec evidence passing the primary's direct-play policy with fractional bitrate; signed grant `parts` flag required by the Part route; summed timeline and lifetime only when Parts are delivered; retryable probe flights that wait for their own goroutines on cancel; `.mka` served as `audio/x-matroska`
- [x] 1.10 Tests: canceled leader retried by a live waiter, owned probes exited on return, fractional bitrate over the cap, grant without the `parts` flag, Part without its own inventory (audio and video), selected subtitle, transcode keeps the primary duration, encrypted Library, `.mka` type
- [x] 1.11 Round 3: every multi-Part grant binds the primary file, with the `parts` flag set only on delivery; primary-only timing and lifetime from the primary file's own runtime (the book runtime only bounds the lifetime when that is unknown), delivered timing from the probed Part sum; a Part replaced mid-probe ends every waiting request with the runtime unknown, while a canceled leader's waiters still retry
- [x] 1.12 Tests: fallback grant bound to the primary (404 once it goes missing), primary-only timeline and expiry against a summed Media runtime, unknown primary runtime in an encrypted Library, Part replaced under a shared probe, canceled-leader test synchronized on the waiter joining the flight
