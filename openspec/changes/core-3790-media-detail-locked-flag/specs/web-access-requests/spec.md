## ADDED Requirements

### Requirement: Media detail reports Locked and the caller's own request

The `media(id)` read SHALL carry `locked` for the caller using the same rule as browse cards, and
SHALL withhold credits and attribution for a Locked item. For a managed Profile it SHALL carry that
Profile's own latest access request for the item and no other Profile's.

#### Scenario: Direct link to a Locked item

- **WHEN** a managed Profile opens a Locked item by direct link
- **THEN** the page offers "Ask a parent" and no Play, Watch Together, Play On, Start over or Next

#### Scenario: Denied verdict on a fresh load

- **WHEN** the Profile's latest request was denied
- **THEN** the item shows it is not approved right now

#### Scenario: Adult keeps Play

- **WHEN** an adult opens a Locked item
- **THEN** Play stays available

### Requirement: A pending request settles without reload

While a request is pending the Viewer SHALL re-check it on window focus and on an interval, and
SHALL drop the Locked gate once the request is answered and a fresh read says the item is open.

#### Scenario: Answered while the page is open

- **WHEN** an adult grants the pending request while the item is open
- **THEN** the next focus or interval check lets the item play without a reload
