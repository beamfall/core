## ADDED Requirements

### Requirement: Profiles can schedule Home Focus modes

The server SHALL store up to eight named modes per Profile. Each mode SHALL have a Home section order, a hidden section set, and an optional Listen or Watch destination. The server SHALL offer starting points based on audio and video Library media classes. The web client SHALL let the Profile edit modes and their weekly windows and switch modes from Home.

#### Scenario: A Profile schedules a mode overnight

- **WHEN** a window starts Monday at 22:00 and ends at 02:00
- **THEN** the mode applies from Monday at 22:00 inclusive until Tuesday at 02:00 exclusive in the requested IANA time zone
- **AND** the server uses its local zone when the request omits the time zone
- **AND** the Home response includes the active mode and the time of its next change

#### Scenario: Two windows overlap

- **WHEN** multiple windows match the client's local day and half-hour
- **THEN** the first matching window in saved order takes precedence
- **AND** ordinary Home applies outside all windows

#### Scenario: Local clocks change

- **WHEN** a time-zone transition skips or repeats local times
- **THEN** each actual instant is evaluated against its local wall-clock time and day

#### Scenario: A Profile switches manually

- **WHEN** the Profile manually picks a mode
- **THEN** that mode applies until the next scheduled window boundary or until cleared
- **AND** if no boundary exists the manual mode applies until cleared or the schedule changes
