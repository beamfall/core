# Actionable shared errors and bounded Viewer bootstrap states

Ticket: CORE-0060 (`queue:core:main`), UIFIX-COREWEB-RECOVERY-STATES-1.

## Why

The shared `ErrorState` was a red sentence with no way out, so roughly forty Console, Manage and
Viewer surfaces dead-ended on failure. The Viewer bootstrap could also wait forever: the setup
probe had no bound and a session read that never settled left the skeleton up indefinitely, and a
compatibility refusal was reported as "Could not reach the server."

## What Changes

- `ErrorState` always renders one operable recovery action: the consumer's `onRetry` ("Try again"),
  a contextual `action`, or a page reload as the last resort. `focusOnMount` moves focus to it once.
- `ErrorLine` keeps its bare inline markup and gains an optional `onRetry`.
- The Viewer setup probe takes an `AbortSignal`, is aborted on unmount and after 10 s, and then
  shows a retryable error instead of a spinner. Its wait announces "Loading".
- A Viewer session read that has not settled after 20 s escalates to a retryable "taking too long"
  state; each retry restarts the bound.
- Session failures converge on distinct states: stale client (reload), incompatible server
  (manual retry), timeout (manual retry), transient (auto-retry with backoff plus manual retry).
  Auth loss still routes to `/enroll`.

## Impact

Web only: `components/beamfall/workbench`, `areas/viewer/index.tsx`, `lib/api.ts`
(`fetchSetupRequired` signal), `strings/viewer-access-ended.ts`. No wire or server change.
