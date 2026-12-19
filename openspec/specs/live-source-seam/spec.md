# live-source-seam Specification

## Purpose

Defines how Core stores provider-supplied live channels as Live Sources: file-less live Media with a rolling window of Schedule Slots, validated opaque locators, and departures routed through the trash (ADR-0244).

## Requirements

### Requirement: Lineup normalization

Core SHALL normalize a plugin-supplied lineup before storing it: each Live Source key SHALL be a
non-empty printable token of at most 128 bytes, keys SHALL be unique, the lineup SHALL hold at
most 5000 Live Sources, text fields SHALL be trimmed, and the result SHALL be ordered by display
number in natural order and then by title. A lineup that breaks a key or size rule SHALL be
refused as a whole.

#### Scenario: Natural number order

- **WHEN** a provider supplies Live Sources numbered "10", "2.1" and "2"
- **THEN** the normalized lineup orders them "2", "2.1", "10"

#### Scenario: Duplicate key

- **WHEN** two Live Sources in one lineup share a key
- **THEN** normalization refuses the lineup and names the duplicate key

### Requirement: Opaque locator

Each Live Source locator SHALL be a non-empty printable opaque handle of at most 1024 bytes that is
not an origin URL and carries no credential. A lineup with an invalid locator SHALL be refused as
a whole.

#### Scenario: Origin URL as locator

- **WHEN** a provider supplies a Live Source whose locator is an origin URL or carries a credential
- **THEN** normalization refuses the lineup and names that Live Source's key

### Requirement: Schedule window bounds

Core SHALL normalize Schedule Slots against a window of at most 14 days 6 hours: the rolling
window runs from 6 hours before now to 14 days after it. Slots with an end at or
before their start, slots for a Live Source missing from the lineup, and slots wholly outside the
window SHALL be dropped, and slots crossing a window edge SHALL be clipped to it. Each Live Source
SHALL hold at most 2000 slots in a window.

#### Scenario: Unknown Live Source

- **WHEN** a slot names a Live Source that is not in the lineup
- **THEN** the slot is dropped and counted as dropped

#### Scenario: Slot crossing the window start

- **WHEN** a slot starts before the window and ends inside it
- **THEN** the slot is kept with its start moved to the window start

### Requirement: Schedule overlap repair

Within one Live Source, a slot that starts before the previous slot ends SHALL truncate the
previous slot, and a slot that shares a start with the previous slot SHALL be dropped.

#### Scenario: Overlapping airings

- **WHEN** a Live Source has a slot from 20:00 to 21:00 and another from 20:30 to 21:30
- **THEN** the first slot ends at 20:30 and the second is kept

### Requirement: Now and next

Core SHALL return, for a Live Source and an instant, the slot airing at that instant (start at or
before it, end after it) and the first slot starting after it.

#### Scenario: Gap in the guide

- **WHEN** no slot covers the instant and a slot starts later
- **THEN** now is empty and next is that later slot

### Requirement: Live Source storage

Core SHALL store each Live Source as a file-less Media flagged live in its live Library, keyed by a
stable identifier derived from the Library and the Live Source key, together with its opaque
locator, display number, artwork address and concurrent-tune limit. Each ingest SHALL replace the
Library's lineup and Schedule Slots in one transaction, trash Live Sources that left the lineup,
and prune slots that ended before the rolling window.

#### Scenario: Live Source leaves the lineup

- **WHEN** an ingest omits a Live Source the previous ingest stored
- **THEN** its Media is trashed and its Schedule Slots are removed

### Requirement: Live Library isolation

Core SHALL refuse a live lineup in an Encrypted Library and SHALL refuse to encrypt a Library that
holds Live Sources. Reads of the lineup and its slots SHALL apply the caller's Library filter, and
lineup reads SHALL NOT return the locator.

#### Scenario: Encrypted Library refused

- **WHEN** a lineup is ingested into an Encrypted Library
- **THEN** core refuses it and stores nothing

#### Scenario: Hidden Library

- **WHEN** a caller whose filter hides a restricted live Library reads its lineup or slots
- **THEN** core answers as if the Library does not exist

### Requirement: Development channel continuity

Development builds with the Live TV fixture enabled SHALL serve stations 101–103 in the existing Live TV Dev library through normal viewer authorization. The guide and playout SHALL share one schedule, and only the development provider SHALL access the private playout socket.

#### Scenario: Existing development server is upgraded

- **WHEN** an operator replaces the development image and retains the catalog and playout service
- **THEN** the existing library, grants and station identities remain stable, guide refresh continues and all three stations can tune without a source patch

#### Scenario: Fresh development catalog

- **WHEN** development setup provisions the fixture for an existing owner
- **THEN** the owner receives one library and no other profile receives a new grant

#### Scenario: Library removed

- **WHEN** a development server starts after its owner removed the fixture
- **THEN** startup succeeds without recreating the removed library

#### Scenario: Regular distribution

- **WHEN** Core is built normally or for App Store distribution
- **THEN** its binary excludes the fixture provider, addresses and playout service
