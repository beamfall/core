## ADDED Requirements

### Requirement: Fix Match can assign a track on a chosen parent row

Managers SHALL be able to supply a `parentKey` with a manual ordinal to Fix Match preview and apply.
The key SHALL be a row returned at the scraper's penultimate child level for the candidate, and the
last level listed under it SHALL contain a row with the supplied sequence or index. The parent key
SHALL persist with the ordinal and take part in every later lookup for the Media. After a
parent-keyed apply, the one-cardinality Media relations the scraper wrote SHALL be operator-locked.

#### Scenario: An operator assigns a track on one release

- **WHEN** the manager applies a candidate with a parent key and a sequence the parent's track list contains
- **THEN** the lookup substitutes the parent key and the ordinal
- **AND** the ordinal, including the parent key, persists and is exported
- **AND** the scraper's one-cardinality link for the Media is locked against rehydration

#### Scenario: A parent key is invalid

- **WHEN** the parent key is unknown for the candidate, its track list lacks the ordinal, or no sequence or index is supplied
- **THEN** the preview or apply is refused before any write

#### Scenario: A refresh keeps the chosen parent

- **WHEN** a Media with a stored parent key is identified again
- **THEN** the lookup uses the stored parent key
