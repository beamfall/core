## ADDED Requirements

### Requirement: Launch parity matrix integrity

The web app SHALL keep a launch parity matrix that lists every GCR-001-A launch task, LM-001
through LM-031, in order, each with a served `/web/` route. A closed row SHALL name at least one
Playwright test, an open row SHALL name the ticket that owns closing it, and every named test SHALL
exist in its spec under `e2e/` without a `skip` or `fixme` modifier. The web unit suite SHALL fail
when any of these rules is broken.

#### Scenario: A row's test is removed

- **WHEN** a Playwright test named by a matrix row is deleted, renamed or marked `test.skip`
- **THEN** the web unit suite fails and names the row and the test

#### Scenario: A launch task drops out

- **WHEN** a row is removed from the matrix
- **THEN** the web unit suite fails and names the missing LM id

### Requirement: Table Loading state is announced

While a shared table renders skeleton placeholder rows, it SHALL expose one `role="status"`
element carrying the localized loading string, and the placeholders SHALL stay hidden from
assistive technology and out of the focus order.

#### Scenario: A Manage table loads

- **WHEN** a Manage table renders `TableSkeletonRows`
- **THEN** a screen reader announces the localized "Loading..." status and no placeholder is focusable
