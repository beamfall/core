---
name: operations-runbook
description: Operator runbook index for the Beamfall Core server (deploy, observe, back up, recover).
updated: 2026-11-21
---

# Beamfall Core — operations runbook

Operator-facing procedures for running the AGPL Core server. Pre-launch numeric targets are from
**DEC-6**: RPO <= 24h, RTO <= 1h, retention 7 daily + 4 weekly, alerts on relay over-cap,
transcode-failure, and HTTP 5xx > 1%, and signing-key rotation every 12 months or on compromise.
Security/incident procedures live under
[`../security/runbooks/`](../security/runbooks/).

## What exists today (primitives these runbooks build on)

- **Backup:** `store.Store.Backup` / `BackupWithOptions` produce a consistent SQLite snapshot via
  `VACUUM INTO` plus a backup manifest (`internal/store/backup.go`).
- **Restore:** `store.RestoreBackup(ctx, manifestPath, dataDir)` (`internal/store/backup.go`).
- **Operator responsibility:** `docs/operations/operator-responsibility.md`.
- **Metrics:** `GET /metrics` (Prometheus text v0.0.4) exposes `beamfall_up`,
  `beamfall_jobs{class,status}`, `beamfall_sessions_active`, `beamfall_transcode_active`,
  `beamfall_library_media_total` (+ `*_error` sentinels). Every scrape needs the bearer in
  `<data-dir>/secrets/metrics-scrape-token` (0600, rotated every start) — **including from
  loopback**, so an uncredentialed local scrape returns 403 after upgrade — unless the
  `--public-metrics` / `BEAMFALL_PUBLIC_METRICS=true` opt-in is set. Reading the token as a
  different user needs setup: see
  [`../security/runbooks/metrics.md`](../security/runbooks/metrics.md).
- **Trash / recovery:** destruction is recoverable by default (invariant 6).

## Procedure index

| Runbook | Purpose |
|---|---|
| [deploy](../security/runbooks/deploy.md) | Stand up / update a server instance |
| [logs](../security/runbooks/logs.md) | Where logs go and how to read them |
| [metrics](../security/runbooks/metrics.md) | Scrape, dashboards, and alert wiring |
| [backup-restore](../security/runbooks/backup-restore.md) | Snapshot and recover the database |
| [upgrade-test](../security/runbooks/upgrade-test.md) | Validate an upgrade before rollout |
| [rollback](../security/runbooks/rollback.md) | Revert a bad release |
| [incident](../security/runbooks/incident.md) | First-response for a suspected incident |
| [lockout-and-recovery](../security/runbooks/lockout-and-recovery.md) | Admin/integration lockout, admin password reset, first-run reset, database corruption |
| [key-lifecycle](../security/runbooks/key-lifecycle.md) | Signing/stream key rotation + compromise |
| [relay-abuse](../security/runbooks/relay-abuse.md) | Respond to relay over-cap / abuse |

## Container health after a replace

The image's `HEALTHCHECK` probes `GET /health` every 2s while the container starts, then every
30s. After a container is replaced, `docker inspect --format '{{json .State.Health}}'
Beamfall-Core` reports `starting` until the first probe passes. If that happens within 5 minutes,
the state turns `healthy` about 2s after `/health` first answers, and failures before it do not
count. After the first pass, 3 failed probes in a row mark the container `unhealthy`. If no probe
passes within 5 minutes, probes drop to every 30s and failures count, so the container can turn
`unhealthy` before it ever passes and take up to 30s to notice a late `/health`. The 2s start
interval needs Docker Engine 25 or later; an older engine probes at its default interval while
starting. `docker-compose.dev.yml` overrides only the probe's port and inherits this timing.

Images built before CORE-2164 had a 30s start period and Docker's default start interval of
5s. If the server took more than 30s to answer, probes fell back to every 30s, and the health
state could lag a passing `/health` by up to 30s. That is the likely cause of the late state
seen on Unraid on 2026-11-15; the probe timestamps from that replace were not kept. No dockerd
fault was found, and restarting the Docker service is not needed. A replace on 2026-11-21
(Docker 29.8.2) answered within the old start period and turned healthy in 10s: the probe at
+5s failed and the one at +10s passed. On a stub server that answers at +40s, the old timing
reported healthy at +61s and the new one at +42s (Docker 29.1.3).

To compare the two views after a replace, read Docker's events for the last 10 minutes and
probe the server directly. The events show the probes and health transitions Docker still
holds; it keeps only its most recent events, so for a complete timeline start `docker events`
before the replace. `docker inspect` keeps only the last 5 probe results, which at a 2s cadence
covers about 10 seconds, so capture it right away if you need those results.

```sh
docker events --since 10m --until "$(date +%s)" --filter container=Beamfall-Core --format '{{.Time}} {{.Action}}'
docker inspect --format '{{json .State.Health}}' Beamfall-Core
curl -fsS http://127.0.0.1:2326/health
```

## Agent API access

The agent and diagnostics API is off by default (CORE-4044): only `cli` admin tokens authenticate,
and `agentCatalog` and `diagnosticsBundle` do not exist. To let an AI agent or the `beamfall mcp`
bridge use a `diagnostics` or `agent` token, set one line and restart:

```sh
BEAMFALL_AGENT_ACCESS=agent        # or diagnostics; flag form: --agent-access agent
```

After an upgrade the server logs one `AGENT ACCESS` warning per token the current setting refuses,
naming the value that restores it. New agent tokens need `--expires` (at most 90 days). Runtime
profiles in `diagnosticsBundle` stay off unless `BEAMFALL_AGENT_ALLOW_PROFILES=true`. Details:
[`../api/agents.md`](../api/agents.md).

## Devices joining from the local network

A Viewer device that asks to join from the server's own local network is enrolled at once, with
no approval, unless you turn **Let devices on this network join as Viewers** off in Console
settings (CORE-2067; on by default since 2026-12-12). Each such join appears in Activity as a
device on the local network joining as a Viewer, with its address. Manager requests, remote or
relayed requests, and requests through an undeclared reverse proxy always wait in the pending
list. Disabling Viewer pairing codes stops auto-join too. Turn it off on a network you do not
control, such as a shared building network. Details: [`../api/lan-pairing.md`](../api/lan-pairing.md).

## Push for followed Subscriptions

Set `BEAMFALL_PUSH_REGISTRATION_ENABLED=true` and restart Core after adding the
credentials for each transport you want to serve. Keep these files in the server
data directory under `secrets/` with mode `0600`.

| File | Contents |
| --- | --- |
| `push-web.json` | `privateKey` (PEM PKCS#8 P-256 VAPID private key) and `subject` (the operator's VAPID contact URI) |
| `push-apns.json` | `privateKey` (Apple's PEM .p8 key), `keyID`, `teamID`, `topic`, and `production` (boolean, defaults to the sandbox) |
| `push-fcm.json` | The Firebase service-account JSON for the app's project |

In the web viewer, turn on new-episode notifications from Notifications, enable
push in the browser, then turn on notifications for each followed show. Browser
push needs a secure context and an enrolled device session. Quiet hours use the
time zone shown in the Profile settings. An event during quiet hours stays in the
inbox and sends no delayed push.

Core commits the inbox event with its new catalogue entries. Provider delivery
is best-effort. The `subscription-new` push type carries only an opaque `eventId`.
After sign-in, call `notification(id: eventId)` as the recipient and open its
`ref` on the Media detail screen. The lookup returns null for an inaccessible
or removed event destination. `mediaCount` reports how many entries arrived in
the batch, and `ref` points to the newest eligible entry. Native clients need
support for the new kind before they can act on the link.

## Optional Circles guest bridge

Ordinary builds have sharing disabled. A configured installation needs an approved
owner, a guest service on the local host and a web bundle with the same public
route names. Use separate service accounts and private state directories. This
setup supports one bound guest profile per service. Run a single writer for its
personal state and back up the directory before changing configuration.

### Owner

Build with `GOWORK=off go build -o circle-viewer ./cmd/circle-viewer`. Run the
binary in its private directory with `CORE_URL` set to the owner Core origin
(loopback or HTTPS) and `GUEST_PROFILE` set to the guest profile ID. Provide
`owner.crt`, `owner.key`, the trusted `guest.crt`, and `guest.pin` containing
the lowercase hex SHA-256 of the guest certificate's DER SubjectPublicKeyInfo.
Use a private writable `state/` directory. Protect keys, pins, configuration
and session files with mode 0600 and directories with mode 0700. Forward TLS
through a private tunnel to the owner's loopback port 8844, preserving mutual
TLS and the certificate hostname. Use a dedicated certificate for this link.

In `libraries.json`, set `Peer` to the same guest pin and `Libraries` to an
object keyed by authorized library ID. Each value has a matching `plugin`
and a `mode` of `browse`, `direct` or `fallback`. Direct requires a browser
route to the owner's HTTPS media origin. Fallback also permits relay through
the guest. Approve pairing from the owner console as a restricted Viewer.
Verify the exposed library list before using media.

### Guest

Run `node internal/web/app/circle-bridge.mjs /private/guest.json` with Node 22
from the matching checkout. Keep the two sibling modules `circle-guest.mjs`
and `circle-personal.mjs` alongside it. Example server configuration follows.

```json
{
  "port": 8845,
  "origin": "https://viewer.example",
  "core": "http://127.0.0.1:8800",
  "profile": "replace-with-guest-profile-id",
  "peers": [
    { "prefix": "/circles-studio", "owner": "https://studio-link.example:8844", "directory": "/private/studio" }
  ]
}
```

Each directory contains `guest.crt`, `guest.key` and `production.crt` (the owner
trust certificate). The first peer directory holds the guest profile's personal
state. Keep its position stable. At the guest HTTPS origin, proxy only each
configured prefix and its trailing slash to `127.0.0.1:8845`. Preserve path,
query, Host, Origin, cookies and Range. Disable caching and buffering there.
Route the rest of the site to local Core. Keep the service port private.

### Web bundle and rollback

Set these public build variables only for the configured installation.
Never include server configuration, profile IDs, secrets or certificate paths
in a Vite variable. Use stable, unique server IDs, names and prefixes.

```sh
export VITE_CIRCLE_BRIDGE=1
export VITE_CIRCLE_PEERS='[{"serverID":"studio","name":"Studio","prefix":"/circles-studio","direct":"https://studio.example","console":"https://studio.example"}]'
make web-build
GOWORK=off go build -o beamfall ./cmd/beamfall
```

After installation open `/web/circles` as the bound guest, request pairing,
approve the code on the owner and check connectivity. Test browsing with a
different profile to confirm it cannot see the peer catalog. Verify pause,
seek, close and reopen using a resumable title. Music tracks normally restart.

To disable sharing, remove the guest proxy routes, stop the guest service and
restore the previous Core binary or rebuild without both public variables.
Revoke the approved viewer session on the owner when retiring a link. A direct
media URL already issued may remain usable until its grant expires. Retain the
private directories for rollback and keep them outside the served web root.
