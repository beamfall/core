#!/usr/bin/env python3
"""Fast environment precheck for tools/gate/gate-entry.sh (CORE-4788).

Runs before the gate takes the machine-wide slot (script/gate-slot.py), so
missing or broken environment inputs fail in seconds with an actionable fix
command instead of holding the slot for a 60-80 minute cycle.

Checks:
  1. Docker / colima daemon reachable (and Docker Buildx available).
  2. Free disk space above the gate admission threshold (40 GiB default, or
     BEAMFALL_GATE_MIN_FREE_GIB when raised).
  3. node_modules present and matching package-lock.json for every web app the
     gate tests (internal/web/app).
  4. Required sibling repositories (beamfall-web, beamfall-apple,
     beamfall-android) present at ../<repo> (or $BEAMFALL_SIBLINGS_ROOT/<repo>)
     and not behind origin/main.
"""

from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import platform
import shutil
import subprocess
import sys
import tempfile


ROOT = Path(__file__).resolve().parents[2]
GIB = 1 << 30
DEFAULT_MIN_FREE_GIB = 40
MIN_FREE_ENV = "BEAMFALL_GATE_MIN_FREE_GIB"
SIBLINGS_ROOT_ENV = "BEAMFALL_SIBLINGS_ROOT"

# Every web app tested by `make gate`.
WEB_APPS: tuple[str, ...] = ("internal/web/app",)

# Sibling client repositories required by core's cross-repo and
# feature-coverage ratchet steps (matches script/wsl-gate.sh and ADR-0122).
REQUIRED_SIBLINGS: tuple[str, ...] = (
    "beamfall-web",
    "beamfall-apple",
    "beamfall-android",
)

DOCKER_INFO_TIMEOUT_SECONDS = 15
DOCKER_BUILDX_TIMEOUT_SECONDS = 10
GIT_TIMEOUT_SECONDS = 10


def _host_node_platform() -> str:
    override = os.environ.get("BEAMFALL_WEB_DEPS_PLATFORM", "").strip()
    if override:
        return override
    if sys.platform.startswith("linux"):
        return "linux"
    if sys.platform == "darwin":
        return "darwin"
    if sys.platform in ("win32", "cygwin"):
        return "win32"
    return sys.platform


def _host_node_arch() -> str:
    machine = platform.machine().lower()
    if machine in ("arm64", "aarch64"):
        return "arm64"
    if machine in ("x86_64", "amd64"):
        return "x64"
    return machine


def _docker_fix_hint() -> str:
    if sys.platform == "darwin":
        return (
            "colima start && docker context use colima "
            "(or export DOCKER_HOST=unix://$HOME/.colima/default/docker.sock)"
        )
    return "sudo systemctl start docker (or start dockerd)"


def check_docker(
    docker_bin: str | None = None,
    info_timeout: float = DOCKER_INFO_TIMEOUT_SECONDS,
    buildx_timeout: float = DOCKER_BUILDX_TIMEOUT_SECONDS,
) -> list[str]:
    """Verify Docker/colima daemon is reachable and Buildx is available."""
    binary = docker_bin or os.environ.get("BEAMFALL_GATE_PRECHECK_DOCKER_BIN", "docker")
    resolved = shutil.which(binary) if os.sep not in binary else (binary if os.access(binary, os.X_OK) else None)
    if not resolved:
        return [
            f"Docker CLI ({binary!r}) not found in PATH. "
            f"Fix: install Docker/colima and run `{_docker_fix_hint()}`."
        ]

    try:
        info = subprocess.run(
            [resolved, "info"],
            capture_output=True,
            text=True,
            timeout=info_timeout,
            check=False,
        )
    except subprocess.TimeoutExpired:
        return [
            f"Docker daemon did not respond to `docker info` within {info_timeout:g}s. "
            f"Fix: `{_docker_fix_hint()}`."
        ]
    except OSError as exc:
        return [
            f"Docker daemon check failed ({exc}). "
            f"Fix: `{_docker_fix_hint()}`."
        ]

    if info.returncode != 0:
        detail = (info.stderr or info.stdout or "").strip().splitlines()
        reason = detail[0] if detail else f"exit code {info.returncode}"
        return [
            f"Docker/colima daemon is not reachable (`docker info`: {reason}). "
            f"Fix: `{_docker_fix_hint()}`."
        ]

    # Match image-buildability.sh / tonemap_docker_precondition: Buildx plugin.
    buildx_ok = False
    try:
        bx = subprocess.run(
            [resolved, "buildx", "version"],
            capture_output=True,
            text=True,
            timeout=buildx_timeout,
            check=False,
        )
        buildx_ok = bx.returncode == 0
    except (subprocess.TimeoutExpired, OSError):
        buildx_ok = False

    if not buildx_ok:
        standalone = shutil.which("docker-buildx")
        if standalone:
            try:
                bx2 = subprocess.run(
                    [standalone, "version"],
                    capture_output=True,
                    text=True,
                    timeout=buildx_timeout,
                    check=False,
                )
                buildx_ok = bx2.returncode == 0
            except (subprocess.TimeoutExpired, OSError):
                buildx_ok = False

    if not buildx_ok:
        return [
            "Docker Buildx plugin is not available (`docker buildx version` failed). "
            "Fix: `brew install docker-buildx` (macOS) or install the docker-buildx plugin and link it into ~/.docker/cli-plugins."
        ]
    return []


def _required_free_bytes() -> tuple[int | None, str | None]:
    raw = os.environ.get(MIN_FREE_ENV, "").strip()
    if not raw:
        return DEFAULT_MIN_FREE_GIB * GIB, None
    if not raw.isdecimal() or int(raw) < DEFAULT_MIN_FREE_GIB:
        return None, (
            f"{MIN_FREE_ENV}={raw!r} is invalid: it may only raise the "
            f"{DEFAULT_MIN_FREE_GIB} GiB default (whole GiB). "
            f"Fix: unset {MIN_FREE_ENV} or set it to >= {DEFAULT_MIN_FREE_GIB}."
        )
    return int(raw) * GIB, None


def check_disk_space(worktree: Path) -> list[str]:
    """Verify worktree and temp volumes have free space above the gate threshold."""
    required, err = _required_free_bytes()
    if err is not None:
        return [err]
    assert required is not None

    seen_devs: set[int] = set()
    volumes: list[tuple[str, Path]] = []
    errors: list[str] = []
    for label, path in (("worktree", worktree), ("tmp", Path(tempfile.gettempdir()))):
        try:
            dev = path.stat().st_dev
        except OSError as exc:
            errors.append(
                f"Cannot inspect {label} volume {path}: {exc}. "
                f"Fix: verify `{path}` is mounted and readable (`df -h {path}`)."
            )
            continue
        if dev not in seen_devs:
            seen_devs.add(dev)
            volumes.append((label, path))

    for label, path in volumes:
        try:
            stats = os.statvfs(path)
        except OSError as exc:
            errors.append(
                f"Cannot measure free space on {label} volume {path}: {exc}. "
                f"Fix: verify volume health (`df -h {path}`)."
            )
            continue
        available = stats.f_bavail * stats.f_frsize
        if available < required:
            errors.append(
                f"Insufficient free disk space on {label} volume {path}: "
                f"available {available / GIB:.1f} GiB, required {required / GIB:.0f} GiB. "
                f"Fix: free space on that volume (e.g. `df -h {path}`, `git worktree prune`, "
                f"remove old .wt-* worktrees or DerivedData) and rerun."
            )
    return errors


def _npm_list_selects(values: object, target: str) -> bool:
    if not isinstance(values, list) or not values:
        return True
    if f"!{target}" in values:
        return False
    allowed = [item for item in values if isinstance(item, str) and not item.startswith("!")]
    return not allowed or target in allowed


def _web_app_install_problem(app_dir: Path) -> str | None:
    """Return None if node_modules matches package-lock.json, else a reason string."""
    lock_path = app_dir / "package-lock.json"
    if not lock_path.is_file():
        return f"{lock_path} is missing"

    nm_path = app_dir / "node_modules"
    if nm_path.is_symlink() and not nm_path.exists():
        return f"{nm_path} is a broken symlink"
    if not nm_path.exists():
        return f"{nm_path} is missing"

    hidden_path = nm_path / ".package-lock.json"
    try:
        hidden_data = json.loads(hidden_path.read_text(encoding="utf-8"))
        hidden = hidden_data.get("packages") or {}
    except (OSError, json.JSONDecodeError):
        return f"{hidden_path} is missing or unreadable"

    try:
        lock_data = json.loads(lock_path.read_text(encoding="utf-8"))
        locked = lock_data.get("packages") or {}
    except (OSError, json.JSONDecodeError) as exc:
        return f"{lock_path} is unreadable ({exc})"

    pkg_path = app_dir / "package.json"
    if pkg_path.is_file():
        try:
            manifest = json.loads(pkg_path.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError) as exc:
            return f"{pkg_path} is unreadable ({exc})"
        root_entry = locked.get("") or {}
        for field in ("dependencies", "devDependencies", "optionalDependencies", "peerDependencies"):
            want = manifest.get(field) or {}
            have = root_entry.get(field) or {}
            for name in sorted(set(want) | set(have)):
                if want.get(name) != have.get(name):
                    return (
                        f"package.json and package-lock.json disagree on {field}.{name} "
                        f"({want.get(name, 'absent')} vs {have.get(name, 'absent')})"
                    )

    host_platform = _host_node_platform()
    host_arch = _host_node_arch()

    def is_native(entry: dict) -> bool:
        return (
            bool(entry.get("optional"))
            and not entry.get("libc")
            and bool(entry.get("os") or entry.get("cpu"))
            and _npm_list_selects(entry.get("os"), host_platform)
            and _npm_list_selects(entry.get("cpu"), host_arch)
        )

    linux_families: dict[str, bool] = {}
    for key, entry in locked.items():
        if not key.startswith("node_modules/") or not isinstance(entry, dict):
            continue
        native = is_native(entry)
        if host_platform == "linux" and native:
            # Strip trailing -gnu* / -musl* suffix so glibc/musl variants group together.
            family = key
            for marker in ("-gnu", "-musl"):
                idx = family.rfind(marker)
                if idx != -1:
                    family = family[:idx]
                    break
            linux_families[family] = linux_families.get(family, False) or bool(hidden.get(key))

        required = (not entry.get("optional")) or (
            native and (host_platform != "linux" or bool(hidden.get(key)))
        )
        if not required:
            continue

        pkg_name = key[len("node_modules/") :]
        installed = hidden.get(key)
        if installed is None:
            return f"locked package {pkg_name} is not installed"
        if not (app_dir / key / "package.json").is_file():
            return f"locked package {pkg_name} is recorded in .package-lock.json but its directory is missing"
        if installed.get("version") != entry.get("version"):
            return (
                f"locked package {pkg_name} is {installed.get('version')}, "
                f"package-lock.json pins {entry.get('version')}"
            )

    for family, present in sorted(linux_families.items()):
        if not present:
            return f"no native build of {family[len('node_modules/'):]} for this machine is installed"

    return None


def check_web_apps(root: Path, web_apps: tuple[str, ...] = WEB_APPS) -> list[str]:
    """Verify node_modules is present and matches package-lock.json for every gate web app."""
    errors: list[str] = []
    for rel in web_apps:
        app_dir = root / rel
        problem = _web_app_install_problem(app_dir)
        if problem is None:
            continue
        fix = (
            "make web-deps"
            if rel == "internal/web/app"
            else f"npm --prefix {rel} ci --no-audit --no-fund"
        )
        if (app_dir / "node_modules").is_symlink():
            fix = f"refresh the symlink target or remove {rel}/node_modules and run `{fix}`"
        else:
            fix = f"`{fix}` (or `npm --prefix {rel} ci --no-audit --no-fund`)"
        errors.append(f"Web app {rel} dependencies not ready: {problem}. Fix: {fix}.")
    return errors


def _git_run(cwd: Path, args: list[str], timeout: float = GIT_TIMEOUT_SECONDS) -> subprocess.CompletedProcess[str]:
    env = os.environ.copy()
    env["GIT_TERMINAL_PROMPT"] = "0"
    return subprocess.run(
        ["git", *args],
        cwd=cwd,
        env=env,
        capture_output=True,
        text=True,
        timeout=timeout,
        check=False,
    )


def _same_realpath(a: Path, b: Path) -> bool:
    try:
        return a.resolve(strict=True) == b.resolve(strict=True)
    except OSError:
        return False


def check_siblings(
    root: Path,
    siblings_root: Path | None = None,
    required_siblings: tuple[str, ...] = REQUIRED_SIBLINGS,
) -> list[str]:
    """Verify required siblings exist at ../<repo> (or BEAMFALL_SIBLINGS_ROOT) and are not behind origin/main."""
    if siblings_root is None:
        env_root = os.environ.get(SIBLINGS_ROOT_ENV, "").strip()
        base = Path(env_root) if env_root else root.parent
    else:
        base = siblings_root

    layout_fix = (
        "run the gate from a workspace-root worktree, or prepare a fresh-siblings layout with "
        "`script/fresh-siblings.sh` and set `BEAMFALL_SIBLINGS_ROOT=<dir>`"
    )
    errors: list[str] = []
    for name in required_siblings:
        sibling_dir = base / name
        if not sibling_dir.is_dir():
            errors.append(
                f"Required sibling repository {name} is missing at {sibling_dir}. "
                f"Fix: {layout_fix}."
            )
            continue

        try:
            top_res = _git_run(sibling_dir, ["rev-parse", "--show-toplevel"])
        except (subprocess.TimeoutExpired, OSError) as exc:
            errors.append(
                f"Required sibling {name} at {sibling_dir} failed git inspection ({exc}). "
                f"Fix: {layout_fix}."
            )
            continue

        if top_res.returncode != 0 or not _same_realpath(Path(top_res.stdout.strip()), sibling_dir):
            errors.append(
                f"Required sibling {name} at {sibling_dir} is not a git checkout root. "
                f"Fix: {layout_fix}."
            )
            continue

        try:
            origin_ref = _git_run(sibling_dir, ["rev-parse", "--verify", "refs/remotes/origin/main^{commit}"])
        except (subprocess.TimeoutExpired, OSError) as exc:
            errors.append(
                f"Required sibling {name} at {sibling_dir} timed out reading origin/main ({exc}). "
                f"Fix: `script/refresh-siblings.sh` or `script/fresh-siblings.sh`."
            )
            continue

        if origin_ref.returncode != 0:
            # No origin/main ref locally (e.g., offline fixture); sibling-freshness
            # checks against GitHub main next.
            continue

        origin_sha = origin_ref.stdout.strip()
        try:
            ancestor = _git_run(
                sibling_dir,
                ["merge-base", "--is-ancestor", "refs/remotes/origin/main", "HEAD"],
            )
        except (subprocess.TimeoutExpired, OSError) as exc:
            errors.append(
                f"Required sibling {name} at {sibling_dir} timed out checking origin/main ancestry ({exc}). "
                f"Fix: `script/refresh-siblings.sh`."
            )
            continue

        if ancestor.returncode != 0:
            head_res = _git_run(sibling_dir, ["rev-parse", "--short", "HEAD"])
            head_short = head_res.stdout.strip() if head_res.returncode == 0 else "unknown"
            errors.append(
                f"Required sibling {name} at {sibling_dir} is behind origin/main "
                f"(HEAD {head_short}, origin/main {origin_sha[:12]}). "
                f"Fix: `script/refresh-siblings.sh` (or `git -C {sibling_dir} fetch origin && "
                f"git -C {sibling_dir} merge --ff-only origin/main`, or `script/fresh-siblings.sh` "
                f"with `BEAMFALL_SIBLINGS_ROOT`)."
            )
    return errors


def run_precheck(
    root: Path = ROOT,
    *,
    siblings_root: Path | None = None,
    docker_bin: str | None = None,
    web_apps: tuple[str, ...] = WEB_APPS,
    required_siblings: tuple[str, ...] = REQUIRED_SIBLINGS,
) -> list[str]:
    """Run all environment prechecks and return a list of failure messages."""
    errors: list[str] = []
    errors.extend(check_docker(docker_bin=docker_bin))
    errors.extend(check_disk_space(root))
    errors.extend(check_web_apps(root, web_apps=web_apps))
    errors.extend(check_siblings(root, siblings_root=siblings_root, required_siblings=required_siblings))
    return errors


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Gate environment precheck (CORE-4788).")
    parser.add_argument("--root", type=Path, default=ROOT, help="Core checkout root.")
    args = parser.parse_args(argv)

    root = args.root.resolve()
    errors = run_precheck(root)
    if errors:
        print(
            "gate-precheck: FAILED before taking the gate slot — fix the missing environment inputs below and rerun:",
            file=sys.stderr,
        )
        for item in errors:
            print(f"  - {item}", file=sys.stderr)
        return 1
    print("gate-precheck: OK (docker, disk, web deps, siblings)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
