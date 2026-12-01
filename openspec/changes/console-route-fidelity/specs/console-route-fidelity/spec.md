## ADDED Requirements

### Requirement: Every Console route renders its own surface

Each Console destination SHALL render a purpose-specific component with its own heading. A
redirect alias SHALL target only the page that owns the same purpose. When a destination's
capability is unavailable, it SHALL render an honest unavailable state with a related action
instead of another feature's page.

#### Scenario: Layout & Navigation without an editor

- **WHEN** an operator opens `/console/layout`
- **THEN** the page is headed Layout & navigation, says the server cannot edit layouts yet, and
  offers Open profile access

#### Scenario: Back and forward keep route identity

- **WHEN** an operator goes back from Updates to Live Sessions and forward again
- **THEN** each step shows that route's own panel and heading

### Requirement: Admin Session expiry in the top bar

While the Console is unlocked, the top bar SHALL show the Admin Session's remaining time, updated
at each minute and each second in the last minute. At expiry the Console SHALL relock and the
remaining time SHALL leave the top bar, and no expiry timer SHALL remain after unmount.

#### Scenario: Near expiry

- **WHEN** less than a minute of the Admin Session remains
- **THEN** the chip counts seconds in the warning tone

#### Scenario: Expiry

- **WHEN** the expiry instant passes
- **THEN** the Console shows the expired lock state and the top bar shows no session time
