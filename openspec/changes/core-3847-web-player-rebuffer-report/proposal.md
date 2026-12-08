# CORE-3847: Web player reports rebuffer time

## Why

CORE-3842 lets a client send `rebufferMS` with `reportPlayback`: the milliseconds it spent
rebuffering since its previous report. The server builds stall incidents from those reports. For
a client that never sends it, the server infers stalls from position progress instead, which is
slower to notice a stall and less accurate about its length. No first-party client sends it yet,
so every web session is still inferred.

## What changes

- The embedded web player measures the time it spends rebuffering during playback, from the media
  element's `waiting` event to the next `playing` or `canplay`.
- Buffering caused by a seek, time spent paused by the viewer and the buffering before a play's
  first frame are not counted.
- Every `reportPlayback` the web player sends carries `rebufferMS`, 0 included, so the server stops
  inferring stalls for web sessions.
- The counter is reset only by an accepted report. When a report fails, the time it carried is sent
  again with the next report.

## Scope

The embedded web player only (`internal/web/app`). Native clients send `rebufferMS` in their own
follow-up work. The server side and the wire argument are CORE-3842's.
