#!/usr/bin/env bash
# The `-race` test tiers (ADR-0121 §3 remediation, TEST-CORE-1).
#
# The race detector requires CGO_ENABLED=1 and a C toolchain, and inflates
# wall time ~20x. The two heaviest core packages (internal/graph, internal/store)
# time out under `-race` (~606s vs ~30s), so we split the work into two tiers:
#
#   short  — the in-gate subset. With GATE_DIFF_BASE, `-race -short` covers
#            changed Go packages plus their reverse dependencies. Without a
#            usable diff it covers every race-relevant package, excluding the
#            known-slow graph/store tier and generated web embed shim. Hot
#            packages run a concurrency-relevant slice unless directly changed,
#            in which case their full -race -short suite runs separately at
#            -p 1 with a measured 3600-second package ceiling.
#            Fast enough to run on every autonomous merge, and
#            it INCLUDES the deliberately-racy RED-proving fixture (internal/racefixture)
#            so the gate proves the detector is live.
#   prove  — runs only the racy fixture, with the same build flags. It must fail:
#            `make race-prove` requires a race report from each of its tests.
#   full   — the nightly tier. `-race ./...` over everything, with a raised
#            per-package timeout and capped -p/-parallel so graph/store finish.
#   full-lane — one part of the hosted full race matrix.
#
# Usage: script/race-test.sh {short|prove|full|full-lane graph|full-lane store|full-lane other}
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

# Packages excluded from the full-tree in-gate race tier. In diff scope, a
# directly changed excluded package is promoted to its full -race -short suite.
RACE_SHORT_EXCLUDED_PKGS=(
  github.com/beamfall/core/internal/graph
  github.com/beamfall/core/internal/store
  github.com/beamfall/core/internal/web
)

# Third-party code built without race instrumentation, on every `go test -race`
# command below (CORE-4955). sqlite/lib is SQLite translated from C: with
# instrumentation, each fresh test database takes over ten seconds to open. The
# wazevo packages are wazero's compiler. Core, the Go SQLite driver and
# modernc.org/libc, which holds real Go synchronization, stay instrumented.
# checkptr, which -race turns on, is off for all of them: translated C does its
# own pointer arithmetic, so those checks cost time and say nothing about Core.
# `make race-prove` proves that a race through the driver is still caught.
RACE_BUILD_FLAGS=(
  '-gcflags=modernc.org/sqlite/lib=-race=false -d=checkptr=0'
  '-gcflags=modernc.org/libc=-d=checkptr=0'
  '-gcflags=github.com/tetratelabs/wazero/internal/engine/wazevo/backend/...=-race=false -d=checkptr=0'
  '-gcflags=github.com/tetratelabs/wazero/internal/engine/wazevo/ssa=-race=false -d=checkptr=0'
)

RACE_SHORT_HOT_PKGS=(
  github.com/beamfall/core/internal/app
  github.com/beamfall/core/internal/server
  github.com/beamfall/core/internal/mediahttp
  github.com/beamfall/core/internal/playback
  github.com/beamfall/core/internal/scan
  github.com/beamfall/core/internal/pairing
)

RACE_SHORT_HOT_TESTS='^(TestEventStreamTerminatesOnDeviceRevocation|TestHLSPrecomputedRenditionGatesSegmentAndRange|TestCanDirectPlayRichProfile|TestPrecomputeConcurrentAdmissionNeverExceedsBudget|TestPrecomputeCancellationCleansStagingAndReleasesReservation|TestPrecomputeDiskFullCleansStagingAndReleasesReservation|TestPrecomputeRejectsIncompleteArtifactBeforePublication|TestPrecomputeRejectsPlaylistWithMissingReferencedSegment|TestPrecomputeReplacementFencesStalePublisher|TestPrecomputeInputGenerationChangeCannotPublish|TestPrecomputeAtomicPublicationRejectsReplacedInput|TestSweepPrecomputeResidueRecoversCrashWithoutDeletingReadyGeneration|TestScanJobHandlerYieldsCheckpointAndResumes|TestBootstrapRejectsConcurrentDoubleSubmit|TestRunShutdownCancelsBlockingJobAtDrainBound|TestRunShutdownLetsFastJobDrainWithoutCancellation|TestRunShutdownRepeatedlyJoinsWorkers|TestShutdownSequenceStopsClaimsBeforeCancelJoinCheckpointAndStoreClose|TestDrainBackgroundJobsDrainsQueueInOneTickWindow|TestJobClaimerStartupBacklogRunsImmediatelyAndCancels|TestIntegrationManagerDeactivateCancelsInFlightWorkerAndReports|TestScanScheduleSpecAbortsWhenSchedulerContextCanceled)$'

race_short_diff_scope() { # <work-dir> <discovered-output> <changed-output>
  # On fallback (return 1), RACE_SHORT_FALLBACK_REASON says why full scope ran.
  local work_dir="$1" discovered_file="$2" changed_file="$3"
  local requested_base="${GATE_DIFF_BASE:-}" requested_head="${GATE_DIFF_HEAD:-HEAD}"
  local base_sha head_sha path metadata_file metadata_fields changed_paths_file reason_file
  local scope_status=0
  RACE_SHORT_FALLBACK_REASON="GATE_DIFF_BASE unset"
  [ -n "$requested_base" ] || return 1

  RACE_SHORT_FALLBACK_REASON="diff base or head is not a commit"
  base_sha="$(git rev-parse --verify "$requested_base^{commit}" 2>/dev/null)" || return 1
  head_sha="$(git rev-parse --verify "$requested_head^{commit}" 2>/dev/null)" || return 1
  RACE_SHORT_FALLBACK_REASON="diff base $base_sha is not an ancestor of head $head_sha"
  git merge-base --is-ancestor "$base_sha" "$head_sha" 2>/dev/null || return 1
  RACE_DIFF_BASE_SHA="$base_sha"
  RACE_DIFF_HEAD_SHA="$head_sha"
  changed_paths_file="$work_dir/changed-paths.txt"
  # --no-renames lists both sides of a rename, so a moved file still selects
  # the package it left.
  RACE_SHORT_FALLBACK_REASON="git diff failed"
  git diff --no-renames --name-only "$base_sha" "$head_sha" >"$changed_paths_file" 2>/dev/null || return 1
  RACE_SHORT_FALLBACK_REASON="diff has no changed paths"
  [ -s "$changed_paths_file" ] || return 1

  while IFS= read -r path; do
    case "$path" in
      go.mod|go.sum|go.work|Makefile|tools/gate/*|script/race-test.sh)
        RACE_SHORT_FALLBACK_REASON="diff changes race-scope input $path"
        return 1
        ;;
    esac
  done <"$changed_paths_file"

  # Enumerate the complete test dependency graph and collect the package
  # fields used for reverse dependencies and embed checks in the same pass.
  metadata_file="$work_dir/package-metadata.json"
  metadata_fields='Dir,ImportPath,ForTest,Deps,DepOnly,EmbedFiles,TestEmbedFiles,XTestEmbedFiles,EmbedPatterns,TestEmbedPatterns,XTestEmbedPatterns'
  RACE_SHORT_FALLBACK_REASON="go list test dependency metadata failed"
  go list -deps -test "-json=$metadata_fields" ./... >"$metadata_file" 2>/dev/null || return 1

  reason_file="$work_dir/fallback-reason.txt"
  python3 - "$PWD" "$metadata_file" "$changed_paths_file" \
    "$changed_file" "$discovered_file" "$reason_file" <<'PY' || scope_status=$?
import fnmatch
import json
import os
import sys

root, metadata_path, paths_path, changed_out, closure_out, reason_out = sys.argv[1:]
decoder = json.JSONDecoder()
raw = open(metadata_path, encoding="utf-8").read()
records = []
offset = 0
while offset < len(raw):
    while offset < len(raw) and raw[offset].isspace():
        offset += 1
    if offset == len(raw):
        break
    record, offset = decoder.raw_decode(raw, offset)
    records.append(record)

normal = {}
test_deps = {}
embedded = set()
embed_roots = []
for record in records:
    import_path = record.get("ImportPath", "")
    for_test = record.get("ForTest", "")
    if for_test:
        test_deps.setdefault(for_test, set()).update(record.get("Deps", []))
        continue
    if record.get("DepOnly") or not import_path or import_path.endswith(".test") or " [" in import_path:
        continue
    directory = record.get("Dir", "")
    if not directory:
        continue
    rel_dir = os.path.relpath(directory, root)
    normal[import_path] = (rel_dir, set(record.get("Deps", [])))
    for key in ("EmbedFiles", "TestEmbedFiles", "XTestEmbedFiles"):
        for name in record.get(key, []):
            embedded.add(os.path.normpath(os.path.join(rel_dir, name)))
    # Patterns also cover embedded files the diff deleted, which no longer
    # appear in EmbedFiles. Glob matching may over-match; that stays sound.
    for key in ("EmbedPatterns", "TestEmbedPatterns", "XTestEmbedPatterns"):
        for pattern in record.get(key, []):
            pattern = pattern.split(":", 1)[1] if pattern.startswith("all:") else pattern
            embed_roots.append(os.path.normpath(os.path.join(rel_dir, pattern)))

def is_embed_input(path):
    path = os.path.normpath(path)
    return path in embedded or any(
        path == embed_root or path.startswith(embed_root + os.sep) or
        fnmatch.fnmatchcase(path, embed_root)
        for embed_root in embed_roots
    )

def fall_back(status, reason):
    with open(reason_out, "w", encoding="utf-8") as output:
        output.write(reason)
    raise SystemExit(status)

paths = [line.strip() for line in open(paths_path, encoding="utf-8") if line.strip()]
for path in paths:
    if (not path.endswith(".go") or os.path.basename(path).endswith("_test.go")) and is_embed_input(path):
        fall_back(4, f"diff changes go:embed input {path}")

go_paths = [path for path in paths if path.endswith(".go")]
go_dirs = {os.path.dirname(path) or "." for path in go_paths}
prod_go_dirs = {
    os.path.dirname(path) or "."
    for path in go_paths
    if not os.path.basename(path).endswith("_test.go")
}
changed = sorted(
    import_path for import_path, (rel_dir, _) in normal.items() if rel_dir in go_dirs
)
if go_dirs and not changed:
    fall_back(5, "changed Go files outside any listed package: " +
              " ".join(sorted(go_dirs)))

changed_set = set(changed)
prod_changed_set = {
    import_path for import_path, (rel_dir, _) in normal.items() if rel_dir in prod_go_dirs
}

closure = []
for import_path, (_, deps) in normal.items():
    combined_deps = deps | test_deps.get(import_path, set())
    if import_path in changed_set or combined_deps & prod_changed_set:
        closure.append(import_path)
closure.sort()

with open(changed_out, "w", encoding="utf-8") as output:
    output.writelines(f"{package}\n" for package in changed)
with open(closure_out, "w", encoding="utf-8") as output:
    output.writelines(f"{package}\n" for package in closure)
PY
  if [ "$scope_status" -ne 0 ]; then
    RACE_SHORT_FALLBACK_REASON="package selection failed (status $scope_status)"
    [ ! -s "$reason_file" ] || RACE_SHORT_FALLBACK_REASON="$(<"$reason_file")"
    return 1
  fi
  RACE_SHORT_FALLBACK_REASON=""
}

# Confirm the C toolchain the race detector needs (CGO). Fail loud and early
# rather than emit a confusing linker error mid-build.
require_c_toolchain() {
  if ! go env CC >/dev/null 2>&1 || [ -z "$(go env CC)" ]; then
    echo "ERROR: race detector needs CGO; 'go env CC' is empty" >&2
    exit 1
  fi
  local cc
  cc="$(go env CC)"
  if ! command -v "$cc" >/dev/null 2>&1; then
    echo "ERROR: race detector needs a C toolchain; CC='$cc' not found on PATH" >&2
    echo "       install a C compiler (gcc/clang) on the CI image" >&2
    exit 1
  fi
}

mode="${1:-}"
case "$mode" in
  short)
    require_c_toolchain
    active_pid=""
    active_pgid=""
    work_dir="$(mktemp -d "${TMPDIR:-/tmp}/race-test.XXXXXX")"

    process_group_alive() { # <process-group-id>
      kill -0 -- "-$1" 2>/dev/null
    }

    wait_for_process_group_exit() { # <process-group-id>
      local pgid="$1" attempts=0
      while process_group_alive "$pgid" && [ "$attempts" -lt 40 ]; do
        sleep 0.05
        attempts=$((attempts + 1))
      done
      ! process_group_alive "$pgid"
    }

    retire_active_process_group() {
      local pid="${active_pid:-}" pgid="${active_pgid:-}"
      [ -n "$pgid" ] || return 0

      if process_group_alive "$pgid"; then
        kill -TERM -- "-$pgid" 2>/dev/null || true
        wait_for_process_group_exit "$pgid" || true
      fi
      if process_group_alive "$pgid"; then
        kill -KILL -- "-$pgid" 2>/dev/null || true
        wait_for_process_group_exit "$pgid" || true
      fi
      [ -z "$pid" ] || wait "$pid" 2>/dev/null || true
      if process_group_alive "$pgid"; then
        echo "ERROR: race-test could not retire owned process group $pgid" >&2
        return 1
      fi
      active_pid=""
      active_pgid=""
    }

    run_race_command() { # <write-mode> <command...>
      local write_mode="$1" phase_status=0
      shift
      set -m
      if [ "$write_mode" = truncate ]; then
        CGO_ENABLED=1 "$@" >"$json_log" &
      else
        CGO_ENABLED=1 "$@" >>"$json_log" &
      fi
      active_pid=$!
      active_pgid=$active_pid
      wait "$active_pid" || phase_status=$?
      set +m
      if ! retire_active_process_group; then
        exit 70
      fi
      return "$phase_status"
    }

    run_race_phase() { # <write-mode> <go test arguments...>
      local write_mode="$1"
      shift
      run_race_command "$write_mode" go test "$@"
    }

    # The ordinary closure can overlap the promoted phase: the two cover
    # disjoint packages and together left most of the host idle (CORE-1319).
    # It runs in its own process group, writes its own log, and is retired
    # with the active group on every exit path.
    side_pid=""
    side_pgid=""
    start_side_phase() { # <log> <go test arguments...>
      local log="$1"
      shift
      set -m
      CGO_ENABLED=1 go test "$@" >"$log" &
      side_pid=$!
      side_pgid=$side_pid
      set +m
    }

    retire_side_process_group() {
      local saved_pid="$active_pid" saved_pgid="$active_pgid" status=0
      active_pid="$side_pid"
      active_pgid="$side_pgid"
      retire_active_process_group || status=$?
      side_pid=""
      side_pgid=""
      active_pid="$saved_pid"
      active_pgid="$saved_pgid"
      return "$status"
    }

    wait_side_phase() {
      local phase_status=0
      [ -n "$side_pid" ] || return 0
      wait "$side_pid" || phase_status=$?
      if ! retire_side_process_group; then
        exit 70
      fi
      return "$phase_status"
    }

    cleanup() {
      local status=$?
      trap - EXIT
      trap '' INT TERM
      retire_side_process_group || true
      retire_active_process_group || true
      rm -rf "$work_dir"
      exit "$status"
    }

    trap cleanup EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM

    evidence_dir="${AGENT_EVIDENCE_DIR:-.agent-evidence}"
    evidence_file="$evidence_dir/race-short-packages.jsonl"
    discovery_evidence_file="$evidence_dir/race-short-discovery.json"
    slowest_evidence_file="$evidence_dir/race-short-slowest-tests.jsonl"
    mkdir -p "$evidence_dir"
    parser="$work_dir/parser.py"
    cat > "$parser" <<'PY'
import json
import sys

package_order = []
records = {}
tests = []
rank = {"skip": 0, "pass": 1, "fail": 2}
for raw in sys.stdin:
    try:
        event = json.loads(raw)
    except json.JSONDecodeError:
        sys.stderr.write(raw)
        continue
    output = event.get("Output")
    if output:
        sys.stderr.write(output)
    pkg = event.get("Package", "")
    action = event.get("Action")
    if not pkg or action not in {"pass", "fail", "skip"}:
        continue
    test = event.get("Test") or event.get("Example")
    if test:
        # Keep top-level test times so a slow gate names its slowest tests
        # after the per-test stream is deleted with the work dir.
        if "/" not in test:
            tests.append({"package": pkg, "test": test, "status": action,
                          "elapsed_seconds": event.get("Elapsed", 0)})
        continue
    elapsed = event.get("Elapsed", 0)
    cached = bool(event.get("Cached", False))
    if pkg not in records:
        package_order.append(pkg)
    else:
        # A promoted package reports once per shard. A failed shard stays
        # failed, a pass outranks a skip, and the record keeps the longest
        # shard as its wall time.
        previous = records[pkg]
        if rank[previous["status"]] > rank[action]:
            action = previous["status"]
        elapsed = max(elapsed, previous["elapsed_seconds"])
        cached = cached and previous["cached"]
    records[pkg] = {
        "package": pkg,
        "status": action,
        "elapsed_seconds": elapsed,
        "cached": cached,
    }

with open(sys.argv[1], "w", encoding="utf-8") as f:
    for pkg in package_order:
        rec = records[pkg]
        f.write(json.dumps(rec, sort_keys=True))
        f.write("\n")

if len(sys.argv) > 2:
    tests.sort(key=lambda t: -t["elapsed_seconds"])
    with open(sys.argv[2], "w", encoding="utf-8") as f:
        for rec in tests[:50]:
            f.write(json.dumps(rec, sort_keys=True))
            f.write("\n")
PY

    # The promoted full suites are mostly serial tests, so one go test process
    # per package leaves the host idle for the longest phase of the gate. The
    # runner lists each package's top-level tests, deals them into shards, runs
    # the shards as concurrent go test processes and requires a result for
    # every listed test. A package whose tests cannot be listed runs unsharded.
    shard_runner="$work_dir/shard-runner.py"
    cat > "$shard_runner" <<'PY'
import concurrent.futures
import json
import os
import re
import subprocess
import sys

shards = max(2, int(sys.argv[1]))
jobs = max(1, int(sys.argv[2]))
work_dir = sys.argv[3]
shard_index_arg = sys.argv[4]
selected_shard = int(shard_index_arg) if shard_index_arg != "" else None
flag_count = int(sys.argv[5])
build_flags = sys.argv[6:6 + flag_count]
packages = sys.argv[6 + flag_count:]
base = ["go", "test", "-race", *build_flags, "-short", "-count=1", "-p", "1", "-parallel", "2",
        "-test.timeout=3600s", "-json"]
name_re = re.compile(r"(Test|Example|Fuzz)\w*")

plan = []  # (package, names or None)
for pkg in packages:
    names = []
    listed = subprocess.run(
        ["go", "test", "-race", *build_flags, "-short", "-list", ".*", pkg],
        stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    if listed.returncode == 0:
        names = sorted(line for line in listed.stdout.splitlines()
                       if name_re.fullmatch(line))
    count = min(shards, len(names))
    if count < 2:
        if selected_shard is None or selected_shard == 0:
            plan.append((pkg, None))
        continue
    for index in range(count):
        if selected_shard is not None and index != selected_shard:
            continue
        plan.append((pkg, names[index::count]))

if not plan:
    sys.exit(0)


def run(item):
    index, (pkg, names) = item
    args = list(base)
    if names is not None:
        args += ["-run", "^(" + "|".join(names) + ")$"]
    args.append(pkg)
    path = os.path.join(work_dir, "promoted-shard-%d.jsonl" % index)
    with open(path, "wb") as out:
        status = subprocess.run(args, stdout=out).returncode
    return path, status


with concurrent.futures.ThreadPoolExecutor(max_workers=jobs) as pool:
    results = list(pool.map(run, enumerate(plan)))

failed = 0
for (pkg, names), (path, status) in zip(plan, results):
    reported = set()
    with open(path, encoding="utf-8", errors="replace") as shard:
        for raw in shard:
            sys.stdout.write(raw)
            if names is None or status != 0:
                continue
            try:
                event = json.loads(raw)
            except json.JSONDecodeError:
                continue
            if event.get("Action") in {"pass", "fail", "skip"}:
                reported.add(event.get("Test"))
    if status != 0:
        # A shard killed before its final package event leaves no verdict of
        # its own, and a passing sibling would then record the package as
        # passed. Write the failure for every shard that exits nonzero.
        sys.stdout.write(json.dumps(
            {"Action": "fail", "Package": pkg, "Elapsed": 0}) + "\n")
        failed = status
        continue
    if names is not None:
        missing = [name for name in names if name not in reported]
        if missing:
            sys.stderr.write(
                "ERROR: race-test promoted shard for %s reported no result for: %s\n"
                % (pkg, " ".join(missing)))
            # The shard itself reported the package as passed; record the
            # verdict the phase actually reaches.
            sys.stdout.write(json.dumps(
                {"Action": "fail", "Package": pkg, "Elapsed": 0}) + "\n")
            failed = failed or 1
sys.exit(failed)
PY

    write_discovery_evidence() {
      local list_status="$1" discovered_file="$2" runnable_file="$3"
      local changed_file="$4" scope="$5" base_sha="$6"
      python3 - "$discovery_evidence_file" "$list_status" "$discovered_file" \
        "$runnable_file" "$changed_file" "$scope" "$base_sha" \
        "$RACE_SHORT_FALLBACK_REASON" "$promoted_list_file" "$sliced_list_file" \
        "$corvint_scope" "$corvint_reason" <<'PY'
import json
import os
import sys

(output_path, status, discovered_path, runnable_path, changed_path, scope,
 base_sha, fallback_reason, promoted_path, sliced_path, corvint_scope,
 corvint_reason) = sys.argv[1:]

def packages(path):
    if not os.path.exists(path):
        return []
    with open(path, encoding="utf-8") as f:
        return [line.strip() for line in f if line.strip()]

discovered = packages(discovered_path)
runnable = packages(runnable_path)
changed = packages(changed_path)
promoted = packages(promoted_path)
sliced = packages(sliced_path)
with open(output_path, "w", encoding="utf-8") as f:
    json.dump(
        {
            "base_sha": base_sha,
            "changed_packages": changed,
            "closure_packages": discovered,
            "closure_size": len(discovered),
            "corvint_reason": corvint_reason or None,
            "corvint_scope": corvint_scope,
            "go_list_status": int(status),
            "discovered_count": len(discovered),
            "discovered_packages": discovered,
            "fallback_reason": fallback_reason if scope == "full" else None,
            "promoted_count": len(promoted),
            "promoted_packages": promoted,
            "runnable_count": len(runnable),
            "runnable_packages": runnable,
            "scope": scope,
            "sliced_packages": sliced,
        },
        f,
        sort_keys=True,
    )
    f.write("\n")
PY
    }

    discovered_log="$work_dir/discovered.txt"
    changed_log="$work_dir/changed.txt"
    runnable_log="$work_dir/runnable.txt"
    promoted_list_file="$work_dir/promoted.txt"
    sliced_list_file="$work_dir/sliced.txt"
    : >"$changed_log"
    : >"$runnable_log"
    : >"$promoted_list_file"
    : >"$sliced_list_file"
    corvint_scope="disabled"
    corvint_reason=""
    scope=full
    base_sha=""
    RACE_DIFF_BASE_SHA=""
    RACE_DIFF_HEAD_SHA=""
    RACE_SHORT_FALLBACK_REASON=""
    if race_short_diff_scope "$work_dir" "$discovered_log" "$changed_log"; then
      scope=diff
      base_sha="$RACE_DIFF_BASE_SHA"
      list_status=0
    else
      base_sha="$RACE_DIFF_BASE_SHA"
      echo "==> race-test short: full scope ($RACE_SHORT_FALLBACK_REASON)"
      set +e
      go list ./... >"$discovered_log"
      list_status=$?
      set -e
    fi
    if [ "$list_status" -ne 0 ]; then
      write_discovery_evidence "$list_status" "$discovered_log" "$runnable_log" \
        "$changed_log" "$scope" "$base_sha"
      echo "ERROR: race-test short package discovery failed (go list status $list_status)" >&2
      exit "$list_status"
    fi

    # All packages except the slow and hot integration-heavy packages. In diff
    # scope, directly changed excluded/hot packages run their full short suite.
    pkgs=()
    hot_pkgs=()
    promoted_pkgs=()
    sliced_pkgs=()
    sliced_patterns=()
    pkg_count=0
    hot_pkg_count=0
    discovered_count=0
    changed_packages="$(cat "$changed_log")"
    while IFS= read -r p; do
      if [ -z "${p//[[:space:]]/}" ]; then
        continue
      fi
      discovered_count=$((discovered_count + 1))
      skip=0
      for s in "${RACE_SHORT_EXCLUDED_PKGS[@]}"; do
        if [ "$p" = "$s" ]; then
          if [ "$scope" = diff ] && grep -Fxq "$p" <<<"$changed_packages"; then
            promoted_pkgs+=("$p")
          fi
          skip=1
          break
        fi
      done
      if [ "$skip" -eq 0 ]; then
        for s in "${RACE_SHORT_HOT_PKGS[@]}"; do
          if [ "$p" = "$s" ]; then
            if [ "$scope" = diff ] && grep -Fxq "$p" <<<"$changed_packages"; then
              promoted_pkgs+=("$p")
            else
              hot_pkgs+=("$p")
            fi
            skip=1
            break
          fi
        done
      fi
      if [ "$skip" -eq 0 ]; then
        pkgs+=("$p")
        pkg_count=$((pkg_count + 1))
      fi
    done < "$discovered_log"
    if [ "$discovered_count" -eq 0 ]; then
      write_discovery_evidence "$list_status" "$discovered_log" "$runnable_log" \
        "$changed_log" "$scope" "$base_sha"
      if [ "$scope" = diff ]; then
        echo "==> race-test short: diff scope has no changed Go packages"
        exit 0
      fi
      echo "ERROR: race-test short package discovery returned zero packages" >&2
      exit 1
    fi

    if [ "${RACE_SHORT_USE_CORVINT:-0}" = 1 ] && [ "$scope" = diff ] && [ "${#promoted_pkgs[@]}" -gt 0 ]; then
      corvint_bin="${CORVINT:-corvint}"
      head_now="$(git rev-parse --verify HEAD 2>/dev/null || true)"
      if ! command -v "$corvint_bin" >/dev/null 2>&1 || [ -z "$RACE_DIFF_HEAD_SHA" ] || [ "$head_now" != "$RACE_DIFF_HEAD_SHA" ]; then
        corvint_scope="unavailable"
      else
        corvint_manifest="$work_dir/corvint-manifest.json"
        corvint_stderr="$work_dir/corvint-stderr.txt"
        corvint_status=0
        "$corvint_bin" test --base "$base_sha" --dry-run --manifest "$corvint_manifest" >/dev/null 2>"$corvint_stderr" || corvint_status=$?
        if [ "$corvint_status" -eq 0 ] && [ -s "$corvint_manifest" ]; then
          corvint_selected_tsv="$work_dir/corvint-selected.tsv"
          corvint_meta="$work_dir/corvint-meta.txt"
          if python3 - "$corvint_manifest" "$corvint_selected_tsv" "$corvint_meta" <<'PY'; then
import json
import sys

manifest_path, selected_out, meta_out = sys.argv[1:]
with open(manifest_path, encoding="utf-8") as f:
    manifest = json.load(f)
scope_val = manifest.get("scope") or "error"
reason_val = (manifest.get("reason") or "").replace("\n", " ")
incomplete = manifest.get("incomplete") or []
pkg_units = {}
if scope_val == "NARROWED" and not incomplete:
    for unit in manifest.get("units", []):
        if unit.get("adapter") == "go":
            name = unit.get("unit", "")
            if name.startswith("go:"):
                pkg = name[len("go:"):]
                pkg_units.setdefault(pkg, []).append(unit)
with open(selected_out, "w", encoding="utf-8") as out:
    for pkg, units in sorted(pkg_units.items()):
        if len(units) == 1:
            unit = units[0]
            pattern = unit.get("pattern", "")
            if unit.get("slice") == "selected" and unit.get("flag") == "-run" and pattern:
                out.write(f"{pkg}\t{pattern}\n")
with open(meta_out, "w", encoding="utf-8") as out:
    out.write(f"{scope_val}\n{reason_val}\n")
PY
            corvint_scope="$(sed -n '1p' "$corvint_meta")"
            corvint_reason="$(sed -n '2p' "$corvint_meta")"
            if [ "$corvint_scope" = "NARROWED" ] && [ -s "$corvint_selected_tsv" ]; then
              remaining_promoted=()
              for p in "${promoted_pkgs[@]}"; do
                matched_pattern=""
                while IFS=$'\t' read -r sel_pkg sel_pat; do
                  if [ "$sel_pkg" = "$p" ]; then
                    matched_pattern="$sel_pat"
                    break
                  fi
                done <"$corvint_selected_tsv"
                if [ -n "$matched_pattern" ]; then
                  sliced_pkgs+=("$p")
                  sliced_patterns+=("$matched_pattern")
                else
                  remaining_promoted+=("$p")
                fi
              done
              promoted_pkgs=("${remaining_promoted[@]+"${remaining_promoted[@]}"}")
            fi
          else
            corvint_scope="error"
            corvint_reason="manifest parse failed"
          fi
        else
          corvint_scope="error"
          corvint_first_err="$(grep -m1 '[^[:space:]]' "$corvint_stderr" 2>/dev/null || true)"
          if [ -n "$corvint_first_err" ]; then
            corvint_reason="exit ${corvint_status}: ${corvint_first_err}"
          else
            corvint_reason="exit ${corvint_status}"
          fi
          echo "==> race-test short: corvint dry-run failed ($corvint_reason); keeping full promoted suites"
        fi
      fi
    fi

    hot_pkg_count="${#hot_pkgs[@]}"
    promoted_pkg_count="${#promoted_pkgs[@]}"
    sliced_pkg_count="${#sliced_pkgs[@]}"
    promoted_shards="${RACE_SHORT_PROMOTED_SHARDS:-4}"
    case "$promoted_shards" in
      ''|*[!0-9]*) echo "ERROR: RACE_SHORT_PROMOTED_SHARDS must be a whole number" >&2; exit 2 ;;
    esac
    shard_mode="${RACE_SHORT_SHARD_MODE:-all}"
    case "$shard_mode" in
      all|base|promoted) ;;
      *) echo "ERROR: RACE_SHORT_SHARD_MODE must be all, base, or promoted" >&2; exit 2 ;;
    esac
    promoted_shard_index="${RACE_SHORT_PROMOTED_SHARD_INDEX:-}"
    if [ "$shard_mode" = promoted ]; then
      case "$promoted_shard_index" in
        ''|*[!0-9]*)
          echo "ERROR: RACE_SHORT_PROMOTED_SHARD_INDEX must be a whole number in [0, $promoted_shards) when RACE_SHORT_SHARD_MODE=promoted" >&2
          exit 2
          ;;
      esac
      if [ "$promoted_shards" -lt 1 ] || [ "$promoted_shard_index" -ge "$promoted_shards" ]; then
        echo "ERROR: RACE_SHORT_PROMOTED_SHARD_INDEX=$promoted_shard_index out of range [0, $promoted_shards)" >&2
        exit 2
      fi
    elif [ -n "$promoted_shard_index" ]; then
      echo "ERROR: RACE_SHORT_PROMOTED_SHARD_INDEX requires RACE_SHORT_SHARD_MODE=promoted" >&2
      exit 2
    fi
    promoted_jobs="${RACE_SHORT_PROMOTED_JOBS:-}"
    # The Mac build-budget wrapper shares four slots with the ordinary race
    # phase and nested builds. Queuing six shards can exhaust its wait limit.
    if [[ -z "$promoted_jobs" && "$(uname -s)" == Darwin &&
          "$(command -v go)" == */.config/build-budget/bin/go ]]; then
      promoted_jobs=2
    fi
    if [ -z "$promoted_jobs" ]; then
      host_cpus="$(getconf _NPROCESSORS_ONLN 2>/dev/null || echo 4)"
      promoted_jobs=$((host_cpus / 2))
      [ "$promoted_jobs" -ge 2 ] || promoted_jobs=2
      [ "$promoted_jobs" -le 8 ] || promoted_jobs=8
    fi
    case "$promoted_jobs" in
      ''|*[!0-9]*) echo "ERROR: RACE_SHORT_PROMOTED_JOBS must be a whole number" >&2; exit 2 ;;
    esac
    ordinary_p="${RACE_SHORT_ORDINARY_P:-4}"
    case "$ordinary_p" in
      ''|*[!0-9]*) echo "ERROR: RACE_SHORT_ORDINARY_P must be a positive integer" >&2; exit 2 ;;
    esac
    if [ "$ordinary_p" -lt 1 ]; then
      echo "ERROR: RACE_SHORT_ORDINARY_P must be a positive integer" >&2
      exit 2
    fi
    ordinary_timeout="${RACE_SHORT_ORDINARY_TIMEOUT:-1800s}"
    if [[ ! "$ordinary_timeout" =~ ^([0-9]+(ns|us|ms|s|m|h))+$ ]] || [[ ! "$ordinary_timeout" =~ [1-9] ]]; then
      echo "ERROR: RACE_SHORT_ORDINARY_TIMEOUT must be a positive Go duration (for example, 1800s or 30m)" >&2
      exit 2
    fi
    if [ "$pkg_count" -gt 0 ]; then
      printf '%s\n' "${pkgs[@]}" >>"$runnable_log"
    fi
    if [ "$hot_pkg_count" -gt 0 ]; then
      printf '%s\n' "${hot_pkgs[@]}" >>"$runnable_log"
    fi
    if [ "$sliced_pkg_count" -gt 0 ]; then
      printf '%s\n' "${sliced_pkgs[@]}" >>"$runnable_log"
      printf '%s\n' "${sliced_pkgs[@]}" >"$sliced_list_file"
    fi
    if [ "$promoted_pkg_count" -gt 0 ]; then
      printf '%s\n' "${promoted_pkgs[@]}" >>"$runnable_log"
      printf '%s\n' "${promoted_pkgs[@]}" >"$promoted_list_file"
    fi
    if [ "$((pkg_count + hot_pkg_count + promoted_pkg_count + sliced_pkg_count))" -eq 0 ]; then
      write_discovery_evidence "$list_status" "$discovered_log" "$runnable_log" \
        "$changed_log" "$scope" "$base_sha"
      if [ "$scope" = diff ]; then
        echo "==> race-test short: diff closure contains only nightly-excluded packages"
        exit 0
      fi
      echo "ERROR: race-test short package discovery returned zero runnable packages" >&2
      exit 1
    fi
    write_discovery_evidence "$list_status" "$discovered_log" "$runnable_log" \
      "$changed_log" "$scope" "$base_sha"
    if [ "$scope" = diff ]; then
      echo "==> race-test short: scope=diff -race -short over $pkg_count closure packages + $sliced_pkg_count corvint-sliced packages + $promoted_pkg_count full promoted packages + $hot_pkg_count focused hot dependencies"
    else
      echo "==> race-test short: -race -short over $pkg_count packages + $hot_pkg_count focused hot packages (excludes graph/store/web; capped parallelism)"
    fi
    echo "build flags on every race command:$(printf ' %q' "${RACE_BUILD_FLAGS[@]}")"
    if [ "$pkg_count" -gt 0 ]; then
      echo "resolved ordinary: go test -race -short -count=1 -p $ordinary_p -parallel 2 -test.timeout=$ordinary_timeout ${pkgs[*]}"
    fi
    if [ "$sliced_pkg_count" -gt 0 ]; then
      for ((i = 0; i < sliced_pkg_count; i++)); do
        echo "resolved corvint-sliced: go test -race -short -count=1 -p 1 -parallel 2 -test.timeout=1800s -run ${sliced_patterns[$i]} ${sliced_pkgs[$i]}"
      done
    fi
    if [ "$promoted_pkg_count" -gt 0 ]; then
      echo "resolved promoted: go test -race -short -count=1 -p 1 -parallel 2 -test.timeout=3600s ${promoted_pkgs[*]}"
      echo "promoted shards: up to $promoted_shards per package, $promoted_jobs at a time; every listed test must report a result"
    fi
    if [ "$hot_pkg_count" -gt 0 ]; then
      echo "resolved focused: go test -race -short -count=1 -p 4 -parallel 2 -test.timeout=600s -run $RACE_SHORT_HOT_TESTS ${hot_pkgs[*]}"
    fi
    if [ "${EXPLAIN:-0}" = 1 ]; then
      exit 0
    fi
    run_ordinary=0
    run_sliced=0
    run_promoted=0
    run_focused=0
    if [ "$shard_mode" != promoted ]; then
      [ "$pkg_count" -eq 0 ] || run_ordinary=1
      [ "$sliced_pkg_count" -eq 0 ] || run_sliced=1
      [ "$hot_pkg_count" -eq 0 ] || run_focused=1
    fi
    if [ "$shard_mode" != base ] && [ "$promoted_pkg_count" -gt 0 ]; then
      run_promoted=1
    fi
    if [ "${RACE_SHORT_INSTALL_FFMPEG:-0}" = 1 ]; then
      active_log="$work_dir/active.txt"
      : >"$active_log"
      if [ "$run_ordinary" -eq 1 ]; then
        printf '%s\n' "${pkgs[@]}" >>"$active_log"
      fi
      if [ "$run_sliced" -eq 1 ]; then
        printf '%s\n' "${sliced_pkgs[@]}" >>"$active_log"
      fi
      if [ "$run_promoted" -eq 1 ]; then
        printf '%s\n' "${promoted_pkgs[@]}" >>"$active_log"
      fi
      if [ "$run_focused" -eq 1 ]; then
        printf '%s\n' "${hot_pkgs[@]}" >>"$active_log"
      fi
      need_ffmpeg=1
      if command -v ffmpeg >/dev/null 2>&1 && command -v ffprobe >/dev/null 2>&1; then
        echo "==> race-test short: ffmpeg already installed; skipping apt-get"
        need_ffmpeg=0
      elif [ ! -s "$active_log" ]; then
        echo "==> race-test short: no active packages in shard mode $shard_mode; skipping ffmpeg install"
        need_ffmpeg=0
      elif [ "$scope" = diff ] && [ -s "$work_dir/package-metadata.json" ]; then
        if ! python3 - "$work_dir/package-metadata.json" "$active_log" <<'PY'; then
import json
import os
import sys

metadata_path, active_path = sys.argv[1:]
try:
    decoder = json.JSONDecoder()
    raw = open(metadata_path, encoding="utf-8").read()
    records = []
    offset = 0
    while offset < len(raw):
        while offset < len(raw) and raw[offset].isspace():
            offset += 1
        if offset == len(raw):
            break
        rec, offset = decoder.raw_decode(raw, offset)
        records.append(rec)

    normal_deps = {}
    normal_dir = {}
    test_deps = {}
    for rec in records:
        imp = rec.get("ImportPath", "")
        for_test = rec.get("ForTest", "")
        if for_test:
            test_deps.setdefault(for_test, set()).update(rec.get("Deps", []))
            continue
        if rec.get("DepOnly") or not imp or imp.endswith(".test") or " [" in imp:
            continue
        normal_deps[imp] = set(rec.get("Deps", []))
        if rec.get("Dir"):
            normal_dir[imp] = rec["Dir"]

    dir_has_ffmpeg = {}

    def scan_dir(pkg_dir):
        if pkg_dir in dir_has_ffmpeg:
            return dir_has_ffmpeg[pkg_dir]
        if not pkg_dir or not os.path.isdir(pkg_dir):
            dir_has_ffmpeg[pkg_dir] = True
            return True
        found = False
        for entry in os.scandir(pkg_dir):
            if entry.is_file() and entry.name.endswith(".go"):
                with open(entry.path, encoding="utf-8", errors="ignore") as src:
                    text = src.read()
                if "ffmpeg" in text or "ffprobe" in text:
                    found = True
                    break
        dir_has_ffmpeg[pkg_dir] = found
        return found

    ffmpeg_pkg = "github.com/beamfall/core/internal/ffmpeg"
    with open(active_path, encoding="utf-8") as f:
        active = [line.strip() for line in f if line.strip()]
    for pkg in active:
        deps = normal_deps.get(pkg, set()) | test_deps.get(pkg, set())
        if pkg == ffmpeg_pkg or ffmpeg_pkg in deps:
            raise SystemExit(0)
        pkg_dir = normal_dir.get(pkg)
        if not pkg_dir or not os.path.isdir(pkg_dir):
            raise SystemExit(0)
        for dep in ({pkg} | deps):
            dep_dir = normal_dir.get(dep)
            if dep_dir and scan_dir(dep_dir):
                raise SystemExit(0)
    raise SystemExit(1)
except SystemExit:
    raise
except Exception:
    raise SystemExit(0)
PY
          echo "==> race-test short: active packages do not reference ffmpeg; skipping apt-get"
          need_ffmpeg=0
        fi
      fi
      if [ "$need_ffmpeg" -eq 1 ]; then
        sudo apt-get update -qq
        sudo apt-get install -y --no-install-recommends ffmpeg
      fi
    fi
    set +e
    json_log="$work_dir/go-test.jsonl"
    ordinary_log="$work_dir/ordinary.jsonl"
    : >"$json_log"
    : >"$ordinary_log"
    ordinary_status=0
    overlap=0
    if [ "$run_ordinary" -eq 1 ] && [ "$run_promoted" -eq 1 ] &&
      [ "${RACE_SHORT_OVERLAP:-1}" = 1 ]; then
      overlap=1
      start_side_phase "$ordinary_log" -race "${RACE_BUILD_FLAGS[@]}" -short -count=1 -p "$ordinary_p" -parallel 2 \
        -test.timeout="$ordinary_timeout" -json "${pkgs[@]}"
    elif [ "$run_ordinary" -eq 1 ]; then
      run_race_phase truncate -race "${RACE_BUILD_FLAGS[@]}" -short -count=1 -p "$ordinary_p" -parallel 2 \
        -test.timeout="$ordinary_timeout" -json "${pkgs[@]}"
      ordinary_status=$?
    fi
    sliced_status=0
    if [ "$run_sliced" -eq 1 ]; then
      for ((i = 0; i < sliced_pkg_count; i++)); do
        run_race_phase append -race "${RACE_BUILD_FLAGS[@]}" -short -count=1 -p 1 -parallel 2 \
          -test.timeout=1800s -run "${sliced_patterns[$i]}" -json "${sliced_pkgs[$i]}"
        step_status=$?
        if [ "$sliced_status" -eq 0 ] && [ "$step_status" -ne 0 ]; then
          sliced_status="$step_status"
        fi
      done
    fi
    promoted_status=0
    if [ "$run_promoted" -eq 1 ]; then
      if [ "$promoted_shards" -gt 1 ]; then
        run_race_command append python3 "$shard_runner" "$promoted_shards" \
          "$promoted_jobs" "$work_dir" "$promoted_shard_index" \
          "${#RACE_BUILD_FLAGS[@]}" "${RACE_BUILD_FLAGS[@]}" "${promoted_pkgs[@]}"
      else
        run_race_phase append -race "${RACE_BUILD_FLAGS[@]}" -short -count=1 -p 1 -parallel 2 \
          -test.timeout=3600s -json "${promoted_pkgs[@]}"
      fi
      promoted_status=$?
    fi
    if [ "$overlap" -eq 1 ]; then
      wait_side_phase
      ordinary_status=$?
    fi
    focused_status=0
    if [ "$run_focused" -eq 1 ]; then
      run_race_phase append -race "${RACE_BUILD_FLAGS[@]}" -short -count=1 -p 4 -parallel 2 \
        -test.timeout=600s -run "$RACE_SHORT_HOT_TESTS" -json "${hot_pkgs[@]}"
      focused_status=$?
    fi
    cat "$ordinary_log" "$json_log" | python3 "$parser" "$evidence_file" \
      "$slowest_evidence_file"
    parser_status=$?
    set -e
    # Every phase executes so the evidence stream remains complete. The final
    # failure follows the documented phase order, not whichever command ended
    # last: ordinary closure, corvint-sliced, promoted full suites, focused hot slice, parser.
    if [ "$ordinary_status" -ne 0 ]; then
      exit "$ordinary_status"
    fi
    if [ "$sliced_status" -ne 0 ]; then
      exit "$sliced_status"
    fi
    if [ "$promoted_status" -ne 0 ]; then
      exit "$promoted_status"
    fi
    if [ "$focused_status" -ne 0 ]; then
      exit "$focused_status"
    fi
    if [ "$parser_status" -ne 0 ]; then
      exit "$parser_status"
    fi
    ;;
  prove)
    # Expected to fail: `make race-prove` checks that each deliberate race is
    # reported under the build flags the real tiers use.
    BEAMFALL_PROVE_RACE=1 CGO_ENABLED=1 go test -race "${RACE_BUILD_FLAGS[@]}" -count=1 ./internal/racefixture
    ;;
  full|full-lane)
    require_c_toolchain
    packages=(./...)
    selectors=()
    if [[ "$mode" == full-lane ]]; then
      case "${2:-}" in
        graph|store)
          packages=("./internal/$2")
          ;;
        store-[1-4]|app-[1-3])
          package="${2%-*}"
          shard_count=3
          if [[ "$package" == store ]]; then shard_count=4; fi
          packages=("./internal/$package")
          discovered="$(CGO_ENABLED=1 go test -race "${RACE_BUILD_FLAGS[@]}" -count=1 -list '^(Test|Fuzz|Example)' "${packages[@]}")"
          selector="$(python3 -c '
import re
import sys

lane, shard_count = sys.argv[1], int(sys.argv[2])
shard = int(lane.rsplit("-", 1)[1]) - 1
names = sorted({name for name in sys.stdin.read().splitlines()
                if re.fullmatch(r"(?:Test|Fuzz|Example)\w*", name)})
selected = names[shard::shard_count]
if not selected:
    raise SystemExit(f"ERROR: the {lane} race shard discovered no tests")
print("^(" + "|".join(map(re.escape, selected)) + ")$")
' "$2" "$shard_count" <<<"$discovered")"
          selectors=(-run "$selector")
          ;;
        other|remaining)
          discovered="$(CGO_ENABLED=1 go list ./...)"
          packages=()
          dedicated_app=""
          if [[ "$2" == remaining ]]; then
            dedicated_app=github.com/beamfall/core/internal/app
          fi
          while IFS= read -r pkg; do
            case "$pkg" in
              ""|github.com/beamfall/core/internal/graph|github.com/beamfall/core/internal/store|"$dedicated_app") ;;
              *) packages+=("$pkg") ;;
            esac
          done <<<"$discovered"
          if [[ ${#packages[@]} -eq 0 ]]; then
            echo "ERROR: the $2 full race lane discovered no packages" >&2
            exit 1
          fi
          ;;
        *)
          echo "usage: $0 full-lane {graph|store|store-[1-4]|app-[1-3]|other|remaining}" >&2
          exit 2
          ;;
      esac
    fi
    echo "==> race-test $mode ${2:-}: -race over ${#packages[@]} target(s)"
    # Cap -p (packages built/tested in parallel) and -parallel (tests within a
    # package) so the race detector's memory/CPU overhead on graph/store does
    # not thrash the runner into the timeout. Measured under these flags:
    # graph ~564s, store ~817s on an M-series dev box; the 1800s per-test budget
    # leaves headroom for the slower shared CI runners.
    CGO_ENABLED=1 go test -race "${RACE_BUILD_FLAGS[@]}" -count=1 -p 2 -parallel 2 -test.timeout=1800s "${selectors[@]}" "${packages[@]}"
    ;;
  *)
    echo "usage: $0 {short|prove|full|full-lane {graph|store|other}}" >&2
    exit 2
    ;;
esac
