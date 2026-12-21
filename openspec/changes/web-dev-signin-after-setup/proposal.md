# Keep web dev sign-in on through first-run setup

Ticket: CORE-4965

## Why

A Core that has not finished first-run setup has no owner Profile, so it answers the dev server's
automatic admin sign-in with 401. The dev server treats that as a refusal and turns the sign-in off
until it is restarted, so a developer who finishes setup still has to restart Vite.

## What Changes

- Before an automatic sign-in, the dev server reads Core's public `GET /api/setup`. While setup is
  required it makes no sign-in, shows the app's setup page and stays on for the next page load.
- A refusal once setup is finished still turns the sign-in off, as before.

## Impact

- Affected specs: `web-dev-server`
- Affected code: `internal/web/app/dev-signin-plugin.ts` (dev server only). Core is unchanged.
