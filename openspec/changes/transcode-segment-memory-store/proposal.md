# In-memory live transcode segment store

Tickets: CORE-4030 (`queue:core:main`)

## Why

Every live HLS transcode writes its media segments into the transcode scratch directory
(`<data dir>/transcode/session-*/<rung>/`) through the encderiv pre-publication sink, and keeps
every segment until the session ends: nothing removes segments behind the playhead. A two-hour
1080p session at about 8 Mbit/s writes roughly 7 GB to disk, a 4K session several times that.
The owner asked (2026-12-10) for live transcodes to run in memory so segments are not written to
disk.

## What changes

- New setting `--transcode-segment-store=auto|memory|disk` (`BEAMFALL_TRANSCODE_SEGMENT_STORE`),
  default `auto`, plus `--transcode-memory-max-bytes` (`BEAMFALL_TRANSCODE_MEMORY_MAX_BYTES`) for
  the global memory cap.
- `memory`: plaintext live sessions keep media segments in a bounded in-process store. The
  init segment and playlists stay on disk (small, rewritten in place). Encrypted sessions stay on
  disk.
- `auto`: memory when the host (or container cgroup) has enough available memory at startup, with
  the global cap derived from it; disk otherwise. The choice and cap are logged at startup.
- `disk`: today's behaviour, unchanged.
- Caps: a per-session cap and a global cap. An upload that would pass either cap is written to
  the disk scratch path instead, under the normal disk admission and budget. Each fallback is
  counted and logged; the server never grows memory past the caps.
- Eviction: memory-held segments more than a rewind window behind the newest requested segment
  are dropped. A request for a dropped segment restarts the encoder there, like any seek outside
  the encoded range. Sessions sharing one encoder do not evict.
- Teardown drops a session's memory segments with its scratch directory.

## Non-goals

- The precomputed rendition cache (ADR-0057, `precompute.go`) — owned elsewhere.
- Evicting disk-held segments behind the playhead (follow-up ticket).
- Holding init segments, playlists or encrypted session files in memory.

## ADR

Draft ADR-0249 "Live transcode segment store: in-process memory with disk fallback" in
`core-private/docs/adr-drafts/`.
