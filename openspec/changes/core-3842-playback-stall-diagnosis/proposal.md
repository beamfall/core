# CORE-3842: Playback stall diagnosis

## Why

When playback stalls, an operator sees only that a session is live. They cannot tell whether the
server was too slow to transcode, the host CPU was saturated, the upload path was full for a
remote viewer, the stream asked for more bitrate than the path carries, the server itself stalled,
or the cause was on the client. Every input to that judgement already exists on the server (the
held playback decision, delivered bitrate, the live encoder, the host sampler and the progress
reports), but nothing joins them over time.

## What changes

- A new pure Go package, `internal/stalldiag`, detects stall incidents from a timeline of progress
  reports and server samples, and ranks the likely causes with a confidence, the evidence behind
  each and the fixes an operator can try. It has no I/O and runs the same on synthetic timelines in
  tests.
- Clients may send `rebufferMS` with `reportPlayback`: the milliseconds spent rebuffering since the
  previous report. Such reports feed incidents directly. For a stream whose client never sends it,
  incidents are inferred from position reports that advance slower than wall time.
- A bounded in-memory recorder samples live sessions, the live encoder's speed and encoded lead,
  the host sampler's CPU and sent rate, and the server's own store latency. Sampling is
  configurable, can be turned off, and nothing leaves the server.
- Two admin-only Graph reads, `playbackStalls` and `playbackStallAnalysis`, return recent
  incidents and the analysis of one incident or of a session at a given time.
- A Console page (Monitor › Playback stalls) lists incidents and renders an analysis, in EN and fr-CA.

## Scope

This change covers the server, the wire and the embedded web Console page. Native clients that want
their rebuffer events counted directly send `rebufferMS` in their own follow-up work; until then
their sessions are covered by inference. Download-client traffic and other processes' network use
are not visible to the server and are not diagnosed.

The detection approach was informed by a review of an existing GPL-2.0 dashboard's design. No code
was copied; the algorithm, thresholds and vocabulary here are this change's own.
