# Install on Synology DSM

**Pre-release:** no release binary, image digest, or deploy bundle is published yet. Build the
image locally or use the digest-pinned compose file from a release bundle once one exists. See
the [install index](README.md).

Untested: this route has been checked against the packaging files but has not been run on a
DSM host (CORE-2690). It targets DSM 7.2 or later with **Container Manager** on a model that
offers Projects (generally x86-64 Plus-series; ARM models need an image built for arm64).

Native SPK packaging is not planned. The container route covers the same hardware and gets
updates through an image swap, which a signed SPK would not improve.

## Prepare the shared folders

In **Control Panel > Shared Folder** create or choose:

- `docker/beamfall/data`: server state (SQLite). Keep it on a local volume, not a network mount.
- `docker/beamfall/transcode`: writable scratch for transcodes.
- your existing media shared folder, for example `media`. The container mounts it read-only.

Container Manager runs the container as root by default. The image runs as UID/GID 1000;
if state or scratch writes fail, give that UID read/write on the two `docker/beamfall` folders
under **Properties > Permissions** (or run `chown 1000:1000` over SSH).

## Create the project

1. Build the image on a Docker host (`docker build -t beamfall-core:local .` from a source
   checkout) and load it with **Container Manager > Image > Add > Import**, or pull the released
   digest once published.
2. In **Container Manager > Project > Create**, name it `beamfall`, set the path to
   `/volume1/docker/beamfall`, and choose **Create docker-compose.yml**. Paste:

```yaml
services:
  beamfall:
    image: beamfall-core:local   # or ghcr.io/beamfall/core@sha256:<digest>
    container_name: beamfall
    restart: unless-stopped
    ports:
      - "127.0.0.1:2326:2326"
    environment:
      BEAMFALL_ADDR: "0.0.0.0:2326"
      BEAMFALL_DATA_DIR: "/data"
      BEAMFALL_TRANSCODE_TMP: "/transcode"
      BEAMFALL_TRANSCODE_CAP: "2"
    volumes:
      - /volume1/docker/beamfall/data:/data
      - /volume1/media:/media:ro
      - /volume1/docker/beamfall/transcode:/transcode
```

The setup port is plaintext, so it binds to loopback. From a workstation run
`ssh -N -L 2326:127.0.0.1:2326 user@nas-host` and open `http://127.0.0.1:2326/web/setup`; read
the setup token with `docker logs beamfall` and enter it in the wizard. To reach it from the LAN or the
internet, put DSM's reverse proxy (**Login Portal > Advanced > Reverse Proxy**) with a DSM
certificate in front, and set `BEAMFALL_KNOWN_PROXIES` to the proxy address as described in the
[deploy runbook](../../security/runbooks/deploy.md).

## Hardware transcoding

The compose above is CPU-only. Intel QSV on Plus-series models needs `/dev/dri` passed into the
container (`devices: ["/dev/dri:/dev/dri"]`) and the DSM host's i915 driver loaded; that is not
verified here. See the [Intel VAAPI overlay](../../../packaging/compose/compose.intel-vaapi.yml).
Without it, transcoding runs on the CPU, so prefer direct play on low-power models.

## Upgrade and backup

Make and verify a Beamfall backup first, then change the `image:` line and use
**Project > Action > Build**. Keep the same volume mappings. Check `/health` before signing in.
