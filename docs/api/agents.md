# Operator agents

An AI agent can inspect and run a Beamfall server for its operator through the private
`/api/graphql` surface. This is not the `/v1/` developer contract: field shapes follow the server
release, and every credential below is operator authority.

## Turn it on

The agent API is off by default (CORE-4044). The server setting agent access decides which token
tiers authenticate:

| `BEAMFALL_AGENT_ACCESS` / `--agent-access` | Accepts |
|---|---|
| `off` (default) | `cli` tokens only; `agentCatalog` and `diagnosticsBundle` do not exist |
| `diagnostics` | `cli` and `diagnostics` tokens |
| `agent` | every tier |

It is configuration only; no GraphQL operation changes it. A refused token gets an error naming the
setting. At startup the server logs a warning for each live token the setting refuses, with the
value that would admit it. A server upgraded with existing diagnostics or agent tokens therefore
starts with them refused: set `BEAMFALL_AGENT_ACCESS=agent` (or `diagnostics`) and restart to keep
them working.

Builds with the `beamfall_noagent` or `beamfall_appstore` tag contain no agent API at all and accept
only `off`.

## Credentials

Mint a token on the host while the server is stopped. A token is shown once; keep it in a `0600`
file or a secret store.

```sh
beamfall token create --name my-agent --access agent --expires 30d
```

`--expires` takes a duration (`720h`, `30d`) or a date (`2027-03-01`, midnight UTC, or RFC 3339).
An agent token needs one, at most 90 days ahead; other tiers may omit it. A token stops working at
its expiry, and no expiry is accepted more than 10 years ahead. Tokens minted before expiry existed
have none; with agent access `agent`, the server warns at startup about each such agent token so
you can mint a replacement and revoke it.

| Tier | Runs |
|---|---|
| `cli` | the operator CLI fields: `scanLibrary`, `libraries`, `runJob`, `backup`, `apiTokens`, `revokeApiToken` |
| `diagnostics` | `cli`, plus every admin read and `jobCancel` / `jobRetry` |
| `agent` | every admin field except `createApiToken`, `createApiKey`, `registerImportSource` and `transferProfileOwner` |

No GraphQL operation creates an elevated token or changes a tier. `beamfall token list` shows each
token's tier and expiry; `beamfall token revoke` withdraws one. Every admin operation a token runs
is written to the privileged-operation audit log with the token's id, name and tier, the field and
the outcome; never the token itself. A token refused by the agent access setting is recorded the
same way, and its last-used time still updates, since its secret was presented.

## Discover

```graphql
query { agentCatalog { guide fields { name kind adminSession tokenTiers argumentsKnown arguments resultFields } } }
```

The catalog needs an Admin Session or a `diagnostics` or `agent` token. It lists every top-level field, whether it needs an Admin Session, the token tiers that may
run it, its arguments and its top-level result fields. It comes from the dispatcher registries, so it
matches what the server enforces. A refused field answers `admin session required`. Each
argument reads `name: kind`, with `optional` when the field runs without it; an empty list means the
field takes no arguments. A conformance test keeps the list in step with what the resolvers read.

## Debug

- `serverLogs(limit, contains, level, requestId)` reads the redacted in-memory log tail. Every
  response carries an `X-Beamfall-Request-Id` header; pass it as `requestId` to find that request's
  lines.
- `diagnosticsBundle(profiles: [...], limit, contains, level, requestId)` returns the version, build
  revision, uptime, goroutine count, memory statistics and filtered log lines. It returns the text
  form of the requested runtime profiles (`allocs`, `block`, `goroutine`, `heap`, `mutex`,
  `threadcreate`) only when the server sets `BEAMFALL_AGENT_ALLOW_PROFILES=true` (or
  `--agent-allow-profiles`); profiles can expose memory contents, so this is off by default. Each
  profile is capped at 256 KiB.
- `GET /health` and `GET /metrics` need no credential.

## MCP

`beamfall mcp` runs a Model Context Protocol server over stdio that proxies to a running server:

```sh
BEAMFALL_SERVER=http://127.0.0.1:2326 BEAMFALL_TOKEN="$(cat ~/.beamfall-agent-token)" beamfall mcp
```

It offers the tools `catalog`, `graphql`, `logs`, `bundle` and `health`, and never prints the token.
