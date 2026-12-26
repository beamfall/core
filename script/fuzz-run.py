#!/usr/bin/env python3
from __future__ import annotations

import json
import importlib.util
import os
from pathlib import Path
import subprocess
import sys
from concurrent.futures import ThreadPoolExecutor


ROOT = Path(__file__).resolve().parent.parent
SPEC = importlib.util.spec_from_file_location("fuzz_one", ROOT / "script/fuzz-one.py")
assert SPEC and SPEC.loader
FUZZ_ONE = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(FUZZ_ONE)


def positive_int(name: str, default: str) -> int:
    raw = os.environ.get(name, default)
    if not raw.isdecimal() or int(raw) < 1:
        raise SystemExit(f"fuzz-run: {name} must be a positive integer")
    return int(raw)


def main() -> int:
    if sys.argv[1:] not in (["seed"], ["active"]):
        print(f"usage: {sys.argv[0]} seed|active", file=sys.stderr)
        return 2
    root = ROOT
    output = subprocess.check_output(
        ["go", "run", "./tools/fuzzmanifest", "-mode", "matrix"], cwd=root, text=True
    )
    targets = json.loads(output)["include"]
    jobs = positive_int("FUZZ_JOBS", "2")
    active = sys.argv[1] == "active"
    fuzz_time = os.environ.get("FUZZ_TIME", "10s")
    native = FUZZ_ONE.native_platform(root)

    def run(item: dict[str, object]) -> None:
        print("fuzz " + str(item["pkg"]) + " " + str(item["target"]), flush=True)
        FUZZ_ONE.run_one(
            root,
            item["pkg"],
            item["target"],
            item.get("tags", []),
            item.get("goos", []),
            item.get("goarch", []),
            fuzz_time,
            active=active,
            native=native,
        )

    def run_seed_group(group: list[dict[str, object]]) -> None:
        first = group[0]
        pkg = str(first["pkg"])
        tags = first.get("tags", [])
        goos = first.get("goos", [])
        goarch = first.get("goarch", [])
        checked_tags, checked_goos, checked_goarch = FUZZ_ONE.validated(
            pkg, str(first["target"]), tags, goos, goarch, fuzz_time
        )
        native_goos, native_goarch = native
        if (checked_goos and native_goos not in checked_goos) or (checked_goarch and native_goarch not in checked_goarch):
            for item in group:
                print(f"fuzz skip {pkg} {item['target']}: native platform {native_goos}/{native_goarch}", flush=True)
            return
        names = [str(item["target"]) for item in group]
        for name in names:
            FUZZ_ONE.validated(pkg, name, tags, goos, goarch, fuzz_time)
            print(f"fuzz {pkg} {name}", flush=True)
        command = ["go", "test", "-count=1", "-v"]
        if checked_tags:
            command.extend(["-tags", ",".join(checked_tags)])
        command.append("-run=^(" + "|".join(names) + ")$")
        command.append(pkg + "/")
        proc = subprocess.run(command, cwd=root, text=True, capture_output=True)
        if proc.returncode != 0:
            sys.stdout.write(proc.stdout)
            sys.stderr.write(proc.stderr)
            raise subprocess.CalledProcessError(proc.returncode, command, proc.stdout, proc.stderr)
        lines = proc.stdout.splitlines()
        for name in names:
            if f"=== RUN   {name}" not in lines:
                sys.stdout.write(proc.stdout)
                raise RuntimeError(f"fuzz seed target did not execute: {pkg} {name}")
            if not any(line.startswith(f"--- PASS: {name} (") for line in lines):
                sys.stdout.write(proc.stdout)
                raise RuntimeError(f"fuzz seed target did not pass: {pkg} {name}")

    with ThreadPoolExecutor(max_workers=jobs) as pool:
        if active:
            futures = [pool.submit(run, item) for item in targets]
        else:
            groups: dict[tuple[str, tuple[str, ...], tuple[str, ...], tuple[str, ...]], list[dict[str, object]]] = {}
            for item in targets:
                key = (
                    str(item["pkg"]),
                    tuple(item.get("tags", [])),
                    tuple(item.get("goos", [])),
                    tuple(item.get("goarch", [])),
                )
                groups.setdefault(key, []).append(item)
            futures = [pool.submit(run_seed_group, group) for group in groups.values()]
        for future in futures:
            future.result()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
