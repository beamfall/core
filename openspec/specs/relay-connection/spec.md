# relay-connection Specification

## Purpose

How a server imports, uses and removes the connection a relay operator issues for it, and requests a
public certificate for its relay hostname, without exposing the relay secret or its identity key.

## Requirements

### Requirement: Import a relay connection
`beamfall relay connect` SHALL accept a version 1 relay connection as a file or on standard input, in
its JSON form or its one-line `beamfall-relay-1:` form. It SHALL refuse unknown fields, an invalid
endpoint, hostname or certificate authority, and a secret shorter than 32 bytes. It SHALL never print
the secret or accept it as a command-line argument.

#### Scenario: Working connection
- **WHEN** the server is stopped and the relay accepts the connection
- **THEN** the endpoint, hostname, certificate authority and secret are saved under
  `<DataDir>/secrets` in files with mode `0600`

#### Scenario: Relay does not accept the connection
- **WHEN** the relay cannot be reached or refuses the secret
- **THEN** the command fails with the reason and saves nothing

#### Scenario: Relay is not up yet
- **WHEN** the operator passes `--no-check`
- **THEN** the connection is saved without contacting the relay

#### Scenario: Server is running
- **WHEN** a server holds the data directory's lock
- **THEN** the command changes nothing and asks the operator to stop the server

#### Scenario: Wrong directory or user
- **WHEN** the data directory holds no Beamfall data, or the command runs as root on a data directory
  that belongs to another user
- **THEN** the command changes nothing and says so

#### Scenario: Another connection exists
- **WHEN** a different connection or a hand-written relay token is already in place
- **THEN** the command changes nothing unless the operator passes `--replace`

### Requirement: Use the saved connection
`serve` SHALL use the saved endpoint, hostname and certificate authority together when no relay
endpoint is configured by flag or environment. A configured endpoint SHALL take priority over the
whole saved connection.

#### Scenario: Saved connection only
- **WHEN** the server starts with a saved connection and no configured relay endpoint
- **THEN** it connects to the saved relay under the saved hostname

#### Scenario: Conflicting settings
- **WHEN** a relay public host that differs from the saved hostname, or a relay certificate authority,
  is configured without an endpoint
- **THEN** the server refuses to start and names the setting to remove

#### Scenario: Damaged connection
- **WHEN** the saved endpoint, hostname, certificate authority or secret is missing, cannot be read or
  is not valid
- **THEN** the server refuses to start and names the command that removes it

### Requirement: Remove the saved connection
`beamfall relay disconnect` SHALL remove the saved connection with its secret and certificate
authority while the server is stopped, including a damaged one. It SHALL leave a hand-written relay
token alone when no connection is saved.

#### Scenario: Disconnect
- **WHEN** the operator runs `beamfall relay disconnect`
- **THEN** the next start makes no relay connection

### Requirement: Request a relay certificate
`beamfall relay certificate-request` SHALL print a PEM certificate signing request whose only name is
the relay hostname, signed by the server's existing identity key. It SHALL NOT create, replace or
print that key.

#### Scenario: Issued certificate is usable
- **WHEN** a publicly trusted authority issues a certificate from the request
- **THEN** the certificate chain is accepted by `--relay-tls-bundle` for that hostname

#### Scenario: No identity yet
- **WHEN** the server has never started with this data directory
- **THEN** the command fails and creates nothing
