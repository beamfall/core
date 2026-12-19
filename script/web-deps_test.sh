#!/usr/bin/env bash
# CORE-4736: script/web-deps.sh installs locked web packages when the install is
# missing or stale, reuses a matching one, and never rewrites a shared symlink.
# A stand-in npm records each call and writes the install a real `npm ci` would.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/web-deps-test.XXXXXX")"
trap 'rm -rf "$TMP"' EXIT INT TERM

fail() { echo "web-deps_test: $*" >&2; exit 1; }

NPM_LOG="$TMP/npm.log"
FAKE_NPM="$TMP/npm"
cat >"$FAKE_NPM" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >>"$NPM_LOG"
[[ "$1" == --prefix && "$3" == ci ]] || { echo "unexpected npm call: $*" >&2; exit 2; }
[[ "${FAKE_NPM_FAIL:-}" == 1 ]] && { echo "npm ci: lockfile out of sync" >&2; exit 1; }
sleep "${FAKE_NPM_SLEEP:-0}"
app="$2"
rm -rf "$app/node_modules"
mkdir -p "$app/node_modules"
# npm's hidden lockfile lists what is installed: everything locked for this platform.
node -e '
const fs = require("node:fs");
const lock = JSON.parse(fs.readFileSync(process.argv[1] + "/package-lock.json", "utf8"));
const packages = {};
for (const [k, v] of Object.entries(lock.packages)) {
  if (!k.startsWith("node_modules/") || v.optional) continue;
  packages[k] = { version: v.version };
  fs.mkdirSync(process.argv[1] + "/" + k, { recursive: true });
  fs.writeFileSync(process.argv[1] + "/" + k + "/package.json", "{}");
}
fs.writeFileSync(process.argv[1] + "/node_modules/.package-lock.json", JSON.stringify({ packages }));
' "$app"
SH
chmod +x "$FAKE_NPM"
export NPM_LOG
export BEAMFALL_WEB_DEPS_LOCK="$TMP/web-deps.lock"

new_app() {  # new_app <dir>: a lockfile with one required and one optional package
  mkdir -p "$1"
  cat >"$1/package-lock.json" <<'JSON'
{"lockfileVersion":3,"packages":{"":{"name":"app"},
 "node_modules/playwright-core":{"version":"1.50.0"},
 "node_modules/fsevents":{"version":"2.3.3","optional":true}}}
JSON
}

run() {  # run <app> -> sets RC, output in $TMP/out
  : >"$NPM_LOG"
  set +e
  BEAMFALL_WEB_DEPS_APP="$1" BEAMFALL_WEB_DEPS_NPM="$FAKE_NPM" \
    "$ROOT/script/web-deps.sh" >"$TMP/out" 2>&1
  RC=$?
  set -e
}

npm_calls() { wc -l <"$NPM_LOG" | tr -d ' '; }

# Clean checkout: no node_modules, so npm ci runs once.
APP="$TMP/clean"
new_app "$APP"
run "$APP"
[[ "$RC" -eq 0 ]] || { cat "$TMP/out" >&2; fail "clean install failed"; }
[[ "$(npm_calls)" -eq 1 ]] || fail "clean checkout must run npm ci once"
grep -q -- '--prefix .* ci --include=dev --include=optional --no-audit --no-fund' "$NPM_LOG" || fail "install must be npm ci"

# Warm install: reused, npm never runs. A missing optional package is fine.
run "$APP"
[[ "$RC" -eq 0 && "$(npm_calls)" -eq 0 ]] || fail "matching install must be reused without npm"
grep -q 'reusing locked install' "$TMP/out" || fail "reuse must be reported"

# Stale version: reinstalled from the lockfile.
node -e 'const f=process.argv[1];const j=require(f);j.packages["node_modules/playwright-core"].version="1.49.0";require("fs").writeFileSync(f,JSON.stringify(j))' \
  "$APP/node_modules/.package-lock.json"
run "$APP"
[[ "$RC" -eq 0 && "$(npm_calls)" -eq 1 ]] || fail "stale version must reinstall"
grep -q 'playwright-core is 1.49.0, lockfile pins 1.50.0' "$TMP/out" || fail "stale version must be named"

# Missing package (a partial install): reinstalled.
echo '{"packages":{}}' >"$APP/node_modules/.package-lock.json"
run "$APP"
[[ "$RC" -eq 0 && "$(npm_calls)" -eq 1 ]] || fail "missing locked package must reinstall"
grep -q 'playwright-core is locked but not installed' "$TMP/out" || fail "missing package must be named"

# A package directory deleted after the install, its record intact: reinstalled.
rm -rf "$APP/node_modules/playwright-core"
run "$APP"
[[ "$RC" -eq 0 && "$(npm_calls)" -eq 1 ]] || fail "deleted package directory must reinstall"
grep -q 'playwright-core is recorded but its directory is missing' "$TMP/out" || fail "deleted directory must be named"
[[ -f "$APP/node_modules/playwright-core/package.json" ]] || fail "reinstall must restore the package"

# Two concurrent runs on a clean checkout: one installs, the other waits and reuses.
CONC="$TMP/concurrent"
new_app "$CONC"
: >"$NPM_LOG"
pids=()
for n in 1 2; do
  FAKE_NPM_SLEEP=1 BEAMFALL_WEB_DEPS_APP="$CONC" BEAMFALL_WEB_DEPS_NPM="$FAKE_NPM" \
    "$ROOT/script/web-deps.sh" >"$TMP/conc$n.out" 2>&1 &
  pids+=("$!")
done
# Wait on process IDs: a job spec can vanish once its job is reaped.
wait "${pids[0]}" || fail "first concurrent run failed"
wait "${pids[1]}" || fail "second concurrent run failed"
[[ "$(npm_calls)" -eq 1 ]] || fail "concurrent runs must install once, got $(npm_calls)"
# grep reads both files itself: piped from cat under pipefail, an early match
# could end grep before cat wrote the second file, failing the pipeline on SIGPIPE.
grep -q 'reusing locked install' "$TMP/conc1.out" "$TMP/conc2.out" \
  || fail "the waiting run must reuse the finished install"

# node_modules without npm's hidden lockfile: not trusted, reinstalled.
rm "$APP/node_modules/.package-lock.json"
run "$APP"
[[ "$RC" -eq 0 && "$(npm_calls)" -eq 1 ]] || fail "install without hidden lockfile must reinstall"

# Lock verification stays with npm ci: its refusal fails the step.
rm -rf "$APP/node_modules"
: >"$NPM_LOG"
set +e
FAKE_NPM_FAIL=1 BEAMFALL_WEB_DEPS_APP="$APP" BEAMFALL_WEB_DEPS_NPM="$FAKE_NPM" \
  "$ROOT/script/web-deps.sh" >"$TMP/out" 2>&1
RC=$?
set -e
[[ "$RC" -ne 0 ]] || fail "an npm ci refusal must fail the step"

# Shared symlinked install: reused when it matches, never rewritten when stale.
SHARED="$TMP/shared"
new_app "$SHARED"
run "$SHARED"
LINKED="$TMP/linked"
new_app "$LINKED"
ln -s "$SHARED/node_modules" "$LINKED/node_modules"
run "$LINKED"
[[ "$RC" -eq 0 && "$(npm_calls)" -eq 0 ]] || fail "matching shared install must be reused"
node -e 'const f=process.argv[1];const j=require(f);j.packages["node_modules/playwright-core"].version="1.51.0";require("fs").writeFileSync(f,JSON.stringify(j))' \
  "$LINKED/package-lock.json"
run "$LINKED"
[[ "$RC" -ne 0 && "$(npm_calls)" -eq 0 ]] || fail "stale shared install must be refused without npm"
grep -q 'symlink to a shared install' "$TMP/out" || fail "symlink refusal must say why"
[[ -f "$SHARED/node_modules/.package-lock.json" ]] || fail "shared install was modified"

# A dangling shared link: refused, never installed through.
DANGLING="$TMP/dangling"
new_app "$DANGLING"
ln -s "$TMP/no-such-install" "$DANGLING/node_modules"
run "$DANGLING"
[[ "$RC" -ne 0 && "$(npm_calls)" -eq 0 ]] || fail "dangling shared link must be refused without npm"
grep -q 'shared install that does not exist' "$TMP/out" || fail "dangling link refusal must say why"
[[ ! -e "$TMP/no-such-install" ]] || fail "dangling link target was created"

# Outside git with no lock override: falls back to a temp lock and still works.
NOGIT="$TMP/nogit"
mkdir -p "$NOGIT/script"
/bin/cp -f "$ROOT/script/web-deps.sh" "$NOGIT/script/"
new_app "$NOGIT/app"
: >"$NPM_LOG"
(unset BEAMFALL_WEB_DEPS_LOCK; TMPDIR="$TMP" GIT_CEILING_DIRECTORIES="$TMP" BEAMFALL_WEB_DEPS_APP="$NOGIT/app" \
  BEAMFALL_WEB_DEPS_NPM="$FAKE_NPM" "$NOGIT/script/web-deps.sh") >"$TMP/out" 2>&1 \
  || fail "a checkout without git must still install: $(cat "$TMP/out")"
[[ "$(npm_calls)" -eq 1 ]] || fail "no-git install must run npm once"
ls "$TMP"/beamfall-web-deps-*.lock >/dev/null 2>&1 || fail "no-git run must lock under TMPDIR"

# Optional packages for other platforms recorded without a directory: still fresh.
OPT="$TMP/optional"
new_app "$OPT"
run "$OPT"
node -e 'const f=process.argv[1];const j=require(f);j.packages["node_modules/fsevents"]={version:"2.3.3",optional:true};require("fs").writeFileSync(f,JSON.stringify(j))' \
  "$OPT/node_modules/.package-lock.json"
run "$OPT"
[[ "$RC" -eq 0 && "$(npm_calls)" -eq 0 ]] || fail "a recorded optional package without a directory must not be stale"

# An optional binary for this machine is required: its deletion is stale.
node -e '
const f=process.argv[1];const j=require(f);
j.packages["node_modules/@native/here"]={version:"1.0.0",optional:true,os:[process.platform],cpu:[process.arch]};
j.packages["node_modules/@native/elsewhere"]={version:"1.0.0",optional:true,os:["!"+process.platform]};
require("fs").writeFileSync(f,JSON.stringify(j))' "$OPT/package-lock.json"
node -e '
const fs=require("fs");const app=process.argv[1];const f=app+"/node_modules/.package-lock.json";const j=require(f);
j.packages["node_modules/@native/here"]={version:"1.0.0",optional:true};
j.packages["node_modules/@native/elsewhere"]={version:"1.0.0",optional:true};
fs.mkdirSync(app+"/node_modules/@native/here",{recursive:true});fs.writeFileSync(app+"/node_modules/@native/here/package.json","{}");
fs.writeFileSync(f,JSON.stringify(j))' "$OPT"
run "$OPT"
[[ "$RC" -eq 0 && "$(npm_calls)" -eq 0 ]] || fail "an installed native binary and an absent foreign one must be fresh"
rm -rf "$OPT/node_modules/@native/here"
FAKE_NPM_FAIL=1 run "$OPT"
grep -q '@native/here is recorded but its directory is missing' "$TMP/out" || fail "a deleted native binary must be stale"
# An install made without optional packages (omit=optional) never recorded the
# binary; outside Linux that is still stale.
if [[ "$(uname -s)" != Linux ]]; then
  node -e 'const f=process.argv[1];const j=require(f);delete j.packages["node_modules/@native/here"];require("fs").writeFileSync(f,JSON.stringify(j))' \
    "$OPT/node_modules/.package-lock.json"
  FAKE_NPM_FAIL=1 run "$OPT"
  grep -q '@native/here is locked but not installed' "$TMP/out" || fail "an omitted native binary must be stale"
fi
# Linux: glibc and musl builds look alike in the lockfile, so one installed
# build of each package for this machine is enough and none is stale.
node -e '
const f=process.argv[1];const j=require(f);
// Start from no other native fixture: on a Linux host @native/here is one too.
delete j.packages["node_modules/@native/here"];delete j.packages["node_modules/@native/elsewhere"];
j.packages["node_modules/@native/tool-linux"]={version:"1.0.0",optional:true,os:["linux"],cpu:[process.arch]};
j.packages["node_modules/@native/tool-linux-musl"]={version:"1.0.0",optional:true,os:["linux"],cpu:[process.arch]};
require("fs").writeFileSync(f,JSON.stringify(j))' "$OPT/package-lock.json"
BEAMFALL_WEB_DEPS_PLATFORM=linux FAKE_NPM_FAIL=1 run "$OPT"
grep -q 'no build of @native/tool-linux for this machine is installed' "$TMP/out" || fail "a Linux install with no native build must be stale"
node -e '
const fs=require("fs");const app=process.argv[1];const f=app+"/node_modules/.package-lock.json";const j=require(f);
j.packages["node_modules/@native/tool-linux-musl"]={version:"1.0.0",optional:true};
fs.mkdirSync(app+"/node_modules/@native/tool-linux-musl",{recursive:true});fs.writeFileSync(app+"/node_modules/@native/tool-linux-musl/package.json","{}");
fs.writeFileSync(f,JSON.stringify(j))' "$OPT"
: >"$NPM_LOG"
BEAMFALL_WEB_DEPS_PLATFORM=linux run "$OPT"
[[ "$RC" -eq 0 && "$(npm_calls)" -eq 0 ]] || fail "one installed Linux build must be fresh"
node -e 'const f=process.argv[1];const j=require(f);delete j.packages["node_modules/@native/tool-linux"];delete j.packages["node_modules/@native/tool-linux-musl"];require("fs").writeFileSync(f,JSON.stringify(j))' \
  "$OPT/package-lock.json"
# Drop the native entries again so the fake npm can rebuild the install.
node -e 'const f=process.argv[1];const j=require(f);delete j.packages["node_modules/@native/here"];delete j.packages["node_modules/@native/elsewhere"];require("fs").writeFileSync(f,JSON.stringify(j))' \
  "$OPT/package-lock.json"
run "$OPT"
[[ "$RC" -eq 0 ]] || fail "rebuild after native case failed"

# A lockfile bump on an owned install: reinstalled.
node -e 'const f=process.argv[1];const j=require(f);j.packages["node_modules/playwright-core"].version="1.52.0";require("fs").writeFileSync(f,JSON.stringify(j))' \
  "$OPT/package-lock.json"
run "$OPT"
[[ "$RC" -eq 0 && "$(npm_calls)" -eq 1 ]] || fail "a lockfile bump must reinstall"

# package.json drift from the lockfile root: stale, so npm ci runs and refuses it.
DRIFT="$TMP/drift"
new_app "$DRIFT"
node -e 'const f=process.argv[1];const j=require(f);j.packages[""].devDependencies={"playwright-core":"1.50.0"};require("fs").writeFileSync(f,JSON.stringify(j))' \
  "$DRIFT/package-lock.json"
echo '{"name":"app","devDependencies":{"playwright-core":"1.50.0"}}' >"$DRIFT/package.json"
run "$DRIFT"
run "$DRIFT"
[[ "$RC" -eq 0 && "$(npm_calls)" -eq 0 ]] || fail "matching package.json must reuse the install"
echo '{"name":"app","devDependencies":{"playwright-core":"1.51.0"}}' >"$DRIFT/package.json"
: >"$NPM_LOG"
set +e
FAKE_NPM_FAIL=1 BEAMFALL_WEB_DEPS_APP="$DRIFT" BEAMFALL_WEB_DEPS_NPM="$FAKE_NPM" \
  "$ROOT/script/web-deps.sh" >"$TMP/out" 2>&1
RC=$?
set -e
[[ "$RC" -ne 0 && "$(npm_calls)" -eq 1 ]] || fail "package.json drift must reach npm ci and fail"
grep -q 'devDependencies.playwright-core is 1.51.0 in package.json' "$TMP/out" || fail "drift must be named"
grep -q -- '--include=dev --include=optional' "$NPM_LOG" || fail "npm ci must include dev and optional dependencies"

# No lockfile: refuse.
mkdir -p "$TMP/nolock"
run "$TMP/nolock"
[[ "$RC" -ne 0 && "$(npm_calls)" -eq 0 ]] || fail "missing package-lock.json must be refused"

echo "web-deps test: passed"
