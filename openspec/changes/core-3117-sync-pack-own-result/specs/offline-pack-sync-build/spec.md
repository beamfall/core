## ADDED Requirements

### Requirement: A synchronous Offline Pack response carries the pack its own job built

A `createOfflinePack` request without a `quality` SHALL return the pack built by the job it
queued or joined, identified by pack ID, and SHALL NOT return a pack built for another request.

#### Scenario: Two Devices request the same target at once

- **WHEN** two Devices of one Profile send overlapping synchronous requests for the same target
- **THEN** each receives a different pack, bound to its own Device and device key

#### Scenario: The request's job fails while another request's pack exists

- **WHEN** a synchronous request's job fails after another Device sealed a pack for that target
- **THEN** the request reports the failure and returns no pack

#### Scenario: The built pack is bound to another Device or key

- **WHEN** the pack a synchronous request's job built is not bound to the requesting Device and
  the device key the request named, or the Device's registered key when it named none
- **THEN** the request fails and returns no pack

### Requirement: Synchronous builds join only an identical request

Two synchronous requests SHALL share one job only when they have the same Profile, target, Device,
device public key, selected versions, manifest shape, Reveal state, Player binding generation,
Library and Media grants and certification ceilings.

#### Scenario: The same Device repeats a request while its job is building

- **WHEN** a Device repeats a synchronous request while the first one's job is still running
- **THEN** both responses carry the same pack and one pack is built

#### Scenario: A request follows an un-Reveal

- **WHEN** a Device sends a synchronous request after its Reveal ended, while a job it queued
  under Reveal for the same target is still building
- **THEN** the request queues its own job and does not receive the revealed build's pack
