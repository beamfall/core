# Tasks (Silo parity W3 web UI)

## 1. Browser OIDC callback polish
- [x] 1.1 Support `303 See Other` HTML redirects in `internal/server/oidc_handlers.go` and test in `internal/server/oidc_handlers_test.go`

## 2. Web App API, store, UI, strings, and tests
- [x] 2.1 Add OIDC REST helpers in `internal/web/app/src/lib/api.ts` and Watch Party join code GraphQL mutations in `internal/web/app/src/lib/graphql/watchparty.ts`
- [x] 2.2 Extend `watchPartyStore.ts`, `WatchPartyPanel.tsx`, and `PlayerPage.tsx` with join code lifecycle and code join form
- [x] 2.3 Wire OIDC sign-in on `EnrollPage.tsx`, OIDC link/unlink on `SignInSecurity.tsx`, and `offlinePackReclaimWatched` preference in `preferences.ts` / `ProfileSettingsPage.tsx`
- [x] 2.4 Update all 5 locales in `src/strings/` and rerecord `src/strings.test.ts` BASE baselines
- [x] 2.5 Extend unit tests across `EnrollPage.test.tsx`, `SignInSecurity.test.tsx`, `WatchPartyPanel.test.tsx`, `watchPartyStore.test.ts`, `ProfileSettingsPage.test.tsx`, and `preferences.test.ts`

## 3. CI verification
- [x] 3.1 Add path-filtered `web-app` job in `.github/workflows/gate.yml`
- [ ] 3.2 Verify CI `gate`, `web-app`, `race`, and `race-promoted` pass and merge PR
