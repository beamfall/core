## ADDED Requirements

### Requirement: Immutable Profile owner ID and retired Profile IDs

Each Profile SHALL carry a random, unique `owner_id` set at creation and never changed or assigned
to another Profile. Request `auth.Scope` resolution SHALL carry `OwnerID` alongside `ProfileID`.
Deleting a Profile SHALL record its ID in `retired_profile_id` in the same catalog transaction, and
Profile creation SHALL skip retired IDs the same way it skips live Profile IDs.

#### Scenario: Deleting a Profile retires its ID and a replacement gets a new owner ID

- **WHEN** a Profile named "Alex" is created, deleted, and another Profile named "Alex" is created
- **THEN** the second Profile receives a different Profile ID than the deleted Profile
- **AND** the second Profile receives a non-empty `owner_id` distinct from the deleted Profile's `owner_id`

#### Scenario: A request admitted before Profile deletion cannot reach a later Profile

- **WHEN** a request is admitted for Profile A, Profile A is deleted, and Profile B is later created
  with the same display name
- **THEN** Profile B has a different Profile ID and owner ID than Profile A
- **AND** a later issue request naming Profile A's deleted session is refused with
  `NO_DEVICE_SESSION`

### Requirement: Fixed-session issue route

Core SHALL expose `POST /api/device/session`, authenticated by `X-Beamfall-Device` and
`X-Beamfall-Device-Secret`, accepting optional `replaces` and `enter` (`profileID`, optional `pin`).
In one catalog transaction it SHALL replace the Device's enrolled sessions with a new Profile-fixed
session with Reveal locked, end replaced transcodes, and return `sessionID`, `sessionExpiresAt`,
`deviceID`, `deviceRole`, `profileID`, `ownerID`, and `protocol` (`1`).

#### Scenario: Recovery keeps the current Profile and issues a new fixed session

- **WHEN** an enrolled Device calls `POST /api/device/session` with neither `replaces` nor `enter`
- **THEN** the server deletes the prior session and returns a new fixed session ID on the same
  Profile with its `ownerID` and `protocol: 1`

#### Scenario: Device-keyed state survives issuing a new session

- **WHEN** a Device with a push token and PIN throttle history issues a new fixed session
- **THEN** the Device's secret, push token and PIN throttle history remain intact

### Requirement: Session issue guards and typed refusal reasons

`POST /api/device/session` SHALL refuse invalid secrets (`DEVICE_SECRET_INVALID`), revoked Devices
(`DEVICE_REVOKED`), Devices with no session, bound or not (`NO_DEVICE_SESSION`), and mismatched
`replaces` (`SESSION_REPLACED`) before checking any entry PIN or counting any PIN attempt. `enter`
SHALL require `replaces`, reserve an attempt on the `switchProfile` entry-PIN lane atomically, and
emit typed reasons for PIN refusals and unavailable target Profiles.

#### Scenario: Replaces mismatch refuses before PIN verification

- **WHEN** a Device calls `POST /api/device/session` with a stale `replaces` and an `enter` target
  whose adult Profile has an entry PIN and a wrong PIN is supplied
- **THEN** the server responds with HTTP 409 and reason `SESSION_REPLACED`
- **AND** no entry-PIN attempt is recorded against the Profile's throttle lane

#### Scenario: Parallel wrong PINs cannot exceed the attempt budget

- **WHEN** a Device sends more parallel `enter` requests with a wrong PIN than the lane's free
  attempts
- **THEN** only the free attempts reach the PIN check and the rest answer `PROFILE_PIN_THROTTLED`
- **AND** a stale `replaces` sent while the lane is locked still answers `SESSION_REPLACED`

#### Scenario: Parallel secret guesses cannot exceed the source budget

- **WHEN** one source address sends more parallel issue requests with a wrong Device secret than
  the source lane's free attempts
- **THEN** only the free attempts answer `DEVICE_SECRET_INVALID` and the rest answer `THROTTLED`

#### Scenario: A body that is not a JSON object is refused

- **WHEN** a Device sends a top-level `null`, an array or `{"enter": null}` as the body
- **THEN** the server responds with HTTP 400 and reason `INVALID_REQUEST`
- **AND** the Device's current session is untouched

#### Scenario: Delayed switch after A to C to A is refused

- **WHEN** a Device switches from Profile A (session S1) to C (S2) and back to A (S3)
- **AND** a delayed switch request carrying `replaces: S1` arrives
- **THEN** the server refuses it with `SESSION_REPLACED` and keeps session S3 active on Profile A

#### Scenario: Entering a deleted Profile is refused

- **WHEN** a Device calls `POST /api/device/session` with `enter` naming a deleted Profile ID
- **THEN** the server refuses with HTTP 404 and reason `PROFILE_NOT_FOUND`
- **AND** the Device's existing session remains active

### Requirement: Closed refusal vocabulary for session issue

Every refusal from `POST /api/device/session` SHALL answer `{ error, code, reason }` with a
`reason` from the closed vocabulary, HTTP status and code published in the `client-core-wire`
contract's `deviceSession` section.

#### Scenario: A wrong Device secret is refused with a typed reason

- **WHEN** a Device calls `POST /api/device/session` with a wrong `X-Beamfall-Device-Secret`
- **THEN** the server responds with HTTP 401, code `UNAUTHENTICATED` and reason
  `DEVICE_SECRET_INVALID`
- **AND** the Device's existing session remains active

### Requirement: Fixed sessions never change Profile

A session issued with `profile_fixed = 1` SHALL never change its `profile_id`. GraphQL
`switchProfile`, `Store.SetSessionProfile`, `Store.SetSessionProfileWithEntryPIN` and SQLite
triggers SHALL refuse moving a fixed session. In-place `switchProfile` SHALL continue to work for
non-fixed sessions. Deleting a Profile SHALL delete its fixed and non-fixed sessions.

#### Scenario: Fixed session cannot be moved

- **WHEN** a fixed session invokes `switchProfile` or any store session-Profile writer
- **THEN** the operation is refused and the session remains bound to its original Profile

#### Scenario: Profile deletion ends fixed sessions

- **WHEN** a Profile holding a fixed session is deleted
- **THEN** the fixed session row is deleted
- **AND** calling `POST /api/device/session` for that Device returns `NO_DEVICE_SESSION`
