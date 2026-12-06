## ADDED Requirements

### Requirement: Browser OIDC callback redirect
`/api/web/oidc/callback` SHALL issue a `303 See Other` redirect to `/web/` (or `/web/enroll?oidc_error=<closed_code>` on failure) when the request `Accept` header includes `text/html` without `application/json`, while preserving JSON responses for non-browser API callers.

#### Scenario: Browser callback sets session cookies and redirects
- **WHEN** an OIDC callback arrives with valid state cookie, ID token, linked profile, and `Accept: text/html,application/xhtml+xml`
- **THEN** the response sets web session cookies and returns `303 See Other` with `Location: /web/`.

### Requirement: Embedded Web App controls for OIDC, Watch Party join codes, and Offline Pack reclaim
The embedded web app SHALL allow signing in with a configured OIDC provider on `/web/enroll`, managing OIDC subject bindings from Console Sign-in Security, issuing/copying/rotating/revoking/joining 6-character Watch Party join codes from `WatchPartyPanel`, and toggling `profile.offline-pack-reclaim-watched` in `ProfileSettingsPage` for adult profiles.

#### Scenario: Watch Party host issues and revokes a join code
- **WHEN** an active Watch Party host activates create, rotate, or revoke join code controls
- **THEN** `watchPartyStore` calls `issueWatchPartyJoinCode` or `revokeWatchPartyJoinCode` and reflects the active code in `WatchPartyPanel`.
