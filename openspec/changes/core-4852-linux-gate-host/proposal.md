# Linux gate host: run a repository's gate off the Mac and keep the receipt

Ticket: CORE-4852 (queue:core:main).

## Why

Every binding gate in the workspace runs on the Mac, one at a time (CORE-4845's machine slot). A
merge train of several repositories therefore gates in series, and a core gate holds the Mac for
most of an hour. `script/wsl-gate.sh` already runs `make gate-linux` elsewhere, but only as
pre-validation: its result cannot stand in for the receipt, so the Mac still gates every head.

## What Changes

- **A Linux gate host, defined in the repository.** `tools/gate/linux-host/` holds a Dockerfile and
  `pins.env` that pin the same Go, Node, JDK, Android SDK, golangci-lint and openspec versions as
  the Mac, each download checked against its published checksum, and `provision.sh`, which builds
  the image on a registered host over ssh and prints each tool's version. The image is tagged by
  the hash of those two files, so a changed pin builds a new image.
- **A host registry.** `~/.beamfall/gate-hosts.json` (`BEAMFALL_GATE_HOSTS` moves it) names each
  host, how to reach it, its container limits and the repositories it may gate. It is machine
  configuration, not committed; `gate-hosts.example.json` shows the shape.
- **One slot per host.** `gate-slot.py --host H` (on `enqueue`, `status` and the plain form) keeps
  a separate queue for host H on this machine, so a gate on the Linux host does not wait for the
  Mac's slot and two gates never share a host.
- **`script/gate-host.sh`.** `run --host H|auto` gates the checkout's HEAD on a host and returns
  its status; `auto` takes the first eligible host whose slot is free, else the Mac. It refuses
  uncommitted changes, ships HEAD plus each sibling's origin/main (fetched from GitHub here) over
  ssh, checks out the same tree in the container, and fails unless the host prints a verdict line
  and reports gating that tree.
- **`make gate` can be routed.** `gate-host.sh route H|auto` writes a file in the worktree's git
  directory. A routed `make gate` runs `make gate-linux` on the host, then the macOS-only steps
  (today the web UI E2E smoke) here in the Mac slot, and passes only if both pass and HEAD's tree
  is unchanged. Because corvint-tasks runs `make gate`, its receipt binds the same tree as before.
  Unrouted, `make gate` is unchanged.

## Non-goals

- Android, apple and plugin repositories on the Linux host. The registry can list them, but
  `gate-host.sh` has a Linux recipe for core only; the others gate on the Mac.
- Docker inside the gate container. The tone-map and image buildability steps need a Docker
  daemon; when a change reaches them they fail closed on the host, so route that change to the Mac.
- Moving the corvint-tasks store or the receipt off the Mac.
