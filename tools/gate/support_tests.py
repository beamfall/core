"""Run support selftests inside the gate step's existing supervised process group."""

from __future__ import annotations

import os
from pathlib import Path
import signal
import subprocess
import sys
import tempfile
import time

# These suites exercise supervisor teardown or time-sensitive lock handoffs.
# Run one at a time alongside independent fixture work.
COORDINATOR = (
    ("python3", "tools/gate/gate_latest_test.py"),
    ("python3", "script/gate_capacity_test.py"),
    ("python3", "script/gate_slot_test.py"),
    ("tools/gate/gate_cleanup_test.sh",),
    ("tools/gate/gate_rerun_test.sh",),
)

INDEPENDENT = (
    ("tools/gate/gate_step_reuse_test.sh",),
    ("script/nightly-freshness_test.sh",),
    ("python3", "script/check_contract_registry_test.py"),
    ("script/crossrepo-conformance_pin_test.sh",),
    ("script/gate_host_test.sh",),
    ("script/release-gate-evidence_test.sh",),
    ("script/clean-checkout-canary_test.sh",),
    ("script/compat-matrix-check_test.sh",),
    ("script/gate-affected_test.sh",),
    ("script/check-quarantine_test.sh",),
    ("script/l10n-add-locale_test.sh",),
    ("script/client-drm-eme-check_test.sh",),
    ("python3", "script/source_artifact_test.py"),
    ("python3", "script/test_commands_test.py"),
    ("script/release-workflow-test.sh",),
    ("python3", "script/gate_disk_space_test.py"),
    ("tools/gate/web_runner_test.sh",),
    ("tools/gate/design-token-drift_test.sh",),
    ("script/ui_catalog_test.sh",),
    ("tools/gate/race_short_cache_test.sh",),
    ("tools/gate/race_prove_test.sh",),
)


def fixture_env(directory: Path) -> dict[str, str]:
    # Nested gates must neither believe they own the enclosing gate's locks
    # nor write its signal, abort, cache or evidence files. Keep supervisor
    # tokens and ancestry so cancellation still reaches detached descendants.
    env = os.environ.copy()
    for key in (
        "BEAMFALL_GATE_CAPACITY_FD", "BEAMFALL_GATE_CAPACITY_HELD",
        "BEAMFALL_GATE_FIXTURE_GUARDED", "BEAMFALL_GATE_SLOT_HELD",
        "GATE_INHERITED_RSS_FILE", "GATE_INFRASTRUCTURE_ABORT_FILE",
        "GATE_LANE_DIR", "GATE_LATEST_COORDINATOR_SUPERVISED",
        "GATE_LATEST_GOCACHE_DIR", "GATE_LATEST_ROUTED", "GATE_LATEST_STATE_DIR",
        "GATE_PROCESS_GROUP_OWNED", "GATE_PROCESS_SUPERVISED",
        "GATE_RUN_ID", "GATE_STEP_SIGNAL_FILE", "GATE_WORKER_REAPS_DESCENDANTS",
        "MAKEFLAGS", "MAKELEVEL", "MFLAGS",
    ):
        env.pop(key, None)
    env.update(
        TMPDIR=str(directory), TEMP=str(directory), TMP=str(directory),
        AGENT_EVIDENCE_DIR=str(directory / "evidence"),
        BEAMFALL_GATE_SLOT_DIR=str(directory / "slots"),
        GATE_STEP_REUSE_DIR=str(directory / "reuse"),
    )
    return env


def run(coordinator, independent, jobs: int) -> int:
    if not 1 <= jobs <= 3:
        raise ValueError("GATE_SUPPORT_JOBS must be 1, 2 or 3")
    exclusive = iter(coordinator)
    pending = iter(independent)
    owner = None
    index = 0
    active = {}
    status = 0
    with tempfile.TemporaryDirectory(prefix="support-") as scratch:
        try:
            while True:
                while not status and len(active) < jobs:
                    command = next(exclusive, None) if owner is None else None
                    serialized = command is not None
                    if not serialized:
                        command = next(pending, None)
                    if command is None:
                        break
                    index += 1
                    directory = Path(scratch) / str(index)
                    directory.mkdir()
                    log = directory / "output"
                    started = time.monotonic()
                    with log.open("wb") as stream:
                        process = subprocess.Popen(
                            command, env=fixture_env(directory),
                            stdout=stream, stderr=subprocess.STDOUT,
                        )
                    active[process] = command, log, started
                    if serialized:
                        owner = process
                if not active:
                    return status
                count = len(active)
                for process in list(active):
                    code = process.poll()
                    if code is None:
                        continue
                    command, log, started = active.pop(process)
                    if process is owner:
                        owner = None
                    elapsed = time.monotonic() - started
                    print(f"support {command[-1]} status={code} elapsed={elapsed:.2f}s", flush=True)
                    sys.stdout.buffer.write(log.read_bytes())
                    sys.stdout.buffer.flush()
                    if code and not status:
                        status = code if code > 0 else 128 - code
                if len(active) == count:
                    time.sleep(0.05)
        finally:
            for process in active:
                if process.poll() is None:
                    process.terminate()
            for process in active:
                try:
                    process.wait(timeout=2)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait()


if __name__ == "__main__":
    def interrupted(signum, frame):
        raise SystemExit(128 + signum)

    signal.signal(signal.SIGTERM, interrupted)
    sys.exit(run(COORDINATOR, INDEPENDENT, int(os.environ.get("GATE_SUPPORT_JOBS", "3"))))
