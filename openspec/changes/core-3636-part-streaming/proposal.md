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
  answers 404. A Circle lease cannot fetch Parts, since it carries no Profile. A multi-Part grant
  binds the negotiated Version's primary file, and the Part route refuses a grant without that
  binding. A Part is opened from its Library root, so no directory on its path can be swapped for
  a link out of the Library, and its Content-Type comes from its own file.
- playbackInfo issues Part selectors only when every Part direct-plays for the client (codec,
  container, quirks and bitrate cap, each Part judged on its own file and runtime). Otherwise the
  Version plays as one file with no `parts[]`, as before.
- playbackInfo `parts[]` entries gain optional `durationSeconds` (sub-second, rounded to the
  millisecond) and `startSeconds` (the sum of the earlier Parts' durations). Runtimes come from an
  on-demand probe of each Part, cached in memory per live file generation. Probes share one
  service-wide limit of four, and concurrent requests for the same file share one probe. A Part
  whose runtime is unknown carries neither field and every later Part carries no `startSeconds`.
  Encrypted Libraries are not probed.
- The timeline `durationSeconds`, and with it the stream token and selector lifetime, covers the
  summed known Part runtimes.
- One selector service instance mints selectors in playbackInfo and resolves them on the byte
  route. Access logs redact the selector segment like the token.

## Non-goals

- No server-side concatenation. Clients (web CORE-3011, Apple CORE-3637, Android CORE-3638) build
  one timeline from `startSeconds` and `durationSeconds`.
- No per-Part HLS transcode: a Version that needs transcoding still plays Part 1 only.
- No change to chapter Marker offsets or the stored Media runtime.
