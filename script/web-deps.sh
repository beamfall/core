#!/usr/bin/env bash
# CORE-4736: restore the locked web dependencies before their first consumer.
#
# `make gate` runs web-ui-e2e-runner-test before gate-entry, and that target
# imports packages from internal/web/app/node_modules (playwright-core among
# them). A clean worktree has no install, so the gate died on
# ERR_MODULE_NOT_FOUND minutes in. This installs from package-lock.json when the
# tree is missing or stale and reuses a matching install untouched.
#
# Stale means package.json declares dependencies the lockfile root does not
# record, a locked non-optional package is absent (no record in npm's hidden
# lockfile node_modules/.package-lock.json, or no directory), or an installed
# version differs from the lockfile. An optional package counts only when it is
# a native binary for this machine: os/cpu fields select it and it names no
# libc. npm records other platforms' binaries without directories, and optional
# packages pulled in by those carry no os/cpu fields at all. On Linux the
# lockfile carries no libc, so glibc and musl builds look alike and npm installs
# only one: there a recorded binary is checked, and each package's builds for
# this machine (names alike once a -gnu*/-musl* suffix is dropped) need at least
# one installed. The package.json
# comparison keeps `npm ci`'s lock verification on the reuse path: drift is
# stale, so `npm ci` runs and refuses the lockfile that disagrees.
#
# A symlinked node_modules is someone else's install (shared worktree layouts),
# so a stale one is reported, never rewritten.
#
# This runs before gate-entry takes the gate locks, so two gates in one checkout
# could both run `npm ci` and delete files under each other. The check and the
# install hold an exclusive per-worktree lock, so concurrent web-deps runs
# install once and the waiter reuses the result. It does not cover other npm
# installs or a consumer already running against a stale tree.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
APP="${BEAMFALL_WEB_DEPS_APP:-$ROOT/internal/web/app}"
NPM="${BEAMFALL_WEB_DEPS_NPM:-npm}"

if [[ -z "${BEAMFALL_WEB_DEPS_LOCKED:-}" ]]; then
  lock="${BEAMFALL_WEB_DEPS_LOCK:-}"
  if [[ -z "$lock" ]]; then
    # Per worktree when there is git; otherwise one lock per checkout path.
    if gitdir="$(git -C "$ROOT" rev-parse --absolute-git-dir 2>/dev/null)"; then
      lock="$gitdir/web-deps.lock"
    else
      lock="${TMPDIR:-/tmp}/beamfall-web-deps-$(printf '%s' "$APP" | cksum | cut -d' ' -f1).lock"
    fi
  fi
  # macOS has no flock(1): hold the lock on an inherited descriptor and re-exec.
  exec python3 -c '
import fcntl, os, sys
fd = os.open(sys.argv[1], os.O_CREAT | os.O_RDWR, 0o600)
fcntl.flock(fd, fcntl.LOCK_EX)
os.set_inheritable(fd, True)
os.environ["BEAMFALL_WEB_DEPS_LOCKED"] = "1"
os.execvp(sys.argv[2], sys.argv[2:])
' "$lock" "$0" "$@"
fi

# Prints "fresh", or "stale: <reason>" for an install that does not match.
install_state() {
  node - "$APP" <<'JS'
const fs = require("node:fs");
const path = require("node:path");
const app = process.argv[2];
const read = (file) => JSON.parse(fs.readFileSync(path.join(app, file), "utf8"));
let hidden;
try {
  hidden = read("node_modules/.package-lock.json").packages ?? {};
} catch {
  console.log("stale: node_modules/.package-lock.json is missing or unreadable");
  process.exit(0);
}
const locked = read("package-lock.json").packages ?? {};
if (fs.existsSync(path.join(app, "package.json"))) {
  const manifest = read("package.json");
  const root = locked[""] ?? {};
  for (const field of ["dependencies", "devDependencies", "optionalDependencies", "peerDependencies"]) {
    const want = manifest[field] ?? {};
    const have = root[field] ?? {};
    const keys = new Set([...Object.keys(want), ...Object.keys(have)]);
    for (const name of keys) {
      if (want[name] !== have[name]) {
        console.log(`stale: package.json and the lockfile root disagree: ${field}.${name} is ${want[name] ?? "absent"} in package.json, ${have[name] ?? "absent"} in package-lock.json (regenerate the lockfile)`);
        process.exit(0);
      }
    }
  }
}
// npm's os/cpu lists: plain names allow, "!name" excludes.
const selects = (list, value) => {
  if (!Array.isArray(list) || list.length === 0) return true;
  if (list.includes(`!${value}`)) return false;
  const allowed = list.filter((item) => !item.startsWith("!"));
  return allowed.length === 0 || allowed.includes(value);
};
// BEAMFALL_WEB_DEPS_PLATFORM exists for script/web-deps_test.sh only.
const platform = process.env.BEAMFALL_WEB_DEPS_PLATFORM || process.platform;
const native = (entry) =>
  Boolean(entry.optional) && !entry.libc && Boolean(entry.os || entry.cpu) &&
  selects(entry.os, platform) && selects(entry.cpu, process.arch);
const required = (key, entry) =>
  !entry.optional || (native(entry) && (platform !== "linux" || Boolean(hidden[key])));
const builds = new Map();
for (const [key, entry] of Object.entries(locked)) {
  if (!key.startsWith("node_modules/")) continue;
  if (platform === "linux" && native(entry)) {
    const family = key.replace(/-(gnu|musl)[a-z0-9]*$/, "");
    builds.set(family, (builds.get(family) ?? false) || Boolean(hidden[key]));
  }
  if (!required(key, entry)) continue;
  const installed = hidden[key];
  // npm's record outlives a package directory deleted after the install.
  if (installed && !fs.existsSync(path.join(app, key, "package.json"))) {
    console.log(`stale: ${key.slice("node_modules/".length)} is recorded but its directory is missing`);
    process.exit(0);
  }
  if (!installed) {
    console.log(`stale: ${key.slice("node_modules/".length)} is locked but not installed`);
    process.exit(0);
  }
  if (installed.version !== entry.version) {
    console.log(
      `stale: ${key.slice("node_modules/".length)} is ${installed.version}, lockfile pins ${entry.version}`,
    );
    process.exit(0);
  }
}
for (const [family, installed] of builds) {
  if (!installed) {
    console.log(`stale: no build of ${family.slice("node_modules/".length)} for this machine is installed`);
    process.exit(0);
  }
}
console.log("fresh");
JS
}

if [[ ! -f "$APP/package-lock.json" ]]; then
  echo "web-deps: $APP/package-lock.json is missing" >&2
  exit 1
fi

if [[ -L "$APP/node_modules" && ! -e "$APP/node_modules" ]]; then
  echo "web-deps: $APP/node_modules is a symlink to a shared install that does not exist" >&2
  echo "web-deps: restore that install, or remove the link so this checkout installs its own" >&2
  exit 1
fi

if [[ -e "$APP/node_modules" ]]; then
  state="$(install_state)"
  if [[ "$state" == fresh ]]; then
    echo "web-deps: reusing locked install"
    exit 0
  fi
  if [[ -L "$APP/node_modules" ]]; then
    echo "web-deps: $APP/node_modules is a symlink to a shared install that is ${state}" >&2
    echo "web-deps: refresh that install, or remove the link so this checkout installs its own" >&2
    exit 1
  fi
  echo "web-deps: ${state}; reinstalling from package-lock.json"
else
  echo "web-deps: no install; installing from package-lock.json"
fi

# --include=dev and --include=optional: NODE_ENV=production or an omit setting
# would leave the gate's tools or this machine's native binaries out.
"$NPM" --prefix "$APP" ci --include=dev --include=optional --no-audit --no-fund

state="$(install_state)"
if [[ "$state" != fresh ]]; then
  echo "web-deps: install still ${state} after npm ci" >&2
  exit 1
fi
echo "web-deps: installed locked dependencies"
