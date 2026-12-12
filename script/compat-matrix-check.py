#!/usr/bin/env python3
"""Validate the ADR-0161 compat matrix and, when given, a release's results.

Structure (always): docs/release/compat-matrix.json has a known schema, unique
device ids, the blocking and checklist tiers both populated, and the smoke check
list ADR-0161 names. Results (COMPAT_MATRIX_RESULTS or --results): every blocking
device must report every smoke check as "pass"; every checklist device must be
"pass" or "waived" with a non-empty reason. Unknown devices and missing devices
are refused, so a results file cannot pass by omission.
"""
import argparse
import json
import os
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
REQUIRED_SMOKE = {"direct-play", "transcode-fallback", "seek", "subtitle", "hdr-path"}


def die(msg):
    print(f"compat-matrix-check: {msg}", file=sys.stderr)
    raise SystemExit(1)


def load(path, what):
    try:
        return json.loads(Path(path).read_text())
    except (OSError, json.JSONDecodeError) as err:
        die(f"{what} {path} is unreadable: {err}")


def check_matrix(matrix):
    if matrix.get("schemaVersion") != 1:
        die("matrix schemaVersion must be 1")
    if matrix.get("adr") != "0161":
        die("matrix must cite adr 0161")
    smoke = set(matrix.get("smokeChecks") or [])
    if smoke != REQUIRED_SMOKE:
        die(f"smokeChecks must be exactly {sorted(REQUIRED_SMOKE)}, got {sorted(smoke)}")
    devices = matrix.get("devices")
    if not isinstance(devices, list) or not devices:
        die("matrix has no devices")
    seen = {}
    for dev in devices:
        did = dev.get("id")
        if not did or not dev.get("name"):
            die(f"device needs id and name: {dev}")
        if did in seen:
            die(f"duplicate device id {did}")
        if dev.get("tier") not in ("blocking", "checklist"):
            die(f"device {did} tier must be blocking or checklist")
        seen[did] = dev["tier"]
    for tier in ("blocking", "checklist"):
        if tier not in seen.values():
            die(f"matrix has no {tier} devices")
    return seen


def check_results(tiers, smoke, results):
    got = results.get("devices")
    if not isinstance(got, dict):
        die("results need a devices object keyed by device id")
    unknown = sorted(set(got) - set(tiers))
    if unknown:
        die(f"results name devices not in the matrix: {unknown}")
    missing = sorted(set(tiers) - set(got))
    if missing:
        die(f"results are missing devices: {missing}")
    for did, tier in sorted(tiers.items()):
        res = got[did]
        if tier == "blocking":
            checks = res.get("checks") if isinstance(res, dict) else None
            if not isinstance(checks, dict):
                die(f"blocking device {did} needs a checks object")
            for name in sorted(smoke):
                if checks.get(name) != "pass":
                    die(f"blocking device {did} check {name} is {checks.get(name)!r}, not pass")
        else:
            status = res.get("status") if isinstance(res, dict) else None
            if status == "pass":
                continue
            if status == "waived" and str(res.get("reason", "")).strip():
                continue
            die(f"checklist device {did} must be pass or waived with a reason, got {status!r}")


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--matrix", default=str(ROOT / "docs/release/compat-matrix.json"))
    ap.add_argument("--results", default=os.environ.get("COMPAT_MATRIX_RESULTS", ""))
    args = ap.parse_args()
    matrix = load(args.matrix, "matrix")
    tiers = check_matrix(matrix)
    if args.results:
        check_results(tiers, set(matrix["smokeChecks"]), load(args.results, "results"))
        print(f"compat-matrix-check: matrix and results OK ({len(tiers)} devices)")
    else:
        print(f"compat-matrix-check: matrix structure OK ({len(tiers)} devices, no results supplied)")


if __name__ == "__main__":
    main()
