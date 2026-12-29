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
