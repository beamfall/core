"""Run support selftests inside the gate step's existing supervised process group."""

from __future__ import annotations

import argparse
import os
from pathlib import Path
import shlex
import shutil
import signal
import subprocess
import sys
import tempfile
import time


def developer_tools(cancellation_status) -> list[Path]:
    # Apple's /usr/bin launchers rediscover the developer tools on every
    # invocation. Resolve once for this suite, keeping caller overrides.
    tools = []
    if sys.platform != "darwin":
        return tools
    for name in ("git", "make", "python3"):
        if cancellation_status():
            break
        if shutil.which(name) != f"/usr/bin/{name}":
            continue
        try:
            result = subprocess.run(
                ["/usr/bin/xcrun", "--find", name], capture_output=True, timeout=1,
            )
        except (OSError, subprocess.TimeoutExpired):
            continue
        path = Path(os.fsdecode(result.stdout.rstrip(b"\n")))
        if (result.returncode == 0 and path.is_absolute() and path.name == name
                and path.is_file() and os.access(path, os.X_OK)):
            tools.append(path)
    return tools


def fixture_env(directory: Path, tools=()) -> dict[str, str]:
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
    if tools and os.pathsep not in str(directory):
        # Keep the links private to each worker and expose only those tools.
        bin_dir = directory / ".developer-tools"
        bin_dir.mkdir()
        for tool in tools:
            (bin_dir / tool.name).symlink_to(tool)
        env["PATH"] = str(bin_dir) + os.pathsep + env.get("PATH", os.defpath)
    return env


def report(command, log, started, code, offset=0):
    elapsed = time.monotonic() - started
    print(f"support {command[-1]} status={code} elapsed={elapsed:.2f}s", flush=True)
    with log.open("rb") as stream:
        stream.seek(offset)
        data = stream.read()
    if data:
        sys.stdout.buffer.write(data)
        sys.stdout.buffer.flush()
    return offset + len(data)


def run(coordinator, independent, jobs: int, cancellation_status=lambda: 0, *, tools=()) -> int:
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
                while not status and len(active) < jobs and not cancellation_status():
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
                            command, env=fixture_env(directory, tools),
                            stdout=stream, stderr=subprocess.STDOUT,
                        )
                    active[process] = command, log, started
                    if serialized:
                        owner = process
                cancelled = cancellation_status()
                if cancelled or not active:
                    return cancelled or status
                count = len(active)
                for process in list(active):
                    code = process.poll()
                    if code is None:
                        continue
                    if process is owner:
                        owner = None
                    report(*active.pop(process), code)
                    if code and not status:
                        status = code if code > 0 else 128 - code
                if len(active) == count:
                    time.sleep(0.05)
        finally:
            for process in active:
                if process.poll() is None:
                    process.terminate()
            # The outer supervisor can escalate before a resistant worker
            # exits. Flush available bytes now, then only the remaining tail.
            offsets = {}
            try:
                for process, details in active.items():
                    offsets[process] = report(*details, "interrupted")
            finally:
                # A broken output pipe must not prevent reaping.
                for process in active:
                    try:
                        process.wait(timeout=2)
                    except subprocess.TimeoutExpired:
                        process.kill()
                        process.wait()
            for process, details in active.items():
                report(*details, process.returncode, offsets[process])


if __name__ == "__main__":
    # Raising from the handler can interrupt Popen before the worker and
    # its log are registered, or interrupt cleanup on a second signal.
    termination = 0

    def interrupted(signum, frame):
        global termination
        termination = 128 + signum

    for sig in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM):
        signal.signal(sig, interrupted)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--coordinator", nargs="+", required=True, type=shlex.split)
    parser.add_argument("--independent", nargs="+", required=True, type=shlex.split)
    args = parser.parse_args()
    jobs = int(os.environ.get("GATE_SUPPORT_JOBS", "3"))
    def cancelled():
        return termination

    result = run(args.coordinator, args.independent, jobs, cancelled, tools=developer_tools(cancelled))
    sys.exit(termination or result)
