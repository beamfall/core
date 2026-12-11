## ADDED Requirements

### Requirement: Console session controls stay out of a phone's first screen

At phone width the Console SHALL show each section's title in the top quarter of the viewport,
while the advanced-settings switch and the Lock Console button remain visible, one tap away, on
every section. The Console's unlocked status SHALL remain available to assistive technology.

#### Scenario: A section opened on a 390x844 phone

- **WHEN** an operator with an Admin Session opens a Console section at 390x844
- **THEN** the section title starts less than 211px from the top of the viewport
- **AND** the "Show advanced settings" switch and the "Lock Console" button are visible

#### Scenario: Screen reader on a phone

- **WHEN** a screen-reader user reads a Console section at phone width
- **THEN** the "Console unlocked" status is still exposed, and Lock Console is a named button
  reachable by keyboard

#### Scenario: Desktop rail

- **WHEN** the Console is shown at 768px or wider
- **THEN** the switch, the unlocked status line and Lock Console stay at the foot of the section rail
