# Stream every Part of a multi-file Version and time it on one timeline

Ticket: CORE-3636 (`queue:core:main`).

## Why

A multi-file audiobook is one Media whose files are the Parts of one Version. playbackInfo already
lists `parts[]` with an opaque selector per Part, but no byte route accepted a selector and no Part
carried a runtime, so every client could play only Part 1.

## What Changes

- The direct route accepts `/api/media/direct/{token}/parts/{selector}`. It authenticates the
  token exactly as the primary direct stream does (same grant, session scope, schedule, receiver
  and compat checks, same Sealed and Library visibility checks) and then serves the Part the
  selector names, with Range support. The selector must verify for the grant's Profile, be
  unexpired, and name the grant's Media and the Version the grant is bound to; otherwise the route
  answers 404. A Circle lease cannot fetch Parts, since it carries no Profile. A Part is opened
  from its Library root, so no directory on its path can be swapped for a link out of the Library,
  and its Content-Type comes from its own file (`.mka` is `audio/x-matroska`).
- Parts are delivered only in the case that can be proven safe: a direct-play decision in an
  unencrypted Library, with no selected subtitle track on a video item, where every Part's runtime
  is known and every later Part's own recorded stream inventory (never the primary's) passes the
  same direct-play policy as the primary, bitrate judged on the Part's fractional runtime and live
  size. The primary is judged again on its own runtime.
- Only then does the direct grant carry a signed `parts` flag, bound to the negotiated Version's
  primary file, and the Part route refuses any grant without both. Only then do `parts[]` entries
  carry `durationSeconds` (sub-second, rounded to the millisecond) and `startSeconds` (the sum of
  the earlier Parts' durations), and only then do the timeline `durationSeconds`, the direct
  stream token and the selectors run the summed runtime.
- In every other case (a Part that cannot be shown to direct-play, a transcode, an encrypted
  Library, a selected subtitle, an unknown runtime) playbackInfo answers exactly as before: the
  primary's timeline and token lifetime, `parts[]` listed without timing, and a grant the Part
  route refuses.
- Runtimes come from an on-demand probe of each Part, cached in memory per live file generation.
  Probes share one service-wide limit of four, and concurrent requests for the same file share one
  probe. A probe whose request ended, or whose file changed, publishes nothing: a live waiter
  probes again, and the canceled request treats the timing as unknown. A request that ends stops
  scheduling probes, cancels the ones it started and returns only after they exit, so the Library
  operation it holds outlives them. The catalog stores no per-file runtime (CORE-2025 only sums
  Part runtimes into the Media row), so probing at scan time would need a migration and is out of
  scope.
- One selector service instance mints selectors in playbackInfo and resolves them on the byte
  route. Access logs redact the selector segment like the token.

## Non-goals

- No server-side concatenation. Clients (web CORE-3011, Apple CORE-3637, Android CORE-3638) build
  one timeline from `startSeconds` and `durationSeconds`.
- No per-Part HLS transcode: a Version that needs transcoding still plays Part 1 only.
- No change to chapter Marker offsets or the stored Media runtime.
