# device-messaging Specification

## Purpose

Deliver a message or informational event to one enrolled device or an entire profile while preserving the selected audience across the inbox, live refresh and push retries.

## Requirements

### Requirement: Authorized messaging
Core SHALL accept messages and informational events from an enrolled device to its own profile or an eligible device on it. The sender identity SHALL come from the authenticated principal. A trusted service integration SHALL recheck its grant inside the write transaction. An event name SHALL never execute an action.

#### Scenario: Private delivery
- **WHEN** the sender selects one receiving device
- **THEN** other devices on the same profile cannot list, count, retrieve, mark read or subscribe to that message and receive no push for it

#### Scenario: Profile event
- **WHEN** the sender omits a device and supplies an event type
- **THEN** the profile inbox presents the event as inert content with the type in its reference

### Requirement: Durable delivery
Core SHALL atomically record eligible push work with the message, honor inbox and push choices, expire messages and deduplicate retries by source, recipient profile and idempotency key. Only the opaque ID and kind SHALL reach a provider.

#### Scenario: Transient failure
- **WHEN** a provider fails and Core restarts
- **THEN** the pending delivery can retry with bounded backoff only after checking current authorization and preferences

#### Scenario: Unsupported transport
- **WHEN** another platform is configured but the requested platform is unavailable
- **THEN** Core refuses registration for the unavailable platform
