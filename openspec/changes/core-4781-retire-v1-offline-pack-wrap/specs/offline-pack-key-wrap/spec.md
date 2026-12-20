## ADDED Requirements

### Requirement: BFKW v1 is issued only to clients that do not advertise v2

The server SHALL write a BFKW v2 envelope for every pack request that advertises the exact v2
`wrapSuite` with a valid `hybridDevicePublicKey`. It SHALL write a BFKW v1 envelope only for a
request that does not advertise v2.

#### Scenario: Client advertises v2

- **WHEN** an enrolled client names the v2 suite and supplies a matching hybrid recipient key
- **THEN** the server writes a BFKW v2 envelope and never a v1 envelope

#### Scenario: Legacy client before retirement

- **WHEN** an enrolled client without the v2 capability requests a pack from a Core release before
  the retirement release
- **THEN** the server writes the legacy BFKW v1 envelope

### Requirement: BFKW v1 issuance ends at a recorded retirement release

BFKW v1 issuance SHALL end with the second Core release after 1.0 (owner decision 2026-12-20:
"1.0 + two releases"). From that release on, a request without the v2 capability SHALL fail
admission instead of producing a v1 pack. Already-issued v1 packs SHALL remain readable and
servable.

#### Scenario: Legacy client after retirement

- **WHEN** an enrolled client without the v2 capability requests a pack from the retirement release
  or later
- **THEN** admission fails with a refusal naming the required v2 suite, and no v1 pack is written

#### Scenario: Existing v1 pack after retirement

- **WHEN** a client reads a BFKW v1 pack issued before the retirement release
- **THEN** strict v1 validation and unwrap behavior are unchanged
