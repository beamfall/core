## ADDED Requirements

### Requirement: A pending setup claim requires the one-time token

The server SHALL verify the one-time setup token for every first-run wizard claim from any network source. A missing or invalid token SHALL leave the owner, Manager Device, Session, and token unchanged. After setup completes, all further wizard claims SHALL be refused.

#### Scenario: Missing or invalid token during pending setup

- **WHEN** first-run setup is pending and the request arrives without the token or with an invalid token
- **THEN** the request is refused and the valid token remains available for the operator

#### Scenario: Successful claim consumes the token

- **WHEN** the pending setup request presents the valid token and setup commits successfully
- **THEN** the owner, first Manager Device, and Session are created and the setup token is consumed

## MODIFIED Requirements

### Requirement: Setup status reports whether the token is needed

The setup status read SHALL report the token as required whenever first-run setup is pending, and SHALL NOT disclose the token. The pending web wizard SHALL show the token step and may prefill it from the operator's setup link.

#### Scenario: Wizard opened from the local network

- **WHEN** setup is pending and the wizard is opened from a local-network browser
- **THEN** the wizard asks for the setup token from the operator before setup can proceed

### Requirement: The wizard is consistent across a reload

The wizard SHALL show the same number of steps whether first-run setup is pending or resumed after a reload, and a reload SHALL return to the step in progress with the plugin and Library choices the server has saved.

#### Scenario: Reload after choosing plugins

- **WHEN** the owner switches a plugin off, continues, and reloads the page
- **THEN** the step count is unchanged and the plugin remains off

#### Scenario: Saved choices cannot be read after a reload

- **WHEN** the reloaded wizard cannot read the saved plugin choices
- **THEN** the Plugins step shows an error with a Retry control and cannot save until the saved choices have loaded

## REMOVED Requirements

### Requirement: A local-network request may complete setup without the token

**Reason:** ADR-0265 requires proof of possession of the setup token for every wizard claim.
**Migration:** Use the one-time setup token from the server console to claim ownership.

### Requirement: A tokenless setup claim names a host that cannot be rebound

**Reason:** Every wizard claim requires the setup token.
**Migration:** Submit the setup token while using the existing supported setup transports.
