## ADDED Requirements

### Requirement: Relay listener discovery privacy

Core SHALL return only self-hosted-relay and hosted candidates in connectionEndpoints for requests received on the relay backend. It SHALL preserve provider order and the v1 envelope. Direct clients SHALL retain normal discovery, even if they send a relay-looking header.

#### Scenario: Mixed endpoints

- **WHEN** an authenticated relay caller refreshes endpoints including LAN, overlay, direct and relay routes
- **THEN** only relay candidates appear in the response

#### Scenario: No relay candidates

- **WHEN** no relay candidate is available to a relayed request
- **THEN** discovery returns an empty list without falling back to another path
