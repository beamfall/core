# web-pin-entry Specification

## Purpose

Make entering, setting and changing a PIN on the web work the same way everywhere, with clear errors and focus that stays where the person is typing.

## Requirements

### Requirement: PIN fields can be checked and explain a refusal in place

Every web field that takes a PIN or an encrypted Library's passphrase SHALL be masked by default and
SHALL offer a control that shows and hides the value. When an entered PIN is refused, the reason
SHALL be announced and linked to the field, the field SHALL be empty, and it SHALL take focus. This
SHALL hold when the refusal reloads the session.

#### Scenario: Wrong Restrictions PIN on the Restrictions page

- **WHEN** a person submits a wrong Restrictions PIN and the session reloads
- **THEN** the page shows the reason at the PIN field, which is empty and focused

#### Scenario: Wrong or throttled PIN when switching Profile

- **WHEN** the server refuses the entry PIN as wrong or throttled
- **THEN** the PIN prompt for that Profile is open with the reason inside it

#### Scenario: Show the PIN

- **WHEN** a person presses the Show control
- **THEN** the typed value is readable and the control offers to hide it

### Requirement: A new PIN reports a mismatch before it is submitted

A form that takes a new PIN twice SHALL say the values differ beside the confirmation once the
confirmation is at least as long as the PIN, and SHALL NOT call the server while they differ.

#### Scenario: Confirmation differs

- **WHEN** the confirmation reaches the length of a valid PIN and differs from it
- **THEN** the form says the PINs don't match without being submitted

### Requirement: Restrictions use one set of words

The web app SHALL name the page and its menu item Restrictions, the actions Unlock and Lock, and the
state Unlocked, in every supported language.

#### Scenario: Unlocked session

- **WHEN** a session shows restricted content
- **THEN** the state reads Unlocked and the action reads Lock
