## ADDED Requirements

### Requirement: BFKW v1 issuance has a recorded retirement date

The server SHALL write a BFKW v2 envelope for every pack request that advertises the exact v2
`wrapSuite` with a valid `hybridDevicePublicKey`. It SHALL write a BFKW v1 envelope only for a request
that does not advertise v2. BFKW v1 issuance SHALL end on `<DATE>`. After that date, a request
without the v2 capability SHALL fail admission instead of producing a v1 pack. Already-issued v1
packs SHALL remain readable and servable.

#### Scenario: Client advertises v2 before retirement

- **WHEN** an enrolled client names the v2 suite and supplies a matching hybrid recipient key
- **THEN** the server writes a BFKW v2 envelope and never a v1 envelope

#### Scenario: Legacy client before retirement

- **WHEN** an enrolled client without the v2 capability requests a pack before `<DATE>`
- **THEN** the server writes the legacy BFKW v1 envelope

#### Scenario: Legacy client after retirement

- **WHEN** an enrolled client without the v2 capability requests a pack after `<DATE>`
- **THEN** admission fails with a refusal naming the required v2 suite, and no v1 pack is written

#### Scenario: Existing v1 pack after retirement

- **WHEN** a client reads a BFKW v1 pack issued before `<DATE>`
- **THEN** strict v1 validation and unwrap behavior are unchanged
