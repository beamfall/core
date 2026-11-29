# container-skip-offsets Specification

## Purpose

Lets a container (a podcast feed, an audiobook series) declare intro and outro offsets that playback skips for every item it holds, so listeners do not hear the same opening and closing on each episode.

## Requirements

### Requirement: Containers can skip the start and end of their items

A Profile SHALL be able to store, per container Entity, a number of seconds to skip at the start
and at the end of every item, and the web audio player SHALL apply them.

#### Scenario: A new item starts after the skip-first offset

- **WHEN** an item of the container starts at 0 or inside the skipped range
- **THEN** playback continues from the skip-first offset
- **AND** a resume position past the offset is left unchanged

#### Scenario: Reaching the skip-last offset ends the item

- **WHEN** the playhead reaches the item's duration minus the skip-last offset
- **THEN** the item ends as it does on natural completion and the queue advances

#### Scenario: Offsets longer than the item

- **WHEN** the two offsets together are at least as long as the item
- **THEN** both are ignored and the item plays whole

#### Scenario: Settings are per Profile

- **WHEN** one Profile stores offsets for a container
- **THEN** no other Profile can read or change them
