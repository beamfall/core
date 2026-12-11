## ADDED Requirements

### Requirement: The rendition cache cleans itself

The server SHALL run a cleanup pass at start and on every `playback.precompute.evict` job that
evicts renditions whose Media is gone, whose source file is missing past a grace period or whose
fingerprint no longer matches, which a newer rendition of the same Media, fingerprint and rung
supersedes, or which were not served within the idle period, and SHALL delete their bytes and any
staging directory older than the staging age. A rendition served within the in-use grace SHALL
NOT be evicted.

#### Scenario: Superseded copy

- **WHEN** two ready renditions share Media, fingerprint and rung and neither was served in the
  last hour
- **THEN** the older one is evicted and its bytes are deleted

#### Scenario: Trashed Media

- **WHEN** a ready rendition's Media is in the trash
- **THEN** the pass evicts it unless it was served within the in-use grace

#### Scenario: Abandoned staging

- **WHEN** a staging directory is older than 24 hours
- **THEN** the pass removes it and leaves younger staging directories alone

### Requirement: Budget eviction ranks renditions by value

When ready renditions exceed the effective budget, the server SHALL evict renditions of finished
Media first, then renditions of Media no profile has in progress or next up, then the rest, and
within each class the least recently served first.

#### Scenario: In-progress Media is kept

- **WHEN** the cache is over budget and holds renditions of a watched Media, an untouched Media and
  an in-progress Media
- **THEN** the watched Media's rendition is evicted first and the in-progress one last

### Requirement: Watched Media drops its renditions

When a Media turns watched, a delayed background job SHALL drop its ready renditions and their
bytes, unless any Profile still has the Media in progress or next up. The job SHALL be idempotent,
and the hourly pass SHALL drop watched renditions as a backstop. Dropped renditions SHALL
regenerate only from an explicit trigger.

#### Scenario: Another Profile is part way through

- **WHEN** Profile A finishes a Media that Profile B has in progress
- **THEN** the job drops nothing, and once B finishes it the next drop removes the rendition

#### Scenario: The job runs twice

- **WHEN** the drop job runs again after the rendition was dropped
- **THEN** it evicts nothing and reports no bytes freed

#### Scenario: Next episode stays

- **WHEN** a Profile finishes an episode and the series' next episode is next up
- **THEN** the next episode's rendition is kept

### Requirement: The effective budget follows free disk space

The effective budget SHALL be the smaller of the configured budget and a quarter of the cache
volume's free plus cached bytes, unless the budget was set explicitly. When free space is under
5 GiB the effective budget SHALL shrink by the shortfall, explicit or not. The admission governor
SHALL refuse generations past the effective budget.

#### Scenario: Disk pressure

- **WHEN** the cache volume has 2 GiB free and the cache holds 10 GiB
- **THEN** the effective budget is 7 GiB and the next pass evicts down to it

### Requirement: Cache health is observable

`playbackRenditionCache` SHALL report the effective and configured budget, whether the budget is
explicit, lookup hits and misses, sweep count, total bytes freed, and the last sweep's time, bytes
freed, staging directories removed and evictions by reason.

#### Scenario: After a sweep

- **WHEN** a cleanup pass evicts one superseded rendition of 100 bytes
- **THEN** `lastSweepBytesFreed` is 100 and `lastSweepEvicted` lists `superseded` with count 1
