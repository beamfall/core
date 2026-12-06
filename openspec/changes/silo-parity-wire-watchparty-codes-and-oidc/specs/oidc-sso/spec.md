## ADDED Requirements

### Requirement: Configuration and durable store support OIDC subject-linked web sign-in

`config.Config.OIDC` SHALL parse environment variables and CLI flags and validate HTTPS endpoints
(with explicit loopback opt-in) using only standard-library packages, while `internal/store`
SHALL persist OIDC `(issuer, subject)` links in `server_config`, erase them on profile footprint
deletion, and enroll verified sessions with role derived from profile ownership and zero `AdminUntil`.

#### Scenario: Profile footprint deletion clears linked OIDC subjects

- **WHEN** `DeleteProfileFootprint` runs for a profile with linked OIDC subjects
- **THEN** all `oidc.subject.*` rows targeting that profile are removed and subsequent OIDC logins
  for those subjects fail with `ErrOIDCSubjectNotFound`

### Requirement: Server mounts OIDC status, PKCE start/callback, and admin link routes

`internal/server` SHALL mount `GET /api/web/oidc/status`, `POST /api/web/oidc/start`,
`GET /api/web/oidc/callback`, `POST /api/web/oidc/links`, and `DELETE /api/web/oidc/links` as
`AccessPrivateUI`, verify double-submitted state cookies alongside `oidc.TransactionStore`, set
first-party web sign-in cookies upon verified ID-token sign-in, and require CSRF + active Manager
Admin Session authorization for subject linking and unlinking.

#### Scenario: State cookie mismatch or unlinked OIDC subject is refused at callback

- **WHEN** a caller hits `/api/web/oidc/callback` with a mismatched `beamfall_oidc_state` cookie
  or for a valid ID token whose subject is not linked to an enabled profile
- **THEN** the server clears the state cookie, mints no session or device cookies, and rejects the
  request with HTTP 401 or 403
