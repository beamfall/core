"""Exercise the support scheduler with real subprocesses and isolated fixtures."""

import os
from pathlib import Path
import shlex
import signal
import subprocess
import sys
import tempfile
import time
import unittest
from unittest.mock import patch

import support_tests as support


def python(code, *args):
    return (sys.executable, "-c", code, *map(str, args))


class SupportTests(unittest.TestCase):
    def test_overlap_and_isolation(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            probe = """
import os, sys, time
from pathlib import Path
root, name, peer = sys.argv[1:]
here = Path(os.environ["TMPDIR"])
for key in ("AGENT_EVIDENCE_DIR", "BEAMFALL_GATE_SLOT_DIR", "GATE_STEP_REUSE_DIR"):
    path = Path(os.environ[key])
    assert path.parent == here
    path.mkdir()
for key in ("GATE_STEP_SIGNAL_FILE", "GATE_INFRASTRUCTURE_ABORT_FILE",
            "BEAMFALL_GATE_CAPACITY_FD", "GATE_PROCESS_GROUP_OWNED"):
    assert key not in os.environ
assert os.environ["BEAMFALL_PROCESS_SUPERVISOR_TOKEN_probe"] == "retained"
(here / "same-name").touch(exist_ok=False)
(Path(root) / name).write_text(str(here))
deadline = time.monotonic() + 10
while not (Path(root) / peer).exists():
    assert time.monotonic() < deadline
    time.sleep(0.01)
"""
            with patch.dict(os.environ, {
                "GATE_STEP_SIGNAL_FILE": "outer", "GATE_INFRASTRUCTURE_ABORT_FILE": "outer",
                "BEAMFALL_GATE_CAPACITY_FD": "88", "GATE_PROCESS_GROUP_OWNED": "1",
                "BEAMFALL_PROCESS_SUPERVISOR_TOKEN_probe": "retained",
            }):
                first = python(probe, root, "first", "peer")
                second = python(probe, root, "second", "peer")
                peer = python(probe, root, "peer", "first")
                self.assertEqual(support.run([first, second], [peer], 2), 0)
            paths = {Path((root / name).read_text()) for name in ("first", "second", "peer")}
            self.assertEqual(len(paths), 3)
            self.assertFalse(any(path.exists() for path in paths))

    def test_coordinators_are_reaped_in_order_even_with_spare_workers(self):
        start = subprocess.Popen
        launched = []

        def observe(command, **kwargs):
            if launched:
                self.assertEqual(launched[-1].returncode, 0, "coordinator overlap")
            process = start(command, **kwargs)
            launched.append(process)
            return process

        commands = [python("pass", "one"), python("pass", "two")]
        with patch.object(subprocess, "Popen", observe):
            self.assertEqual(support.run(commands, [], 3), 0)
        self.assertEqual([process.args for process in launched], commands)

    def test_nonzero_and_signal_are_blocking(self):
        red = python("raise SystemExit(17)", "red")
        green = python("pass", "green")
        killed = python("import os,signal; os.kill(os.getpid(), signal.SIGTERM)", "signal")
        self.assertEqual(support.run([green], [red], 2), 17)
        self.assertEqual(support.run([killed], [], 1), 128 + signal.SIGTERM)
        with self.assertRaises(FileNotFoundError):
            support.run([], [("/nonexistent/support-test",)], 1)

    def test_cancellation_reports_partial_output(self):
        with tempfile.TemporaryDirectory() as tmp:
            ready = Path(tmp) / "ready"
            command = python("""
import pathlib, signal, sys, time
signal.signal(signal.SIGTERM, signal.SIG_IGN)
print("partial output", flush=True)
ready = pathlib.Path(sys.argv[1])
ready.touch()
while ready.exists():
    time.sleep(0.01)
print("late output", flush=True)
""", ready)
            deadline = time.monotonic() + 10

            def cancel_when_ready(delay):
                if ready.exists():
                    raise SystemExit(143)
                self.assertLess(time.monotonic(), deadline)
                time.sleep(delay)

            with patch.object(support, "time", wraps=time) as clock, patch.object(sys, "stdout") as output:
                clock.sleep.side_effect = cancel_when_ready
                # Only release the TERM-resistant child once its log is visible.
                def observe(data):
                    if data == b"partial output\n":
                        ready.unlink()

                output.buffer.write.side_effect = observe
                with self.assertRaises(SystemExit) as stopped:
                    support.run([command], [], 1)
                self.assertEqual(stopped.exception.code, 143)
                self.assertEqual(
                    [args[0] for args, _ in output.buffer.write.call_args_list],
                    [b"partial output\n", b"late output\n"],
                )

    def test_termination_during_launch_reports_worker_and_stops_dispatch(self):
        # Hold Popen's return until the child has actually written to its log.
        probe = """
import os, runpy, subprocess, sys, time
signum = int(sys.argv.pop(1))
start = subprocess.Popen
def launch(*args, **kwargs):
    child = start(*args, **kwargs)
    if args[0][0] == "/usr/bin/xcrun":
        return child  # Tool lookup precedes worker launch.
    deadline = time.monotonic() + 10
    while not os.fstat(kwargs["stdout"].fileno()).st_size:
        if time.monotonic() >= deadline:
            raise RuntimeError("worker failed to write")
        time.sleep(0.01)
    os.kill(os.getpid(), signum)
    return child
subprocess.Popen = launch
sys.argv = sys.argv[1:]
runpy.run_path(sys.argv[0], run_name="__main__")
"""
        for sig in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM):
            with self.subTest(sig=sig):
                result = subprocess.run(
                    python(probe, int(sig), support.__file__, "--coordinator",
                           shlex.join(python("print('started')", "first")), "--independent",
                           shlex.join(python("print('unexpected')", "second"))),
                    capture_output=True, env=dict(os.environ, GATE_SUPPORT_JOBS="2"), timeout=20,
                )
                self.assertEqual(result.returncode, 128 + sig, result.stderr)
                self.assertIn(b"started\n", result.stdout)
                self.assertNotIn(b"unexpected", result.stdout)

    def test_developer_tools_respect_path_and_lookup_failures(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            git = root / "git"
            git.symlink_to(sys.executable)
            with patch.object(sys, "platform", "darwin"), patch.object(
                support.shutil, "which", side_effect=["/usr/bin/git", "/custom/make", "/usr/bin/python3"]
            ), patch.object(subprocess, "run", side_effect=[
                subprocess.CompletedProcess([], 0, os.fsencode(git) + b"\n"),
                subprocess.TimeoutExpired("xcrun", 5),
            ]) as lookup:
                tools = support.developer_tools(lambda: 0)
            self.assertEqual(tools, [git])
            self.assertEqual([call.args[0][-1] for call in lookup.call_args_list], ["git", "python3"])
            directory = root / "worker"
            directory.mkdir()
            env = support.fixture_env(directory, tools)
            first, rest = env["PATH"].split(os.pathsep, 1)
            self.assertEqual(rest, os.environ["PATH"])
            self.assertTrue((Path(first) / "git").samefile(git))
            self.assertEqual(list(Path(first).iterdir()), [Path(first) / "git"])
            self.assertEqual(support.fixture_env(root)["PATH"], rest)

    def test_cancellation_stops_tool_lookup(self):
        with patch.object(sys, "platform", "darwin"), patch.object(
            support.shutil, "which", side_effect=lambda name: f"/usr/bin/{name}"
        ), patch.object(subprocess, "run", return_value=subprocess.CompletedProcess([], 1, b"")) as lookup:
            self.assertEqual(support.developer_tools(lambda: lookup.called), [])
            lookup.assert_called_once()

    def test_limits(self):
        for jobs in (0, 4):
            with self.assertRaises(ValueError):
                support.run([], [], jobs)


if __name__ == "__main__":
    unittest.main()
