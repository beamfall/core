## ADDED Requirements

### Requirement: Setting the Restrictions PIN needs an Admin Session

The server SHALL refuse `setRevealPin` without an Admin Session. When it does, the form SHALL say that the server owner can set the PIN after unlocking Server with the admin password, and SHALL keep both fields.

#### Scenario: No Admin Session

- **WHEN** a manager submits matching PINs in Profile settings without an Admin Session
- **THEN** no PIN is set, the page says who can set it, and both fields keep their values
