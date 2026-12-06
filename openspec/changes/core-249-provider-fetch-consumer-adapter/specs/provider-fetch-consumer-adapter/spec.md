## ADDED Requirements

### Requirement: Core adapts capabilities without projecting authority

Core SHALL adapt a scoped structured-provider capability to a client that accepts only an opaque
purpose and bounded non-secret parameters and returns only a complete document or a fixed error.
The adapter SHALL NOT project capability identity, binding, origin, URL, path, query, header,
schema, secret reference, resolved secret, transport request or receipt.

#### Scenario: Allowed provider document completes

- **WHEN** the capability service returns a complete document that reflects neither a resolved
  secret nor the bound provider origin, plus a valid matching receipt
- **THEN** the adapter returns the document bytes and no authority or receipt metadata

#### Scenario: Successful response reflects provider authority

- **WHEN** a 2xx response echoes a resolved secret or the exact provider origin, including JSON,
  bounded URL path/query or XML/HTML entity transformations such as an Xtream-compatible
  `server_info.url` or credential-bearing `direct_source`
- **THEN** Core rejects the whole response before bytes reach the plugin and returns only the fixed
  request failure

#### Scenario: Structured response uses a legal alternate envelope

- **WHEN** a JSON purpose returns a top-level escaped string, or an XML purpose returns an entity
  after a UTF-8 BOM
- **THEN** Core selects decoding from the host-declared media type, normalizes the BOM and applies
  the same authority-reflection rejection before returning bytes

#### Scenario: Large escaped response does not amplify scan work

- **WHEN** a bounded response contains a large non-matching escaped string
- **THEN** Core folds each body or decoded token once and uses bounded linear substring searches,
  without response-by-candidate-length rescanning

### Requirement: Core validates receipts at the composition boundary

Before returning document bytes, the adapter SHALL validate the internal receipt's origin
commitment encoding, exact requested purpose, allowed decision, exact byte count and bounded
duration. A transport or receipt failure SHALL return no bytes and one fixed secret-blind error.

#### Scenario: Receipt mismatches the request

- **WHEN** a receipt has a different purpose, decision, byte count, invalid commitment or invalid
  duration
- **THEN** the adapter discards the document and returns only the fixed adapter failure

### Requirement: Consumer adaptation preserves structured-fetch policy

The adapter SHALL delegate to the scoped capability client without reconstructing requests or
adding another transport. Secret resolution, exact-origin public egress, peer checks, no redirects
or proxy, response authority-reflection checks, content/byte/time/admission limits, expiry,
revocation and cancellation SHALL remain owned by the capability service and hardened transport.
Private and LAN peers SHALL remain denied.

#### Scenario: Capability or transport fails closed

- **WHEN** authority is empty, stale, expired or revoked, or transport violates redirect, peer,
  response, time, cancellation or admission policy
- **THEN** the adapter returns the fixed failure, no partial document, and performs no fallback
  request

### Requirement: Consumer adapter remains dormant

Core SHALL NOT compose the adapter into a product provider until owner mutation/configuration,
keyed source identity, bounded pagination, tagged SDK adoption and independent activation review
are complete.

#### Scenario: Server starts with the adapter code present

- **WHEN** no reviewed production composition is registered
- **THEN** no new provider request path is reachable from a client or background job
