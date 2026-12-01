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

### Requirement: Synchronous builds join only an identical request

Two synchronous requests SHALL share one job only when they have the same Profile, target, Device,
device public key, selected versions and manifest shape.

#### Scenario: The same Device repeats a request while its job is building

- **WHEN** a Device repeats a synchronous request while the first one's job is still running
- **THEN** both responses carry the same pack and one pack is built
