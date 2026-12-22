# Local web dev servers open without sign-in

Ticket: CORE-4965

## Why

A Vite dev server for `internal/web/app` (for example a worktree preview on
`http://beamfall.localhost:5193/web/` proxying `/api` to a local preview Core) opens on
`/web/enroll`. The owner has no paired device or setup code for that browser, so every new
dev server or fresh browser profile is a dead end. Development builds run on the owner's own
machine should open the library directly.

## What changes

- A dev-only Vite plugin, `internal/web/app/dev-signin-plugin.ts`, registered in
  `vite.config.ts`. It is `apply: "serve"`, so it is never part of `vite build` or the embedded
  web UI.
- On a top-level page load of the app with no `beamfall_device` cookie, the dev server calls
  Core's existing `POST /api/web/admin-signin` with the admin password and relays Core's
  `Set-Cookie` headers to the browser. The browser then holds an ordinary Manager device on the
  owner Profile, exactly as if the owner had typed the password.
- Browsers share cookies across ports, so a device cookie may come from another Core on the same
  host (for example the embedded build on `beamfall.localhost:18801`). When the page load carries
  one, the dev server first reads the current session from the proxied Core (`currentSession`
  over `POST /api/graphql`). A session Core accepts is left alone, because a renewal replaces it
  with a locked one and would drop Reveal and an Admin Session on every reload. Only after a 401
  does it ask Core to renew the device (`POST /api/web/session/renew`, as the app does). A device
  that Core knows is renewed; one it refuses (401) is replaced by a fresh admin sign-in, which
  overwrites that other Core's cookies in this browser.
- Concurrent page loads share one sign-in attempt.
- Password source, first match wins: `BEAMFALL_DEV_ADMIN_PASSWORD_FILE`,
  `BEAMFALL_DEV_ADMIN_PASSWORD`, then the `make dev-run` default, read from the
  Makefile so there is one copy.
  `BEAMFALL_DEV_SIGNIN=0` turns it off.

## Security boundary

No Go code changes. Core still decides every sign-in with its existing rules: CSRF header,
throttling and lockout, Strict sign-in mode, the plain-HTTP rebinding check, and the cookie
attributes set by `setWebCredentialCookie`. LAN auto-join is untouched.

The plugin only acts when all of these hold, and otherwise passes the request through
untouched:

- the dev server owns its listener (not middleware mode, so not Storybook, which also excludes
  the plugin) and binds `localhost` or a loopback IP, and its `/api` proxy targets a plain-HTTP
  Core at `localhost` or a loopback IP (other `*.localhost` names go through the OS resolver, so
  are not trusted for these);
- the request is a `GET` document navigation under the app base, from a loopback socket, with a
  loopback `Host`, no forwarding headers (`Forwarded`, `X-Forwarded-*`, `X-Real-IP`, `Via`),
  and no cross-site `Origin` or `Sec-Fetch-Site`;
- the browser has no device cookie, or the proxied Core refuses to renew the one it has.

If Core refuses the admin sign-in with any 4xx (wrong password, Strict mode, lockout) the plugin
turns itself off for the life of the dev server, so it never feeds Core's failure throttle. A
5xx or an unreachable Core costs no sign-in attempt, so the next page load tries again.

### Known behaviour and accepted risk

- The trust boundary is this machine: any local process, including another OS user on a shared
  machine, that can reach the dev server's loopback port can obtain owner cookies for the Core it
  proxies. Do not run it with an admin password on a machine shared with untrusted users, or set
  `BEAMFALL_DEV_SIGNIN=0` there.
- Signing out on a dev server clears the cookies, and the next page load signs in again with a
  new "Local dev server" device. Start the dev server with `BEAMFALL_DEV_SIGNIN=0` to work on the
  enroll or sign-in pages, and revoke old dev devices from the console.
- A reverse proxy on this machine that rewrites `Host` to a loopback name and sends no forwarding
  header at all looks like a local browser, so its remote callers would be signed in. The plugin
  refuses every proxy that sends `Forwarded`, `Via`, `X-Real-IP` or any `X-Forwarded-*` header,
  but cannot detect one that sends none. Set `BEAMFALL_DEV_SIGNIN=0` before publishing a dev
  server through a proxy.
- A loopback-to-loopback tunnel into the developer's machine (for example `ssh -R` to the dev
  server's port) would pass every check. That needs the developer to set up the tunnel, the same
  reach that already exposes the unauthenticated dev server, and it is limited to dev servers
  rather than shipped in Core, which is why it is accepted here while a Core loopback flag is
  not.

### Alternatives rejected

- **A server dev flag that trusts loopback.** Reverse proxies, SSH tunnels and container port
  maps present every client as loopback, which is why LAN auto-join already refuses loopback. A
  flag that mints owner sessions for loopback is one misconfiguration from an open server, and
  it would ship in the release binary.
- **Relaxing LAN auto-join or the cookie rules for `*.localhost`.** Out of bounds: those rules
  protect real installs.

## Non-goals

- No change to release builds, the embedded web UI, LAN auto-join, CSRF or cookie handling.
- No change to the hot-reload preview service (`serve.mjs`); it can set
  `BEAMFALL_DEV_ADMIN_PASSWORD_FILE` to its preview password file once this lands.
