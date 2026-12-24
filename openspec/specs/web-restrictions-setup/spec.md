# web-restrictions-setup Specification

## Purpose
Lets managers set and change the Restrictions PIN and admins mark Libraries restricted from the web
app. Explains the setup steps and makes both controls discoverable through settings search.

## Requirements

### Requirement: Manage Restrictions explains setup when no PIN is set

When the session reports `revealPinSet: false`, Server › Restrictions and the Restrictions card in Profile settings SHALL explain the two setup
steps (set a PIN, then mark Libraries restricted in Server › Libraries) and SHALL offer a Set PIN
form instead of an unlock field. When the session reports `revealPinSet: true`, or does not report
it, they SHALL keep the unlock field.

#### Scenario: Fresh server

- **WHEN** a manager opens Profile settings and no Restrictions PIN is set
- **THEN** the Restrictions card shows the setup steps and a Set PIN form, and no unlock field

#### Scenario: Older server without the flag

- **WHEN** the session does not report `revealPinSet`
- **THEN** the Restrictions card shows the unlock field

### Requirement: A manager can set and change the Restrictions PIN

The Set PIN form SHALL take the new PIN twice, SHALL refuse two different values without calling
the server, and SHALL call `setRevealPin`. It SHALL clear both fields when the PIN is saved and
SHALL keep them when the save fails. On success it SHALL say the PIN was saved and reload the
session. Once the session is unlocked the page SHALL offer Change PIN with the same form and a link
to Server › Libraries.

#### Scenario: Mismatched confirmation

- **WHEN** the two PIN fields differ and the manager submits
- **THEN** the page says the PINs don't match and `setRevealPin` is not called

#### Scenario: PIN saved

- **WHEN** the manager submits matching PINs and the server accepts them
- **THEN** the fields are empty, the page says "PIN saved." and the session is reloaded

#### Scenario: Failed save

- **WHEN** the save fails
- **THEN** the page says the PIN was not saved and both fields keep their values

#### Scenario: Profile with no reveal path

- **WHEN** the server refuses because the profile has no reveal path
- **THEN** the page says this profile can't have a Restrictions PIN

### Requirement: An admin can mark a Library restricted from Console Libraries

Server › Libraries SHALL show a Restricted switch for each Library reflecting its `restricted`
value. The switch SHALL be disabled, with help pointing to Server › Restrictions, while the session
is not unlocked. Changing it SHALL call `setLibraryRestricted`, then refresh the Navigation Manifest
and reload the Library list; a refusal SHALL show fixed error copy.

#### Scenario: Locked session

- **WHEN** an admin opens Server › Libraries without unlocking
- **THEN** each Restricted switch is disabled and its help says to unlock first

#### Scenario: Restrict a Library

- **WHEN** an unlocked admin turns Restricted on for a Library
- **THEN** `setLibraryRestricted` is called with `true`, the manifest is refreshed and the Library
  then disappears for an unrevealed session until it is unlocked

### Requirement: Settings search finds both controls

`settingsIndex` SHALL list `console.restrictions.pin` on Server › Restrictions and
`console.libraries.restricted` on Server › Libraries.

#### Scenario: Search for the PIN

- **WHEN** a manager searches settings for the Restrictions PIN
- **THEN** the result opens Server › Restrictions at the PIN control
