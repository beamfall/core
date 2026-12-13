# Install Beamfall Core

**Pre-release:** no Beamfall release binary, container image digest, or deploy bundle has been
published yet. Today, build from source or build the container image locally. These guides are
for operator installations; the repository's development runner is not an install path.

| Platform | Choose this path |
|---|---|
| [Linux](linux.md) | Native source build with a systemd example, or a locally built image with Compose. |
| [macOS](macos.md) | Native source build for VideoToolbox hardware transcoding; Docker Desktop for CPU-only use. |
| [Windows](windows.md) | Docker Desktop with WSL2, or a Linux source build inside WSL2. Native Windows is not supported yet (CORE-1980). |
| [Unraid](unraid.md) | Locally built image and the manually installed Docker template; no Community Applications listing yet. |
| [NAS installation](#nas-installation) | TrueNAS SCALE custom apps and the Compose route for other NAS hosts. |

For a container build, run this from the repository root on the Docker host that will run it:

```sh
docker build -t beamfall-core:local .
```

The [Dockerfile](../../../Dockerfile) builds the web UI and server and bundles pinned FFmpeg.
Pass `beamfall-core:local` as `BEAMFALL_IMAGE` to the source Compose templates, or override the
Unraid template's **Repository**. Untested: these container installations have not been run on
the target hosts as part of this guide's verification.

Once releases exist, the supported release route is the digest-pinned
`beamfall-deploy-manifests.tar.gz` bundle described in the
[Compose reference](../../../packaging/compose/README.md). Its release verification and binding
requirements do not turn a local test image into a release.

## NAS installation

Use a NAS with Docker Engine 25 or later. The YAML routes also need Compose v2 support.

| NAS | CPU-first install route |
|---|---|
| Unraid | In **Docker → Add Container**, select the [manual Unraid template](unraid.md). |
| TrueNAS SCALE 24.10 or later | Import the [custom-app YAML](../../../packaging/truenas/README.md). |
| Synology | Follow the [Synology DSM guide](synology.md). |
| QNAP | Use the [CPU Compose file](../../../packaging/compose/compose.cpu.yml) on models that offer Compose projects in Container Station. |
| Other Linux NAS | Run the [CPU Compose file](../../../packaging/compose/README.md#quick-start-cpu) from the host shell. |

For a GUI that only accepts YAML, use the rendered CPU Compose file from the release bundle.
For a local build, edit `image:` to `beamfall-core:local` and build on the NAS or transfer the
image from another Docker host with `docker image save` and `docker image load`. Build for the
NAS CPU architecture. Set the host media path in the YAML, then select `/media` or one of its
subdirectories when adding a Library. The CPU Compose file creates named volumes for server
state and scratch and mounts the media read-only. Keep the state volume on local NAS storage.

Compose publishes the setup port on NAS loopback by default. From a workstation with SSH access
to the NAS, run `ssh -N -L 2326:127.0.0.1:2326 user@nas-host` and open
`http://127.0.0.1:2326/web/setup`. Read the current setup token in the container log if prompted.
Use the [HTTPS Compose configuration](../../../packaging/compose/README.md#public-https) for
browser access beyond that tunnel.

To upgrade, make and verify a Beamfall backup first, then replace the image reference in the
same project or app and keep its state and media mappings. An application name change can create
a new Compose state volume. Check `/health` through the same address before signing in after
an upgrade. Follow the rollback runbook below if an upgrade migrates the database.

Use the canonical [deploy](../../security/runbooks/deploy.md),
[upgrade test](../../security/runbooks/upgrade-test.md),
[rollback](../../security/runbooks/rollback.md),
[backup and restore](../../security/runbooks/backup-restore.md), and
[offline recovery](../restore.md) procedures for ongoing operation.
