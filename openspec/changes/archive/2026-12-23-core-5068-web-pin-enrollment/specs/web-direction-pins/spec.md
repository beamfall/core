## MODIFIED Requirements

### Requirement: Web setup warns when a digit PIN cannot be entered on a TV remote

Web setup SHALL require at least six letters or digits for new Profile entry and
Restrictions PINs. Verification SHALL continue to accept existing shorter PINs.
In Digits mode, setup SHALL show a non-blocking warning for an otherwise valid PIN
containing a digit outside 2, 4, 6 and 8.

#### Scenario: Digits outside the TV keypad mapping

- **WHEN** the person enters `246820` in the new PIN field
- **THEN** setup warns that the PIN cannot be entered with a TV remote and permits saving
  after confirmation

#### Scenario: Digits within the TV keypad mapping

- **WHEN** the person enters `246824` in the new PIN field
- **THEN** setup shows no TV remote compatibility warning

#### Scenario: Short PIN at enrollment

- **WHEN** the person enters and confirms `2468` as a new PIN
- **THEN** setup prevents saving

#### Scenario: Short PIN at sign-in

- **WHEN** a person enters their previously enrolled `2468` to switch profiles
- **THEN** the client submits that PIN for verification
