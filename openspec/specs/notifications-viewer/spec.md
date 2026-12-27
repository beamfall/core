# notifications-viewer Specification

## Purpose

Let viewers send messages and informational events to their devices and open private browser alerts in the authenticated inbox.

## Requirements

### Requirement: Send a device notification
The viewer SHALL offer an explicit choice of an eligible device or the active profile. It SHALL
send messages or inert typed events with an idempotency key and leave failed drafts available for retry.

#### Scenario: Retry a device event
- **WHEN** an event send fails and the user retries the same draft
- **THEN** both requests carry the same destination and idempotency key
- **AND** the event type only appears as text in the receiving inbox

### Requirement: Browser push visibility
The viewer SHALL offer browser push registration. The worker SHALL show content-free alerts for
supported kinds and open the authenticated inbox on a click.

#### Scenario: Private message
- **WHEN** the browser receives a supported type with a valid opaque event ID
- **THEN** the alert contains no title or body from the sender
