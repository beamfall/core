## ADDED Requirements

### Requirement: Notifications for followed Subscriptions

The server SHALL support a default-off Profile opt-in and a separate default-off opt-in
for each followed Subscription. It SHALL record at most one notification for a Profile
when one poll catalogues multiple eligible new Media from the same Subscription. The
initial catalogue and existing Media SHALL be excluded.

#### Scenario: Multiple new entries arrive for an opted-in follower

- **GIVEN** the Profile and its follow both opt in and the Subscription has been polled
- **WHEN** one poll catalogues multiple new visible Media for that follower
- **THEN** the inbox contains a single event with the newest eligible Media as its destination
- **AND** each registered device can receive one push for that event
- **AND** a repeat poll of the same entries produces no additional event or push

#### Scenario: A preference or access policy suppresses delivery

- **GIVEN** either opt-in is off, the Subscription is no longer followed, or the Library is restricted
- **WHEN** the Subscription is polled
- **THEN** no notification is created for that Profile

#### Scenario: A poll falls inside quiet hours

- **GIVEN** the Profile has an active quiet-hours interval in its chosen time zone
- **WHEN** an eligible poll completes within the interval
- **THEN** the inbox event is available and push delivery is suppressed

### Requirement: Private notification resolution

A dispatched subscription notification SHALL carry only its kind and an opaque event ID.
The server SHALL resolve the ID only for the authenticated recipient and SHALL enforce
current visibility on the linked Media.

#### Scenario: A viewer opens a push from their browser

- **WHEN** the viewer opens the push and the authenticated session can resolve its event
- **THEN** the web client opens the Media detail route

#### Scenario: The notification belongs to a different Profile

- **WHEN** a different Profile requests the opaque event ID
- **THEN** the lookup returns no event
