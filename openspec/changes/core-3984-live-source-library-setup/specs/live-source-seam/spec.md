## ADDED Requirements

### Requirement: Live source settings are stored as a secret

`setLiveSourceConfig` SHALL require a manager with an open Admin Session and a visible Library
bound to an active plugin that declares `live-source`. It SHALL validate every field before
writing, replace the saved settings whole in the platform secret store under the Library's
live-source secret ref, and queue a guide refresh. Headers SHALL be written for the guide only
when the guide shares the playlist's origin.

#### Scenario: Saved and refreshed

- **WHEN** a manager with an open Admin Session saves a playlist and a guide address
- **THEN** the secret file is written with mode 0600 and a guide refresh is queued

#### Scenario: Invalid field

- **WHEN** a manager submits a header value containing a line break
- **THEN** the call fails naming the headers field and nothing is written

### Requirement: Live source values are never echoed

Only `http` and `https` addresses with a host and no user name or password SHALL be accepted.
Neither `setLiveSourceConfig` nor `liveSourceConfig` SHALL return a saved value, and no error
message or log line SHALL contain one. `liveSourceConfig` SHALL answer only whether settings
are saved.

#### Scenario: Token in the address

- **WHEN** a manager saves a playlist address carrying a token and an `Authorization` header
- **THEN** the response and the status read carry only the library ID and `configured: true`

#### Scenario: Credentials in the address

- **WHEN** a manager submits `https://user:pass@host/lineup.m3u`
- **THEN** the call fails without echoing the address
