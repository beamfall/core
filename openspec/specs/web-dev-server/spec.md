# web-dev-server Specification

## Purpose

Define how the web app's Vite dev server signs a developer's local browser in, and the limits that
keep that behaviour out of builds and off any server that is not on loopback.

## Requirements

### Requirement: Local web dev servers sign the owner in automatically

The web app's Vite dev server SHALL sign a browser in as the owner, through Core's existing web
admin sign-in, on the browser's first page load of the app when the dev server and its Core are
both on loopback. The behaviour SHALL exist only in the dev server and never in a built bundle,
and it SHALL NOT change how Core authenticates any request.

#### Scenario: Fresh browser opens the library

- **WHEN** a browser with no Beamfall device cookie loads the app from a dev server bound to
  loopback whose `/api` proxy targets a loopback Core, and Core accepts the admin password
- **THEN** the dev server relays Core's credential cookies and the app opens signed in as a
  Manager device on the owner Profile, without showing the enroll page

#### Scenario: Session this Core accepts is kept

- **WHEN** the page load carries a session cookie that the proxied Core accepts
- **THEN** the dev server makes no renewal or admin sign-in and sets no cookies, so the session
  keeps its Reveal and Admin Session state

#### Scenario: Device cookie from this Core is renewed

- **WHEN** the page load carries no session the proxied Core accepts and a device cookie that the
  proxied Core accepts for session renewal
- **THEN** the dev server relays the renewed session cookies and makes no admin sign-in

#### Scenario: Device cookie from another Core is replaced

- **WHEN** the page load carries a device cookie that the proxied Core refuses for renewal
- **THEN** the dev server signs the browser in afresh and relays the new cookies

#### Scenario: Not part of a build

- **WHEN** the web app is built with `vite build`
- **THEN** the plugin is not applied and the bundle contains no automatic sign-in

#### Scenario: Non-loopback dev server stays off

- **WHEN** the dev server runs in middleware mode, binds anything but `localhost` or a loopback IP,
  or its `/api` proxy targets anything but a plain-HTTP Core at `localhost` or a loopback IP
- **THEN** the plugin makes no sign-in call for any request

#### Scenario: Requests that are not a direct local page load pass through

- **WHEN** a request is not a `GET` document navigation under the app base, comes from a
  non-loopback socket, carries a non-loopback `Host`, carries `Forwarded`, `Via`,
  `X-Real-IP` or any `X-Forwarded-*` header, or is cross-site
- **THEN** the plugin makes no call to Core and the request is served unchanged

#### Scenario: Refusal stops further attempts

- **WHEN** Core refuses the admin sign-in with a 4xx status
- **THEN** the plugin logs the refusal, stops for the rest of the dev server's life, and the app
  falls back to its normal sign-in pages

#### Scenario: Concurrent page loads share one attempt

- **WHEN** several page loads without a device cookie arrive while a sign-in is in flight
- **THEN** they share that one attempt and its cookies

#### Scenario: Opt-out

- **WHEN** the dev server starts with `BEAMFALL_DEV_SIGNIN=0`
- **THEN** the plugin makes no sign-in call

### Requirement: Automatic sign-in waits for first-run setup

The dev server SHALL read Core's public first-run setup state before an automatic admin sign-in and
SHALL make no sign-in while setup is required. Waiting for setup SHALL NOT turn the automatic
sign-in off.

#### Scenario: Setup is unfinished

- **WHEN** an eligible page load needs a sign-in and Core reports that first-run setup is required
- **THEN** the dev server sends no admin password, sets no cookies and serves the page, so the app
  shows its setup page

#### Scenario: Setup finishes while the dev server runs

- **WHEN** first-run setup has finished since an earlier page load that was skipped, and a browser
  with no Beamfall device cookie loads the app
- **THEN** the dev server signs the browser in without being restarted

#### Scenario: Setup state cannot be read

- **WHEN** Core's setup state cannot be read
- **THEN** the dev server attempts the admin sign-in as it does for a Core whose setup is finished
