# Harden the agent and diagnostics API on production servers

Ticket: CORE-4044 (`queue:core:main`).

## Why

Diagnostics and agent API tokens reach every Console read, job control and (for agent) almost every
admin mutation, and `diagnosticsBundle` can return heap and goroutine profiles. Every server
shipped with that surface switched on, even though most never use an agent, and an agent token
never expired. That is more attack surface than a production media server should carry by default.

## What changes

- A server setting, agent access (`BEAMFALL_AGENT_ACCESS` or `--agent-access`): `off` (default),
  `diagnostics` or `agent`. It caps which token tiers authenticate. With it `off`, the agent fields
  (`agentCatalog`, `diagnosticsBundle`) do not exist for anyone. `cli` tokens always work.
- `agentCatalog` becomes an admin read: an Admin Session, `diagnostics` or `agent` token. A `cli`
  token can no longer reach it.
- `beamfall token create --expires <duration|date>`. An agent token needs one, at most 90 days
  ahead; other tiers may omit it. Expired tokens fail verification. `apiTokens` and
  `token list` report the expiry. Migration `0166` adds `api_token.expires_at_ms`.
- The privileged-operation audit record now names the API token and its tier beside its id.
- `diagnosticsBundle` returns runtime profiles only when `BEAMFALL_AGENT_ALLOW_PROFILES=true`
  (or `--agent-allow-profiles`).
- Build tag `beamfall_noagent` (implied by `beamfall_appstore`) compiles the agent tiers and fields
  out.

## Upgrade

A server upgraded with live diagnostics or agent tokens starts with agent access `off`. Those
tokens are refused with a message that names the setting, and the server logs one warning per
refused token at startup with the exact setting to restore it. Existing tokens without an expiry
keep working once the setting allows their tier.

## Non-goals

- No API to change the setting; it is operator configuration only.
- No change to Admin Session access to `serverLogs`.
- The durable activity log keeps the token id only; the name and tier are in the audit record.

## Failure modes

- Operator forgets the setting after upgrade: agent tools fail with an error naming
  `BEAMFALL_AGENT_ACCESS`, and startup logged the same advice.
- Invalid setting value: the server refuses to start, naming the allowed values.

## Verification and rollback

Access-matrix, expiry, audit, profile-gate, config, startup-warning and build-tag tests. Rolling
back the code leaves the `expires_at_ms` column unread; tokens keep working.
