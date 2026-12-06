## ADDED Requirements

### Requirement: Provider requests use opaque host-issued capabilities

Core SHALL issue an unguessable capability bound to one server, owner, plugin, Library, exact
provider origin, secret epoch, expiry and a closed map of request purposes. A provider plugin SHALL
receive only a scoped client for that capability and SHALL NOT receive resolved secret values or a
credential-bearing URL.

#### Scenario: Plugin requests an allowed provider document

- **WHEN** the scoped client selects a declared purpose with bounded non-secret parameters
- **THEN** Core resolves the purpose's opaque secret references and performs the exact declared
  request without exposing the assembled URL or secrets to the plugin

#### Scenario: Capability context is stale or revoked

- **WHEN** a request uses a missing, expired, revoked or secret-epoch-mismatched capability
- **THEN** Core refuses it before resolving credentials or dialing the provider

### Requirement: Structured provider transport remains fail closed

Core SHALL validate the public provider origin before resolving secrets, assemble path and query
only inside the hardened transport, disable redirects and proxy inheritance, re-check the concrete
peer at dial time, and enforce exact origin, method, path, query-key, response-size, content-type,
content-encoding, timeout, cancellation, concurrency and rate constraints. The existing public
document fetcher SHALL continue to reject credential-shaped URLs.

#### Scenario: Provider redirects a credentialed request

- **WHEN** the provider returns any redirect response
- **THEN** Core SHALL refuse the response without sending credentials to the redirect destination

#### Scenario: Provider resolves to a private or changed peer

- **WHEN** the exact public hostname resolves to a non-public peer at dial time
- **THEN** Core SHALL refuse the connection before request bytes containing credentials are sent

#### Scenario: Provider response exceeds its schema

- **WHEN** status, content type, encoding, size or timing exceeds the declared purpose limits
- **THEN** Core SHALL return a fixed redacted error and no partial response

### Requirement: Provider fetch admission is globally bounded

Core SHALL enforce fixed service-wide, per-owner and per-origin concurrency ceilings across every
capability and purpose. Saturation SHALL fail before secret resolution. Every terminal path SHALL
release each acquired admission counter.

#### Scenario: Capabilities attempt to multiply outbound concurrency

- **WHEN** requests across capabilities saturate any service, owner or exact-origin ceiling
- **THEN** Core SHALL reject additional requests before secret resolution and admit them after the
  active requests release their counters

### Requirement: Secret resolution shares the request lifetime

Secret resolution and transport SHALL share one context bounded by caller cancellation,
capability revocation and expiry, and the declared schema timeout.

#### Scenario: Secret resolution outlives request authority

- **WHEN** the caller cancels, Core revokes or expires the capability, or the schema timeout elapses
  while secret resolution is blocked
- **THEN** Core SHALL cancel resolution, return a fixed redacted failure, perform no transport
  request and release every admission counter

### Requirement: Provider-fetch diagnostics are secret blind

Errors, logs, traces, receipts and JSON SHALL NOT expose the origin, path, assembled query,
credentials, headers or upstream body. A receipt MAY include only a stable origin commitment,
purpose, policy decision, byte count and bounded duration. An origin commitment SHALL be keyed by
fresh secret service entropy so enumerable provider hostnames do not create an offline equality
oracle and separate service constructions remain unlinkable.

#### Scenario: Upstream error contains submitted credentials

- **WHEN** a transport or upstream error embeds a request URL or credential
- **THEN** the plugin and operator-facing result contains only a typed, fixed failure class
