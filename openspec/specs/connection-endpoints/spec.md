# connection-endpoints Specification

## Purpose

Define which connection routes Core tells a caller about, so a client on the relay never learns the
home network location, and which certificate the relay listener may present.

## Requirements

### Requirement: Relay listener discovery privacy

Core SHALL return only self-hosted-relay and hosted candidates in connectionEndpoints for requests received on the relay backend. It SHALL preserve provider order and the v1 envelope. Direct clients SHALL retain normal discovery, even if they send a relay-looking header.

#### Scenario: Mixed endpoints

- **WHEN** an authenticated relay caller refreshes endpoints including LAN, overlay, direct and relay routes
- **THEN** only relay candidates appear in the response

#### Scenario: No relay candidates

- **WHEN** no relay candidate is available to a relayed request
- **THEN** discovery returns an empty list without falling back to another path

### Requirement: Optional relay-only managed certificate

Core SHALL accept an optional certificate-only fullchain file for the relay listener, using its existing locally pinned private key. Core SHALL verify a valid trusted server chain, exactly the configured relay DNS name and the enrolled SPKI on every relay handshake. Direct, LAN and overlay TLS configuration SHALL remain independent.

#### Scenario: Renewal

- **WHEN** the agent atomically replaces the file with a valid renewed chain on the same key
- **THEN** a new relay handshake serves the renewed certificate without a restart

#### Scenario: Wrong identity

- **WHEN** a configured chain is unavailable, untrusted, expired, has extra names, names another key or receives the wrong SNI
- **THEN** the relay handshake fails without falling back to another certificate
