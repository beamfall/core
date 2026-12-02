# offline-ownership-history Specification

## Purpose

Keep an owner's playback history consistent with deletion when reports arrive late from offline devices: a per-owner history token that deletion advances, an event ledger that makes each playback report count once, and rules that stop a late or resumed report from restoring deleted history.

## Requirements

### Requirement: History token per owner

Core SHALL keep one random history token per Profile owner ID in the events database. Every
deletion of an owner's history SHALL replace the token in the same events transaction that removes
the deleted history and records the deletion's operation ID as erased. A deletion resumed after
that transaction committed SHALL skip its events step.

#### Scenario: Every deletion scope replaces the token once

- **WHEN** an owner's history is deleted with scope `all`, scope `media:<id>`, or by the operator
- **THEN** the owner's history token is replaced exactly once by that deletion

#### Scenario: A resumed deletion does not remove a report written under the new token

- **WHEN** a full deletion's events step commits, a report naming the new token is applied, and the
  deletion resumes from its saved phase
- **THEN** the token is not replaced again and the report's history remains

### Requirement: Profile deletion tombstones the token

`DeleteProfile` SHALL tombstone the owner's token in the events database before its catalog
transaction deletes the Profile. A missing or tombstoned token SHALL match no expected token.

#### Scenario: A report for a deleted Profile is refused

- **WHEN** a Profile is deleted and a report names that owner's last token
- **THEN** the report is refused with reason `HISTORY_MISMATCH` and writes nothing

### Requirement: Reports name the token and an event ID

`reportPlayback` SHALL accept optional `eventID` and `expectedHistoryToken`, given together. Core
SHALL compare the token for the session's owner ID before any other check and again inside the
events transaction that writes history, and on a mismatch SHALL answer `HISTORY_MISMATCH` and write
nothing.

#### Scenario: Report and deletion in either order never record the older report

- **WHEN** a report naming token T and a deletion that replaces T commit in either order
- **THEN** history after both holds no event from that report

### Requirement: Report event ledger

In the events transaction that writes a report, core SHALL record its `eventID` in a ledger keyed by
owner ID and Device ID. An event ID already recorded SHALL answer `duplicate: true` and write
nothing.

#### Scenario: A report sent twice is applied once

- **WHEN** the same Device sends one report with the same `eventID` twice
- **THEN** the second answer is a duplicate and history holds one event from it

### Requirement: Late reports and permanent refusals

A report SHALL be applied by its own arguments whenever it arrives and count toward the same play.
Refusals of `reportPlayback` that a retry cannot change SHALL carry reason `REPORT_REJECTED`.

#### Scenario: A final report delivered a day late counts toward the same play

- **WHEN** a play's final report arrives a day after its earlier reports with the same playback ID
  and an event time within the play gap
- **THEN** play history shows one play dated by its event time

#### Scenario: Removed Media

- **WHEN** a report names Media that no longer exists
- **THEN** it is refused with reason `REPORT_REJECTED`, or `HISTORY_MISMATCH` when its token is
  also stale

### Requirement: Deletion names the token

`deleteMyEngagement` SHALL accept optional `expectedHistoryToken`, compared before the PIN check and
again in the transaction that replaces the token. The answer SHALL carry the new `historyToken`.

#### Scenario: A mismatched deletion counts no PIN attempt

- **WHEN** `deleteMyEngagement` names a stale token
- **THEN** it is refused with `HISTORY_MISMATCH`, deletes nothing and records no PIN attempt

### Requirement: Owner read and protocol 2

A query `offlineOwner` SHALL return the session's `ownerID` and `historyToken`. The device session
issue answer SHALL report `protocol: 2`.

#### Scenario: Issue answer at level 2

- **WHEN** a Device is issued a session through `POST /api/device/session`
- **THEN** the answer's `protocol` is `2`

### Requirement: Bounded ledger keyed by Device or session

The report ledger SHALL be keyed by owner and Device, or by owner and session when the session has
no Device. A guarded report with neither SHALL be refused with `REPORT_REJECTED`. Each guarded write
SHALL drop the owner's entries older than 180 days and keep at most 4096 entries per key. The
duplicate check SHALL run before that pruning, so a held entry is never evicted by its own retry.

#### Scenario: A retry at the cap is still a duplicate

- **WHEN** a key's ledger is full and its oldest held `eventID` is sent again
- **THEN** the report is a duplicate and the ledger stays at the cap

#### Scenario: Two Device-less sessions do not share entries

- **WHEN** two Profile sessions without a Device send the same `eventID`
- **THEN** both reports are applied, and a repeat on either session is a duplicate

#### Scenario: Old entries are pruned

- **WHEN** a guarded report is written after an owner's ledger entries pass the retention
- **THEN** those entries, under every key, are removed in the same transaction

### Requirement: Guarded reports are ordered by event time

A pruned event ID applies again, and event IDs are opaque, so core cannot tell a replay older than
the ledger horizon from a new event. A guarded report SHALL therefore carry `eventTimeMS` (refused
with `REPORT_REJECTED` when absent), and the position upsert SHALL order it by event time.

#### Scenario: A guarded report without eventTimeMS is refused

- **WHEN** a report names `eventID` and `expectedHistoryToken` but no `eventTimeMS`
- **THEN** it is refused with `REPORT_REJECTED` and writes nothing

#### Scenario: A replay past the horizon does not regress the position

- **WHEN** a guarded report whose `eventID` was pruned arrives with an `eventTimeMS` older than the
  stored position's
- **THEN** the stored position is unchanged

### Requirement: Every report path honours the tombstone

Every playback write, guarded or not, from Graph, `/v1`, a player-bound session or an import, SHALL
be refused once the Profile owner's token is tombstoned. A guarded report SHALL name the Profile's
own owner. Player-bound sessions and `PUT /v1/media/{mediaID}/progress` SHALL refuse `eventID` and
`expectedHistoryToken` rather than write the report unguarded.

#### Scenario: A legacy report after the tombstone

- **WHEN** a report without `eventID` arrives after Profile deletion tombstoned the owner's token
- **THEN** it writes nothing: Graph answers `REPORT_REJECTED`, `/v1` answers 409

#### Scenario: A guard on /v1

- **WHEN** a `/v1` progress report names `eventID` or `expectedHistoryToken`
- **THEN** it is refused with 400 and writes nothing
