## ADDED Requirements

### Requirement: Area switch in the web shell header

The Core Web header SHALL offer the Viewer, Manage and Console areas the session can enter as one
navigation landmark, in that order, and SHALL mark the area of the current route with
`aria-current`. Manage SHALL be offered only to an enrolled Manager browser on the adult Profile,
and Console only to the adult Profile. When only the Viewer is available the switch SHALL NOT be
shown.

#### Scenario: Every area from every area

- **WHEN** a manager on the adult Profile is on any Viewer, Manage or Console route
- **THEN** the header offers links to all three areas, the current one marked, and each link
  opens its area without the person composing a URL

#### Scenario: Managed Profile

- **WHEN** a managed Profile is signed in
- **THEN** the header shows no area switch

### Requirement: Area switch on narrow screens

At phone width the area switch SHALL fold behind one button that names the current area and
reports its expanded state. Opening it SHALL list every offered area as a target at least 44 by
44 CSS pixels. Escape SHALL close it and return focus to the button; a press outside or choosing
an area SHALL close it. At 390 and 320 CSS pixels wide the header SHALL NOT overflow horizontally.

#### Scenario: Escape returns focus

- **WHEN** the area list is open on a phone and the person presses Escape
- **THEN** the list closes and focus is on the area button

#### Scenario: 320px phone

- **WHEN** the Manage area is shown 320 CSS pixels wide
- **THEN** the document does not scroll sideways and every area and Manage destination is
  reachable through its disclosure with a 44 by 44 target
