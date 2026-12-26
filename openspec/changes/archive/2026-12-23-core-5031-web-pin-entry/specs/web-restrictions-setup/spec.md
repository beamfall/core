## MODIFIED Requirements

### Requirement: A manager can set and change the Restrictions PIN

The Set PIN form SHALL take the new PIN twice, SHALL refuse two different values without calling
the server, and SHALL call `setRevealPin`. It SHALL clear both fields when the PIN is saved and
SHALL keep them when the save fails. On success it SHALL say the PIN was saved and reload the
session. Once the session is unlocked the page SHALL offer Change PIN with the same form and a link
to Console › Libraries.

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
