# Confine the public Caddy proxy container

Ticket: CORE-0192 (`queue:core:main`).

## Why

The opt-in public Compose profile terminates Internet-facing TLS in a digest-pinned Caddy image,
but leaves that container with Docker's default capability set and a writable root filesystem.
Compromise of the proxy should expose only the two certificate/config volumes as persistent
writable storage and the one low-port bind capability that the official image needs.

## What Changes

- Drop every Linux capability and restore only `NET_BIND_SERVICE`, and prohibit privilege
  escalation with `no-new-privileges`.
- Make the image root filesystem read-only. Keep Caddy's documented `/data` and `/config` named
  volumes as the only persistent writable mounts, keep the Caddyfile read-only, and provide a
  bounded, non-executable `/tmp` tmpfs for library/runtime scratch files. Docker-managed pseudo-
  filesystems such as `/dev` and `/dev/shm` remain ephemeral and do not provide persistence.
- Add deployment-contract checks for the confinement, writable paths, public ports and all three
  hardware-overlay renderings.
- Document the confinement and why the official image remains root for fresh-volume and low-port
  compatibility on generic Docker, Unraid and TrueNAS.

## Not in this change

- Changing Caddy's image or digest.
- Running Caddy as a fixed non-root UID. Fresh Docker/NAS named volumes are root-owned and the
  official image binds ports 80 and 443; forcing an arbitrary UID would break supported clean
  installs unless an init/chown step or high internal ports were introduced.
- Publishing Caddy's administration port or changing Beamfall's proxy-trust boundary.

## Impact

- Files: public Compose profile, deployment documentation and focused gate contracts.
- Compatibility: the service remains root in-container and retains writable named volumes at
  `/data` and `/config`; host ports, volume ownership and NAS workflows are unchanged.
- Failure modes: omitting `NET_BIND_SERVICE` prevents low-port binds; making `/data` or `/config`
  read-only prevents certificate persistence; an unbounded tmpfs can consume excess memory.
- Acceptance evidence: strict OpenSpec validation; the focused Internet-exposure gate; successful
  CPU, Intel VAAPI and NVIDIA public-overlay renders; and an exact-image hardened-runtime smoke.
- Rollback: remove the confinement fields and the corresponding contract checks. Persistent Caddy
  data is unaffected.
