## ADDED Requirements

### Requirement: Manual ordinals carry the picked parent row

`fixMatch` and `fixMatchPreview` SHALL accept an optional `parentKey`, the key of the parent child
row the operator picked. The server SHALL refuse a `parentKey` given without a sequence or index,
longer than 255 bytes, or not a valid child key segment. The stored manual ordinal SHALL keep the
parent key, and scrapes SHALL substitute it for `{parent}` in item lookup templates, entity maps
and artwork maps. A template or map that names `{parent}` SHALL be skipped when no parent key is
stored.

#### Scenario: Track under a picked release

- **WHEN** the operator picks release `release-a` and then disc 2 track 5, and applies the match
- **THEN** the stored ordinal holds sequence 2, index 5 and parent key `release-a`, and the item
  lookup requests the URL built with `release-a` for `{parent}`

#### Scenario: Parent key without an ordinal

- **WHEN** a client sends `parentKey` with no sequence or index
- **THEN** the mutation is refused and nothing is stored

### Requirement: Grouped child rows

A child listing whose ItemsPath has a `[*].` marker SHALL list the rows of every group in order,
and a GroupSequence path SHALL give each row the sequence read from its group object. Child rows
SHALL accept `YYYY-MM` years as their year.

#### Scenario: Tracks grouped by disc

- **WHEN** a release lists discs, each with a disc number and tracks
- **THEN** the child picker shows every track, each with its disc number as the sequence
