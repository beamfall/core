# Adapt structured provider capabilities to the plugin client seam

Ticket: CORE-249. Builds on merged structured provider fetch capability PR #253.

## Why

The capability service intentionally keeps bearer identity, origin, schemas, secrets and transport
inside Core. A composition adapter is needed before a compiled plugin can consume a scoped client,
and that adapter must validate Core's redacted receipt rather than exposing it or weakening any
transport policy.

## What Changes

- Add a small Core adapter from `providerfetch.Client` to the provider-neutral document-client
  method shape proposed in plugin-sdk.
- Validate the internal receipt's purpose, decision, byte count, duration and keyed origin
  commitment before returning bytes; map every failure to one fixed secret-blind error.
- Reject successful bodies that reflect any resolved secret or the bound provider origin, including
  JSON escapes, bounded URL path/query encoding, XML/HTML entities and Xtream-compatible
  `server_info.url` values, before projecting bytes to a plugin. Select fallback decoding from the
  host-declared response media type, including top-level JSON strings and UTF-8-BOM XML.
- Add real synthetic-endpoint integration coverage for account, category, catalogue and XMLTV
  purposes plus empty/stale/revoked capability, redirect, private-peer, successful secret/origin
  reflection and transformation, leak, cancellation and resource-limit failures; keep the escaped
  response scan linear under the response cap.
- Keep the adapter uncomposed in production until owner configuration, keyed identity, pagination,
  tagged SDK adoption and independent activation review land.

## Non-goals

- Activating Live TV, compiling a new provider hook, issuing capabilities from unreviewed owner
  configuration, or changing the public document fetcher.
- LAN/private-network access, raw URLs, raw credentials, secret references or receipt projection.

## Impact

This adds a dormant composition primitive and tests. It preserves PR #253's exact egress,
redaction, admission and cancellation behavior and adds no reachable product surface.
