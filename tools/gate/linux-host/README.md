# Linux gate host (CORE-4852)

A Linux machine that runs core's `make gate-linux` inside a pinned container, so a core gate can
run beside a Mac gate instead of after it. The Mac keeps the corvint-tasks store, the macOS-only
steps and the receipt.

## Files

- `Dockerfile`, `pins.env`: the image. Every download is checked against the digest in
  `pins.env`. `check-pins.sh` fails when `pins.env` drifts from `go.mod` or the versions
  `.github/workflows/gate.yml` names (golangci-lint, govulncheck, the Node major), and when the
  Debian base is named by tag rather than digest; `provision.sh` and every `gate-host.sh` run call
  it and stop on drift. Debian packages are not version-pinned: they come from the pinned base's
  suite at build time.
- `provision.sh HOST`: builds the image on HOST over ssh (tagged by the hash of the two files above),
  creates `<root>/{cache,repos,ws,tmp,runs,locks}`, writes `<root>/seccomp.json`, records the tag
  in `<root>/image` and prints each tool's version.
- `seccomp.env`, `seccomp-gate.py`: the container's seccomp profile (see below).
- `gate-hosts.example.json`: the registry's shape. Copy it to `~/.beamfall/gate-hosts.json`
  (or point `BEAMFALL_GATE_HOSTS` at it) and set `ssh` to the host's address.

## Set up a host

The host needs Docker, `flock`, `pgrep`, git and key-based ssh from the Mac as root or as uid 1000 (the
image's gate user, which owns the caches and `/work`), with access to Docker. `provision.sh`
refuses any other account.
The image needs about 3 GB in Docker's image store, plus caches under `root`.

```sh
tools/gate/linux-host/provision.sh tower
```

Run it again after changing `Dockerfile`, `pins.env` or `seccomp.env`.

## Seccomp profile

Core's Linux integration-worker tests run workers under bubblewrap, which creates user namespaces.
Docker's default seccomp profile allows the namespace syscalls only with `CAP_SYS_ADMIN`, so the
gate container runs with its own profile instead: Docker's default (the same rules, re-serialized) plus one rule
allowing `clone`, `mount`, `pivot_root`, `setns`, `umount2` and `unshare` (`seccomp-gate.py`).
Seccomp stays on; the container still has no added capabilities and runs as the gate user, so
these calls take effect only inside a namespace that user owns. That is still more kernel surface
than Docker's default: in its own user namespace the gate user holds namespaced capabilities such
as `CAP_NET_ADMIN`, which reach code (netfilter among it) behind past user-namespace escapes, so
keep the host's kernel patched. Only the gate's own checkouts run there. `script/gate-host.sh`
refuses to run without `<root>/seccomp.json`, when `<root>/seccomp.pin` (written by
`provision.sh`: `SECCOMP_MOBY_TAG`, `SECCOMP_MOBY_SHA256` and the sha256 of `seccomp-gate.py`)
differs from the checkout's, or when the host's Docker is no longer `SECCOMP_MOBY_TAG`;
`provision.sh` refuses such a host too. A change to `seccomp-gate.py` therefore needs a reprovision.

bubblewrap also mounts a fresh `/proc`, which the kernel refuses while Docker over-mounts parts of
the container's `/proc` (`/proc/kcore`, `/proc/sys` and others). The container therefore runs with
`--security-opt systempaths=unconfined` (owner decision, 2026-12-19). The gate user is not root
in the container, so it still cannot write `/proc/sys` or read `/proc/kcore`, but it can read the
world-readable files Docker would otherwise hide, such as `/proc/timer_list`, `/proc/sched_debug`
and parts of `/sys/firmware`.

Unraid's kernel has no Landlock, so the local-inference shim cannot confine there. Core's tests
that need it skip or, for the tree-retirement test, supervise the fixture directly, as on macOS;
the shim's Landlock path is exercised only on a Linux host whose kernel has Landlock.

`provision.sh` fetches the default profile from moby at `SECCOMP_MOBY_COMMIT`, refuses it unless
its sha256 is `SECCOMP_MOBY_SHA256`, and writes the result to the host. Since Docker 29 the profile
lives in the `github.com/moby/profiles` module, which the engine vendors at `SECCOMP_MOBY_PATH`.

When the host's Docker is updated, refresh the pin to that release:

1. `ssh HOST docker version --format '{{.Server.Version}}'` gives the version, say 29.9.0.
2. `git ls-remote https://github.com/moby/moby 'refs/tags/docker-v29.9.0^{}'` gives the commit.
3. Fetch `https://raw.githubusercontent.com/moby/moby/<commit>/<SECCOMP_MOBY_PATH>` (find the path
   with `gh api 'repos/moby/moby/git/trees/<commit>?recursive=1' --jq '.tree[].path' | grep
   'seccomp/default.json'` if it moved), check that `git hash-object` on it equals
   `gh api 'repos/moby/moby/contents/<path>?ref=<commit>' --jq .sha`, and take its `shasum -a 256`.
4. Update `seccomp.env` with the tag, commit, path and sha256, rerun `provision.sh HOST` and check
   that it prints `bwrap: sandbox ok`.

## Gate on it

```sh
script/gate-host.sh run --host tower        # gate HEAD there; the host's steps only, not a verdict
script/gate-host.sh route tower             # route this worktree's `make gate` there
script/gate-host.sh route auto              # ...or to the first free eligible host, else the Mac
script/gate-host.sh route --clear           # back to the Mac
```

A routed `make gate` (and so `corvint-tasks gate run --gate gate`) runs `make gate-linux` on the
host under that host's slot (`gate-slot.py status --host tower`), then the web UI E2E smoke and
the internet-exposure gate (Docker Compose renders the public stack; the host has no Compose) on
the Mac under the Mac's slot, and passes only when both pass for the same tree. Do not wrap a
routed gate in `gate-slot.py -- ...`: that holds the Mac slot for the whole remote run.

Limits:

- Core only. Other repositories gate on the Mac (`script/wsl-android-gate.sh` pre-validates
  Android on wsl-lanes).
- No Docker inside the container. The tone-map and image buildability steps skip when the diff
  cannot reach them (the Mac, with a daemon, always runs them) and fail when it can; gate such a
  change on the Mac.
- Uncommitted changes are refused: the host gates commits.
- A gate that sets `BEAMFALL_WORKSPACE_ROOT`, `BEAMFALL_SIBLINGS_ROOT`, `BEAMFALL_SIBLINGS_MATCH`,
  `GATE_BASE_SHA` or `GATE_HEAD_SHA` (its own workspace, a merge train's own sibling layout or
  scope range) stays on the Mac: a routed
  `make gate` ignores the route, and `run` or `gate` refuse it. `run --host local` gates here even in
  a routed worktree.
- Siblings the gate reads only when present (`beamfall-apple-mobile-tv`, `beamfall-tizen`,
  `beamfall-roku`, `beamfall-webos`, for the App Store firewall and secret scans) are shipped whenever
  the Mac's workspace has them.
- The repo's remote branches are shipped too: the consumer pin check reads them to find a pending
  publication. Local-only branches are not (the pre-push identity hook refuses private authors); a
  publication only they hold reads STALE on the host rather than AHEAD, which fails closed.
- Sibling checkouts in the host's `/work` that the current run did not ship are removed first, so a
  check that reads a sibling only when present sees what the caller has.
- Any `GATE_MODE` other than `normal` stays on the Mac.
- A release gate (`GATE_MODE=release`) is never split: a routed worktree gates it on the Mac, and
  `run` or `gate` refuse it.
- Every run uses the image `provision.sh` builds from the checkout's `Dockerfile` and `pins.env`,
  and refuses a host that still has another; a change to either needs a reprovision.
- Each run starts its checkouts with fresh git metadata (objects come from the read-only mirrors),
  so nothing an earlier gate wrote under `.git` reaches the next one.
- Sibling freshness (CORE-4842) is checked against GitHub on the Mac: each run fetches every
  sibling's GitHub main there, stops if it cannot, and ships it as that repository's `main` on the
  host, which the container's check reads instead of GitHub. Two machines sharing one host can
  overwrite each other's `main` between push and check; the check then fails closed.
- Each run's log stays on the host under `<root>/runs/`.
