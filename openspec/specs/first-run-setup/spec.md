# first-run-setup Specification

## Purpose
First-run setup of a new server: atomic commit of the owner and settings, the setup token lifetime, and recovery after an interrupted setup.

## Requirements

### Requirement: Setup throttle is per source

The server SHALL throttle failed first-run setup attempts per request source only, with no lane
shared by all sources. Requests that carry no source address SHALL share one lane of their own.

#### Scenario: Wrong tokens from one source

- **WHEN** one source has presented enough wrong setup tokens to be throttled
- **THEN** a correct setup token presented from a different source completes setup without being
  throttled

### Requirement: First-run setup commits atomically

A successful first-run setup SHALL commit the owner Profile, its owner designation, the first
Manager Device and that Device's Session in one store transaction. A failure at any of those steps
SHALL leave none of them stored.

#### Scenario: Enrollment fails after the Profile is written

- **WHEN** the first Manager Device or its Session cannot be written during first-run setup
- **THEN** no new Profile, owner designation, Device or Session is stored, and the setup token
  stays valid for a retry in the same process

### Requirement: Setup token is issued until setup completes

At startup the server SHALL install a first-run setup token unless first-run setup is complete. Setup
SHALL count as complete only when an adult Profile exists and at least one Device has been
enrolled. Once complete, the server SHALL NOT install a setup token on any later start.

#### Scenario: Restart after a partial owner write

- **WHEN** the store holds an adult Profile but no Device, because an earlier setup stopped after
  writing the Profile, and the server starts
- **THEN** a setup token is installed and first-run setup can be completed through the normal setup
  route without editing the database

#### Scenario: Restart after successful setup

- **WHEN** first-run setup has succeeded and the server starts again
- **THEN** no setup token is installed and setup requests are refused

### Requirement: Setup recovery reuses the partial owner

When first-run setup completes on a store that holds Profiles but no Device, the server SHALL reuse
the designated owner Profile, or the oldest adult Profile when none is designated, as the owner
instead of creating another Profile. The store SHALL end with exactly one owner Profile, and the new
Manager Device's Session SHALL be bound to it.

#### Scenario: Setup after a partial owner write

- **WHEN** setup completes on a store holding an owner Profile and no Device
- **THEN** the store holds the same number of Profiles as before, that Profile is the only owner,
  and exactly one Device, with the Manager role, is enrolled for it

### Requirement: Setup status reports whether the token is needed

The setup status read SHALL report the token as required whenever first-run setup is pending, and SHALL NOT disclose the token. The pending web wizard SHALL show the token step and may prefill it from the operator's setup link.

#### Scenario: Wizard opened from the local network

- **WHEN** setup is pending and the wizard is opened from a local-network browser
- **THEN** the wizard asks for the setup token from the operator before setup can proceed

### Requirement: The printed setup address is reachable

When the server listens on every interface, its startup output SHALL name the setup address with
the machine's reachable local addresses, not only the loopback address.

#### Scenario: Wildcard bind

- **WHEN** the server listens on `0.0.0.0` and setup is pending
- **THEN** the startup output includes a setup address for each non-loopback local IPv4 address

### Requirement: Provider keys offered during setup

The first-run setup Plugins step SHALL list each provider key that an enabled plugin's scrapers
need and that is not yet configured, with an optional field for the owner to enter it.

#### Scenario: Owner enters a key

- **WHEN** the owner types a key for a listed provider and continues past the Plugins step
- **THEN** the wizard saves it with `setScraperCredential` for that AuthRef after activating plugins

#### Scenario: Owner skips the key

- **WHEN** the owner leaves every key field blank and continues
- **THEN** setup proceeds to the Library step without saving any credential

#### Scenario: Plugin disabled

- **WHEN** the owner switches off a plugin
- **THEN** the provider keys only that plugin needs are no longer listed

### Requirement: The first admin password can be chosen from the Console

When no admin password exists, an adult owner on a Manager device SHALL be able to choose the
first admin password through `verifyAdminSession` with `createFirst` set. The server SHALL store it
only if none exists and SHALL never replace an existing one. The attempt SHALL count on the admin
re-auth lane, be audited without the password, and fail with the generic admin-password error.

#### Scenario: No password yet

- **WHEN** the owner on a Manager device sends `verifyAdminSession` with a password and
  `createFirst` set, and no admin password exists
- **THEN** the password is stored, the Admin Session opens, and an `admin.password.set` entry is
  recorded

#### Scenario: Password already exists

- **WHEN** the same request arrives after a password exists
- **THEN** the stored password is unchanged and the request is checked as an ordinary unlock

#### Scenario: Not a Manager or not the owner

- **WHEN** a non-Manager device or a non-owner Profile sends the request with no password set
- **THEN** no password is stored and the generic admin-password error is returned

### Requirement: The Console offers the set-password step

The Console gate SHALL show a choose-and-confirm admin password form instead of the unlock prompt
when the setup state reports no admin password and the session is an adult Profile on a Manager
device. Otherwise it SHALL show the unlock prompt.

#### Scenario: No password set

- **WHEN** the owner opens the Console and the setup state reports no admin password
- **THEN** the gate asks for a new password and a confirmation, not the current password

### Requirement: A new admin password has a minimum length

The server SHALL refuse to set an admin password shorter than 8 characters (counted as Unicode code
points) on every path that sets one, with a message stating the minimum. Verification SHALL NOT apply
the minimum, so an existing shorter password keeps working until it is next changed.

#### Scenario: Short password at setup

- **WHEN** first-run setup submits a 7-character admin password
- **THEN** it is refused with `400` and a message that the password must be at least 8 characters

#### Scenario: Existing short password

- **WHEN** an owner whose stored password is shorter than 8 characters signs in with it
- **THEN** the sign-in succeeds

### Requirement: The setup wizard shows a refused folder beside the folder field

When creating the first Library is refused, the wizard SHALL show the server's reason next to the
folder field, keep the field editable, and let the owner correct the path and continue without
creating a second Library.

#### Scenario: Mistyped folder

- **WHEN** the owner submits a folder that does not exist
- **THEN** the reason is shown beside the field and a corrected path creates the Library

### Requirement: The wizard is consistent across a reload

The wizard SHALL show the same number of steps whether first-run setup is pending or resumed after a reload, and a reload SHALL return to the step in progress with the plugin and Library choices the server has saved.

#### Scenario: Reload after choosing plugins

- **WHEN** the owner switches a plugin off, continues, and reloads the page
- **THEN** the step count is unchanged and the plugin remains off

#### Scenario: Saved choices cannot be read after a reload

- **WHEN** the reloaded wizard cannot read the saved plugin choices
- **THEN** the Plugins step shows an error with a Retry control and cannot save until the saved choices have loaded

### Requirement: First-run startup output ends with one setup block

On first run the server SHALL print the setup address(es) as one block after the rest of startup
output, SHALL log a single summary line for migrations applied to a fresh data directory, and SHALL
NOT log an auth-refused warning for a first page load that presents no device credential.

#### Scenario: Fresh data directory

- **WHEN** the server starts on an empty data directory
- **THEN** one migrations summary line is logged and the setup block is the last startup output

#### Scenario: Anonymous page load

- **WHEN** a browser with no device credential loads the first page
- **THEN** no auth-refused warning is logged for the session renewal attempt

### Requirement: A resumed wizard can reopen a lapsed admin window

When a resumed setup wizard cannot read the saved plugin choices because no admin session is
active, the Plugins step SHALL ask for the admin password, reopen the admin session with it, and
then load the saved choices and continue.

#### Scenario: Correct admin password

- **WHEN** the saved choices are refused for want of an admin session and the owner enters the
  admin password
- **THEN** the admin session reopens, the saved choices load, and Continue saves them

#### Scenario: Wrong admin password

- **WHEN** the owner enters a password the server does not accept
- **THEN** the step says the admin password was not accepted, clears the field, and keeps the
  saved choices locked

### Requirement: A pending setup claim requires the one-time token

The server SHALL verify the one-time setup token for every first-run wizard claim from any network source. A missing or invalid token SHALL leave the owner, Manager Device, Session, and token unchanged. After setup completes, all further wizard claims SHALL be refused.

#### Scenario: Missing or invalid token during pending setup

- **WHEN** first-run setup is pending and the request arrives without the token or with an invalid token
- **THEN** the request is refused and the valid token remains available for the operator

#### Scenario: Successful claim consumes the token

- **WHEN** the pending setup request presents the valid token and setup commits successfully
- **THEN** the owner, first Manager Device, and Session are created and the setup token is consumed
