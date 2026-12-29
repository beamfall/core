## ADDED Requirements

### Requirement: Read server-observed playback incidents through MCP

The stdio MCP server SHALL offer a read-only playback incident tool using the existing authorized diagnostics log source. The server SHALL record unexpected HLS artifact delivery failures with a fixed event name, transport, artifact stage and closed failure category. It SHALL omit client cancellations and SHALL exclude media identifiers, URLs, tokens, server paths and arbitrary error text from the incident event.

#### Scenario: A segment fails to produce

- **WHEN** an authorized playback request reaches HLS artifact delivery and the encoder fails
- **THEN** an operator with diagnostics access can read the event through MCP with the HLS stage and failure category

#### Scenario: A viewer seeks away

- **WHEN** the player cancels an artifact request while it is waiting
- **THEN** the server does not create a playback incident

#### Scenario: Diagnostics permission is missing

- **WHEN** the MCP tool's configured token lacks access to server diagnostics
- **THEN** the tool returns the existing authorization refusal

### Requirement: Accept opted-in iPhone playback diagnostics

The server SHALL accept a bounded, enumerated iPhone player failure report from an enrolled session only for a Media item that session recently negotiated and can still play. Each negotiation SHALL admit at most one report. The incident log SHALL expose the server-observed playback method and sanitized client error domain and code. It SHALL omit media and session identifiers.

#### Scenario: An opted-in player rejects a stream

- **WHEN** the enrolled iPhone reports a failure for a recently negotiated Media item
- **THEN** authorized MCP diagnostics show the client failure category and server-observed playback method

#### Scenario: The caller retries its diagnostic request

- **WHEN** the same recent playback negotiation already has a report
- **THEN** the server produces no duplicate event
