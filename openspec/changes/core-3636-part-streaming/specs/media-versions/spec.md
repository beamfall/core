## ADDED Requirements

### Requirement: The direct route streams a Part by its selector

The direct byte route SHALL serve `/api/media/direct/{token}/parts/{selector}` as the bytes of the
Part the selector names, with Range support, after authorising the token exactly as for the primary
direct stream. It SHALL answer 404, serving no bytes, when the selector is unknown, malformed,
expired, signed for another Profile, or names another Media, another Version or a Part that is not
a live file of the granted Version.

#### Scenario: Later Part of a book

- **WHEN** a client appends `/parts/` and Part 3's selector to its direct stream URL
- **THEN** the route serves Part 3's bytes, and a Range request is answered with 206

#### Scenario: Cross-Media selector

- **WHEN** the selector was minted for another Media
- **THEN** the route answers 404 and serves no bytes

### Requirement: playbackInfo times each Part on one timeline

For a Version with more than one Part, each `parts[]` entry SHALL carry `durationSeconds`, the
Part's runtime in seconds rounded to the millisecond, and `startSeconds`, the sum of the earlier
Parts' durations, when those runtimes are known. A Part whose runtime is unknown SHALL carry
neither field, and every later Part SHALL omit `startSeconds`.

#### Scenario: Three-Part book

- **WHEN** the Parts run 1801.25, 1799.5 and 912.125 seconds
- **THEN** their `startSeconds` are 0, 1801.25 and 3600.75

#### Scenario: Unknown middle Part

- **WHEN** Part 2's runtime cannot be probed
- **THEN** Part 2 carries neither field and Part 3 carries `durationSeconds` but no `startSeconds`
