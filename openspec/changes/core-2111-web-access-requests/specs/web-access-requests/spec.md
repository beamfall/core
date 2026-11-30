## ADDED Requirements

### Requirement: A managed Profile can ask for a Locked item

The web Viewer SHALL offer a managed Profile an "Ask a parent" action on a Locked item in place of
Play. It SHALL show a waiting state while the request is pending, a soft-denied state after a
denial with the action still available, and no action once requests for the item are withdrawn.

#### Scenario: Request submitted

- **WHEN** a managed Profile activates "Ask a parent" on a Locked item
- **THEN** one access request is sent and the item shows that it is waiting for a parent

#### Scenario: Soft denial

- **WHEN** the request was denied without suppression
- **THEN** the item shows it is not approved right now and the Profile may ask again

### Requirement: An adult can answer and revoke access requests in the Console

The Console Profiles access editor SHALL list a managed Profile's pending access requests with
Grant and Deny actions, and its active access exceptions with Revoke.

#### Scenario: Grant a request

- **WHEN** an adult chooses Grant on a pending request
- **THEN** the request is resolved as granted and leaves the pending list
