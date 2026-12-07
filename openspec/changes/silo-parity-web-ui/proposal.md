# Web UI for Silo-parity OIDC SSO, Watch Party join codes, and Offline Pack auto-reclaim

Tracking: Silo-parity wiring wave W3 (`internal/web/app` UI + browser OIDC callback redirect + path-filtered `web-app` CI job).

## Why

Waves S1–S3 and W1–W2 landed the server foundations and API contracts (`v3.21.0`) for first-party OIDC SSO, ephemeral 6-character Watch Party join codes, and scheduled Offline Pack auto-reclamation, but the embedded web app (`internal/web/app`) and browser callback flow did not yet expose these controls or verify `internal/web/app` in the PR workflow.

## What Changes

- Support `303 See Other` browser HTML redirects (`Accept: text/html`) on `/api/web/oidc/callback` to `/web/` on sign-in or `/web/enroll?oidc_error=<closed_code>` on failure, preserving existing JSON responses.
- Add typed OIDC REST helpers (`deleteJSON`, `fetchOIDCStatus`, `startOIDCSignIn`, `linkOIDCSubject`, `unlinkOIDCSubject`) and Watch Party join-code GraphQL helpers (`issueWatchPartyJoinCode`, `revokeWatchPartyJoinCode`, `joinWatchPartyByCode`) in `internal/web/app`.
- Surface OIDC SSO sign-in on `/web/enroll` and Admin-Session-gated subject link/unlink management inside Console Sign-in Security.
- Expose Watch Party 6-character join code creation, copy, rotation, revocation, and code join in `WatchPartyPanel` / `watchPartyStore` / `PlayerPage`.
- Expose the `profile.offline-pack-reclaim-watched` opt-in toggle in `ProfileSettingsPage` for adult profiles.
- Update 5-locale UI strings (`en`, `fr`, `de`, `es`, `pt`), rerecord `src/strings.test.ts` BASE baselines, add unit tests, and add a path-filtered `web-app` CI job in `.github/workflows/gate.yml`.

## Non-goals

- New HTTP routes or SQL schema migrations (route count stays 95).
- Adding Playwright browser E2E to `.github/workflows/gate.yml`.
