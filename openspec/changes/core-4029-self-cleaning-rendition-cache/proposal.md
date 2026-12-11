# Self-cleaning, value-ranked playback rendition cache

Ticket: CORE-4029 (`queue:core:main`).

## Why

The precomputed rendition cache (ADR-0057) only shrank when it went over its byte budget, and then
it evicted the least recently used rows. Nothing removed renditions whose Media was deleted, whose
source file changed, or which a newer generation superseded. On a real server the hourly composed
sweep rendered every audio Media, and each recipe or sidecar change minted a new rendition ID: 2,108
ready renditions (16.5 GiB) sat under a 20 GiB budget, 551 Media held three to five superseded
copies, and about 52 had ever been served. The fixed budget also ignored how full the cache volume
was.

## What Changes

- The hourly `playback.precompute.evict` job and server start run one cleanup pass. It marks
  evicted, and then deletes the bytes of, renditions whose Media is gone (trashed or deleted),
  whose source file is missing past a seven-day grace or whose fingerprint no longer matches the
  source, which a newer rendition of the same Media, fingerprint and rung supersedes, or which no
  one has served for 30 days. It also removes staging directories older than 24 hours.
- Once a Media is watched, its renditions are dropped (owner decision). When a Media turns watched
  the server queues a `playback.precompute.drop-watched` job, delayed ten minutes so the finishing
  play winds down, deduplicated per Media. The job drops the Media's renditions only if no Profile
  still has it in progress or next up, so one Profile finishing never pulls a rendition from another
  Profile part way through; a rendition served in the last five minutes is left to the hourly pass.
  The hourly pass drops watched Media too, as the backstop for a missed event. Rewatching or
  unmarking regenerates only from an explicit trigger; a series' next episode stays, because it is
  next up.
- A rendition served in the last hour is never evicted by the hourly pass, budget included, and an
  eviction loses to a concurrent serve (the catalog update checks the last-served time). Cleanup
  passes in one process run one at a time.
- A zero budget disables the cache, so the startup pass empties what an earlier run left. Free
  space is measured on the cache directory's own volume. Staging cleanup refuses a symlinked staging
  directory and treats a directory as stale only when nothing under it changed in 24 hours.
- Over budget, eviction ranks by value: renditions of finished Media first, then Media no profile
  has in progress or next up, then the rest; within a class the least recently served goes first.
- The effective budget is the smaller of the configured budget and a quarter of the cache volume's
  free plus cached space. When free space drops under 5 GiB the budget shrinks by the shortfall.
  An explicitly set budget flag or environment variable skips the quarter-of-disk share but still
  shrinks under disk pressure. The admission governor enforces the effective budget.
- The Library planner does not re-queue a rendition evicted in the last 30 days.
- `playbackRenditionCache` gains `configuredBudgetBytes`, `budgetExplicit`, `hits`, `misses`,
  `sweeps`, `totalBytesFreed`, `lastSweepAt`, `lastSweepBytesFreed`, `lastSweepStagingRemoved` and
  `lastSweepEvicted`; `budgetBytes` reports the effective budget. MCP reads them through the
  existing GraphQL tool.

## What does not change

- The cache stays disposable and rebuildable; evicted rows stay as tombstones so an explicit
  request regenerates them and nothing re-renders on its own.
- Generation stays explicit (ADR-0057 §2). No migration is added.
