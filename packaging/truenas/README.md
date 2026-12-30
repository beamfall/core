# Beamfall Core on TrueNAS SCALE

Install Beamfall Core on TrueNAS SCALE as a custom app using the same container
image as the [Compose deployment](../compose/README.md).

## Install as a custom app (self-service)

TrueNAS SCALE **Electric Eel (24.10)** and later install custom apps from a
Docker Compose spec:

1. **Apps → Discover Apps → Custom App → Install via YAML**.
2. Open `truenas-docker-compose.yaml` from the release's
   `beamfall-deploy-manifests.tar.gz` bundle. For a local build, open the
   [source YAML](./docker-compose.yaml) and set its `image:` value to the
   local tag loaded on the NAS, such as `beamfall-core:local`.
3. Set the host paths under `volumes` before pasting the YAML. Replace the
   `/mnt/tank/...` defaults with your datasets and keep the container paths.
   Create the state and scratch datasets ahead of time and give the image's
   UID/GID `1000:1000` write access to them and read/traverse access to media.

   | Host dataset | Container path | Access |
   |---|---|---|
   | `/mnt/<pool>/apps/beamfall/data` | `/data` | Read-write, local state and SQLite |
   | `/mnt/<pool>/media` | `/media` | Read-only |
   | `/mnt/<pool>/apps/beamfall/transcode` | `/transcode` | Read-write, disposable scratch |

4. Paste the edited YAML into the app editor and install. Optional settings include
   `BEAMFALL_HTTP_PORT`, `BEAMFALL_HTTP_BIND`
   (default `127.0.0.1`), `BEAMFALL_TRANSCODE_CAP`, `BEAMFALL_KNOWN_PROXIES`
   (see [Network exposure](#network-exposure-beamfall_http_bind)).
5. Open the Web UI at `http://127.0.0.1:2326/` from the TrueNAS host (or
   through an SSH tunnel: `ssh -L 2326:127.0.0.1:2326 <truenas-host>`) and
   finish setup in the Beamfall Console. The first-run setup URLs, including
   the one-time setup token, are the last lines in the app's container
   logs once the server is listening. Use the token from the `On this machine`
   link when the wizard asks for it, including when you connect from another
   device. Add further Library roots from the Console. The compose file mounts
   one read-only media dataset by default.
   To reach the UI from other machines, see
   [Network exposure](#network-exposure-beamfall_http_bind).

## Network exposure (`BEAMFALL_HTTP_BIND`)

The management HTTP port is **plaintext** (no TLS), and it carries bootstrap
and session traffic. The template therefore publishes it only on the host
loopback interface by default: `BEAMFALL_HTTP_BIND` (default `127.0.0.1`).

Exposing the port beyond loopback is an explicit operator decision, not a
default. Set `BEAMFALL_HTTP_BIND` to a specific interface address only when an
intentional TLS boundary fronts it — a reverse proxy (Caddy, nginx, Traefik,
or the TrueNAS built-in certificates + proxy) that terminates TLS and forwards
to `127.0.0.1:2326`. Binding to `0.0.0.0` on a shared or untrusted network
sends credentials and session tokens in the clear.

When a reverse proxy fronts the container, set `BEAMFALL_KNOWN_PROXIES` to its
address or CIDR. The [deploy runbook](../../docs/security/runbooks/deploy.md)
covers the TLS and trusted proxy configuration.

## Upgrade and rollback

Verify a Beamfall backup before editing the app. Replace the pinned image
reference with the one from the new release bundle, and keep the existing
datasets and container paths. If you previously set a custom scratch path in
the Console, set `BEAMFALL_TRANSCODE_TMP` to an empty string in the app YAML
to keep using it. Follow the [rollback runbook](../../docs/security/runbooks/rollback.md)
if an upgrade migrates server data.

## Catalog submission (maintainers)

The public **Discover Apps** listing is a PR to the
[`truenas/apps`](https://github.com/truenas/apps) catalog repository. This
directory is the source of truth for that submission:

- The rendered app template wraps [`docker-compose.yaml`](./docker-compose.yaml)
  (same image, ports, and volume contract as the compose reference).
- Map the host paths to `hostPath` or `ixVolume` questions and the optional
  environment variables to their catalog question equivalents.
- Keep metadata domain-agnostic — "media server", never a media-domain vocabulary
  term (Beamfall Core hard invariant 1).

Record the submitted catalog PR link as the LIBAUTO-5 check-off evidence.
