---
name: developer-api-documentation
description: Human and AI entry points for Beamfall Core's versioned developer API.
updated: 2026-12-25
---

# Developer API documentation

- Human reference: [`reference.md`](reference.md)
- Home-automation examples: [`home-automation.md`](home-automation.md)
- Request-tool integration: [`request-tools.md`](request-tools.md)
- Library Automation Contract: [`library-automation.md`](library-automation.md)
- Operator agents (private `/api/graphql`, token tiers, MCP): [`agents.md`](agents.md)
- LAN discovery and pairing (private client surface): [`lan-pairing.md`](lan-pairing.md)
- Live TV gating, visible live Libraries, lineup and guide pages (private client surface):
  [`live-pages.md`](live-pages.md)
- Offline Pack device key registration (private client surface): [`offline-packs.md`](offline-packs.md)
- Compact AI reference: [`llms.txt`](llms.txt)
- Full AI reference: [`llms-full.txt`](llms-full.txt)
- Machine contract: [`openapi.json`](openapi.json)

`openapi.json` is the `/v1` contract source. After changing it, run `script/gen-api-docs.sh` from
the repository root and commit the regenerated reference and LLM files. Do not hand-edit generated
outputs.

A running server serves the same `openapi.json` at `GET /api/docs/openapi.json` and a browsable
reference rendered from it at `GET /api/docs`, with no credential. The served bytes are this file,
embedded at build time (`openapi.go`), so the live document is the one the contract checks validate.

`/api/graphql` is a private, server-authoritative client surface, not a stable third-party
integration contract. It may change without the `/v1` compatibility window. Third-party tools must
use the documented `/v1` OpenAPI surface. Internal-client maintainers can start with
[`../architecture/ARCHITECTURE.md`](../architecture/ARCHITECTURE.md) and ADR-0040.

## Notification services

Generate a separate bearer for each application in a secret store. Use `bfn_` followed
by 32 random bytes encoded as 64 lowercase hexadecimal digits. Send it as an
`Authorization: Bearer …` header over HTTPS with `Content-Type: application/json`.

Request access with `POST /v1/notification-services`. Use destination IDs agreed
with the administrator. Omit `deviceID` to request all devices in the Profile.

```json
{"name":"Home automation","profileID":"profile-default","deviceID":"device-tv","eventType":"job.completed"}
```

Give the returned `id` to the administrator through a trusted channel. In Console,
open Access → API Keys, compare the full request ID and check the destination and
event type before approving. The displayed name is supplied by the applicant.
Pending requests expire after 24 hours. Approvals last up to 90 days.

After approval use the same bearer for `POST /v1/notifications`.

```json
{"title":"Job finished","body":"The export is ready.","eventType":"job.completed","idempotencyKey":"export-17","ttlSeconds":3600}
```

A 202 response returns the inbox ID. Retry unchanged content with the same key.
For 429, back off before retrying. A 403 means the grant or event type was refused.
Revoke published access from the same Console panel. Revocation cancels queued
push work. It cannot retract previously delivered alerts or erase inbox entries.
