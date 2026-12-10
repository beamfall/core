## ADDED Requirements

### Requirement: Operators choose whether the agent API is on

The server SHALL read an agent access setting from `BEAMFALL_AGENT_ACCESS` or `--agent-access`,
with values `off`, `diagnostics` and `agent`, defaulting to `off`, and SHALL refuse to start with
any other value. No GraphQL operation SHALL change it.

#### Scenario: Invalid setting

- **WHEN** the server starts with `BEAMFALL_AGENT_ACCESS=all`
- **THEN** it refuses to start, naming the allowed values

### Requirement: Agent access caps the token tiers that authenticate

A `cli` token SHALL always authenticate. A `diagnostics` token SHALL authenticate only when agent
access is `diagnostics` or `agent`, and an `agent` token only when it is `agent`. A refused token
SHALL get an error that names the setting and the value that would admit it.

#### Scenario: Diagnostics ceiling

- **WHEN** agent access is `diagnostics` and an `agent` token makes a request
- **THEN** the request is refused naming `BEAMFALL_AGENT_ACCESS=agent`

### Requirement: The agent fields exist only while agent access is on

While agent access is `off`, `agentCatalog` and `diagnosticsBundle` SHALL fail for every caller as
unknown fields.

#### Scenario: Agent fields while off

- **WHEN** an Admin Session queries `agentCatalog` with agent access `off`
- **THEN** the request fails with `unknown top-level field(s): agentCatalog`

### Requirement: Startup warns about tokens agent access refuses

At startup the server SHALL log a warning for each live (not revoked, not expired) token whose tier
agent access refuses, naming the token and the setting value that would admit it.

#### Scenario: Upgraded server with an agent token

- **WHEN** a server holding a live `agent` token starts without the setting
- **THEN** it logs a warning naming the token and `BEAMFALL_AGENT_ACCESS=agent`

### Requirement: Admin API tokens can expire

`beamfall token create` SHALL accept `--expires` as a duration (`720h`, `30d`) or a date
(`2027-03-01` or RFC 3339). An `agent` token SHALL need an expiry no more than 90 days ahead; other
tiers MAY omit it. A token SHALL fail verification at and after its expiry. `apiTokens` SHALL report
`expiresAt`, and `beamfall token list` SHALL print it or `never`. Tokens created before expiry
existed SHALL keep no expiry.

#### Scenario: Agent token without expiry

- **WHEN** the operator runs `beamfall token create --name probe --access agent`
- **THEN** the command fails saying `--expires` is required, and creates no token

#### Scenario: Expired token

- **WHEN** a token is used after its expiry
- **THEN** the request fails as with an unknown token

### Requirement: Token-authenticated admin operations are attributed

Each privileged-operation audit record for a request made with an admin API token SHALL carry the
token's id, name and tier alongside the operation, the outcome and the time, and SHALL never carry
the token secret.

#### Scenario: Agent token mutation

- **WHEN** an `agent` token named `ops-agent` calls `jobCancel`
- **THEN** the audit records for `graphql:jobcancel` name `ops-agent`, tier `agent` and the outcome,
  and no audit output contains the token

### Requirement: Builds can omit the agent API

A build with the `beamfall_noagent` or `beamfall_appstore` tag SHALL contain neither
`agentCatalog` nor `diagnosticsBundle`, SHALL accept only agent access `off`, and SHALL refuse
`diagnostics` and `agent` tokens.

#### Scenario: App Store build

- **WHEN** a `beamfall_appstore` build receives a query for `diagnosticsBundle`
- **THEN** the request fails as an unknown field

## MODIFIED Requirements

### Requirement: The GraphQL surface describes itself

The `agentCatalog` query SHALL list every top-level GraphQL field with its name, kind, whether it
requires an Admin Session, the token tiers this server admits that may run it, and its arguments,
derived from the dispatcher registries, with a short guide that states this server's agent access
and profile setting. An Admin Session and a `diagnostics` or `agent` token SHALL be able to read it;
while agent access is `diagnostics` or `agent`, a `cli` token SHALL get `admin session required`.

#### Scenario: Agent discovers what it may run

- **WHEN** a `diagnostics` token queries `agentCatalog` on a server with agent access `agent`
- **THEN** `jobs` is listed as a query requiring an Admin Session with tiers `diagnostics` and
  `agent`, and `createApiToken` is listed with no tiers

#### Scenario: CLI token asks for the catalog

- **WHEN** a `cli` token queries `agentCatalog` on a server with agent access `diagnostics`
- **THEN** the request fails with `admin session required`

### Requirement: Agents read runtime diagnostics

The `diagnosticsBundle` query SHALL require an Admin Session or a `diagnostics` or `agent` token,
and SHALL return the build, uptime, Go runtime and memory statistics and recent log lines under the
same filters, redacted as the log tail keeps them. It SHALL return a bounded text form of each
requested profile from `goroutine`, `heap`, `allocs`, `block`, `mutex` and `threadcreate` only when
`BEAMFALL_AGENT_ALLOW_PROFILES` is on (off by default); otherwise naming profiles SHALL fail.

#### Scenario: Goroutine dump

- **WHEN** profiles are allowed and an `agent` token queries
  `diagnosticsBundle(profiles: ["goroutine"])`
- **THEN** the response carries the goroutine stacks as text

#### Scenario: Profiles not allowed

- **WHEN** profiles are not allowed and a caller asks for profile `heap`
- **THEN** the request fails naming `BEAMFALL_AGENT_ALLOW_PROFILES`

#### Scenario: Unknown profile

- **WHEN** a caller asks for profile `cpu`
- **THEN** the request fails naming the allowed profiles
