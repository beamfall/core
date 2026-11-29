## 1. Core

- [x] 1.1 `ffmpeg.Probe.ExactDurationSeconds` keeps the unrounded runtime
- [x] 1.2 playbackInfo stamps `durationSeconds` and `startSeconds` on multi-Part `parts[]`, probing each Part once per file generation
- [x] 1.3 Direct route serves `/parts/{selector}` under the primary stream's grant; one shared selector service
- [x] 1.4 Access logs redact the selector segment
- [x] 1.5 Wire goldens regenerated; publishing the contract version is left to the landing owner
- [x] 1.6 Tests: 3-Part fixture streams Part 3 by selector with Range; cross-Media, other Version, absent Part, other Profile, expired, foreign-key and garbage selectors answer 404; unknown Part runtime stops later starts
- [x] 1.7 Review fixes: Parts opened from the Library root; one service-wide probe limit with shared in-flight probes; every Part judged for direct play before selectors are issued; multi-Part grants bind the primary file and the Part route requires it; timeline and token lifetime cover the summed Part runtimes; runtime cache keyed on the live file generation; Part Content-Type from its own file
- [x] 1.8 Tests: swapped book directory, unbound grant, last Part two hours in, unplayable later Part, replaced Part file, concurrent requests sharing probes under the limit, Part Content-Type
