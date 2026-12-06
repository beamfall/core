# Add a structured secret-bearing provider fetch capability

Ticket: CORE-249.

## Why

Owner-connected provider APIs sometimes require credentials in query fields. The public document
fetcher correctly rejects credential-shaped URLs, while passing a fully assembled credential URL
from a plugin would expose secrets to plugin diagnostics and weaken Core's SSRF boundary.

## What Changes

- Add an opaque, expiring and revocable host-issued capability bound to server, owner, plugin,
  Library, exact provider origin, secret epoch and closed request purposes.
- Let a plugin select only a declared purpose and bounded non-secret parameters. Core resolves
  opaque secret references and assembles the exact path and query inside the hardened transport.
- Pin requests to one vetted public origin, disable redirects and proxies, re-check resolved peers,
  and enforce cancellation, concurrency, rate, response-size, content-type and encoding limits.
- Return fixed, redacted failures and a receipt containing only a secret-keyed origin commitment,
  purpose, policy decision, byte count and bounded duration, with hard service/owner/origin
  admission ceilings across capabilities.

## Not in this change

- General private-network access. LAN providers remain blocked until CORE-247's peer-binding
  capability is production-ready and composed.
- A generic credential-bearing URL escape hatch or any relaxation of `CheckDocumentURL`.
- Activation of a particular provider plugin. Consumers remain dormant until they adopt this
  capability and receive independent review.

## Impact

- Files: a new leaf capability package, the hardened scrape transport, focused integration and
  adversarial tests, architecture declarations and security documentation.
- Compatibility: existing public fetch APIs and their credential-query refusal remain unchanged.
- Failure modes: missing, expired, revoked or stale capabilities/secrets fail before a request;
  redirects, peer-policy failures, unsupported response shapes and resource-limit breaches fail
  closed without returning upstream detail.
- Rollback: remove the new capability and transport seam; existing fetch paths are unaffected.
