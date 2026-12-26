#!/usr/bin/env python3
"""File one ticket per surface x area group of unticketed planned cells (CORE-2613).

`featurecheck -gaps` lists the planned, unproven (feature x surface) cells that
name no ticket, grouped by surface and area. This script gives each group a
Corvint Tasks ticket and records it in the `tickets:` block of every feature in
the group (testing/features.yaml), so the ratchet's maxUnticketed can stay at 0.

Re-running it creates no duplicates. Each group has a ledger key
`parity-<surface>-<area>`, written into the ticket body as `Ledger key: <key>`
and used as the create request id. Before creating, the script looks for an
OPEN ticket carrying that key and reuses it; a create that is replayed after a
crash is idempotent through the request id. If only closed tickets carry the
key, a new one is filed with the request id `<key>-r<N>`.

Corvint's duplicate check refuses a create that resembles an open ticket. When
every match is another group's parity ticket (same area, other surface), the
create is repeated with --not-duplicate-of for those; any other match is
reported and the group is left unticketed for a person to map by hand (name the
existing ticket in features.yaml, then re-run).

Surfaces in PARKED get milestone post-1-0; the rest get v1-0 (owner 2026-12-11:
Android TV and iPhone stay in 1.0, Windows waits).

  script/parity-gap-tickets.py                 # dry run: print the plan
  script/parity-gap-tickets.py --apply         # file tickets, edit features.yaml

Run it from the core checkout with the sibling repos beside it, as the gate
does, so the gap list matches what the ratchet measures. corvint-tasks runs
with --tasks-dir (default: this checkout) as its working directory.
"""
import argparse
import json
import os
import pathlib
import re
import subprocess
import sys
import time

try:
    from feature_registry import FEATURE_ID, parse_registry_meta, replace_registry
except ModuleNotFoundError:  # Tests loaded by module name from the repository root.
    from script.feature_registry import FEATURE_ID, parse_registry_meta, replace_registry

ROOT = pathlib.Path(__file__).resolve().parents[1]
REGISTRY = ROOT / "testing" / "features.yaml"
PARKED = {"windows"}
SURFACE_NAMES = {
    "web": "web",
    "tvos": "Apple TV",
    "androidtv": "Android TV",
    "iphone": "iPhone",
    "ipad": "iPad",
    "androidmobile": "Android phone",
    "macos": "macOS",
    "windows": "Windows",
}
GAP_LINE = re.compile(r"^\s+([a-z0-9]+)/([a-z0-9-]+) \((\d+)\): (.+)$")
TICKET_ID = re.compile(r"([A-Z]+-\d+)$")
DECISION_ORDER = ["unsupported", "tickets", "release", "distributions"]


def parse_gaps(text):
    """Return [(surface, area, [feature ids])] from `featurecheck -gaps` output."""
    groups, in_gaps = [], False
    for line in text.splitlines():
        if line.startswith("GAPS ("):
            in_gaps = True
            continue
        if not in_gaps:
            continue
        m = GAP_LINE.match(line)
        if not m:
            if line.strip():
                in_gaps = False
            continue
        ids = [i.strip() for i in m.group(4).split(",")]
        if len(ids) != int(m.group(3)):
            raise ValueError(f"gap line count mismatch: {line!r}")
        groups.append((m.group(1), m.group(2), ids))
    return groups


def feature_summaries(registry_text):
    summaries, current = {}, None
    for line in registry_text.splitlines():
        m = FEATURE_ID.fullmatch(line)
        if m:
            current = m.group(1)
            continue
        m = re.match(r"^    summary: (.+)$", line)
        if m and current:
            summaries[current] = m.group(1)
    return summaries


def ledger_key(surface, area):
    return f"parity-{surface}-{area}"


def ticket_payload(surface, area, ids, summaries):
    name = SURFACE_NAMES.get(surface, surface)
    key = ledger_key(surface, area)
    lines = [
        f"Ledger key: {key}",
        "",
        f"The surface feature ledger (testing/features.yaml, ADR-0237) lists these "
        f"`{area}` features as planned on {name} (`{surface}`): in `applies`, with "
        f"no `feature:<id>` proof on that surface. Filed by script/parity-gap-tickets.py "
        f"(CORE-2613) from `featurecheck -gaps`.",
        "",
    ]
    lines += [f"- `{i}`: {summaries.get(i, '(no summary)')}" for i in ids]
    lines += [
        "",
        "For each feature, build it on this surface, or prove what is already built "
        "by adding a `feature:<id>` marker to a test that runs on this surface. If "
        "the surface should not carry it, record that as an `unsupported:` decision "
        "instead (full-parity surfaces need the owner's dated decision). When a cell "
        "is proven, its `tickets:` entry for this surface can be dropped.",
    ]
    return {
        "acceptanceCriteria": [
            f"Every listed feature is proven on {surface} by a feature:<id> marker in a test "
            f"that runs on that surface, or is moved out of applies by a recorded decision.",
            f"go run ./cmd/featurecheck -gaps and the planned cells for {surface}/{area} name "
            f"no open work outside this ticket.",
        ],
        "body": "\n".join(lines),
        "capabilities": [],
        "dependencies": [],
        "dueDate": None,
        "effects": {"coverage": "INCOMPLETE", "externalUnbounded": False, "resources": [], "touchPaths": []},
        "estimateMinutes": None,
        "executionClass": "AUTONOMOUS",
        "kind": "FEATURE",
        "labels": ["parity", "surface-ledger"],
        "milestone": "post-1-0" if surface in PARKED else "v1-0",
        "order": "0",
        "owner": None,
        "priority": "P3",
        "requiredGates": [],
        "requirementRefs": [],
        "source": {"kind": "NATIVE", "sourceItemId": None, "sourceQueueId": "queue:core:main",
                   "sourceRevisionSha256": None},
        "supersededBy": None,
        "supersedes": None,
        "title": f"Parity: {area} features planned on {name} need building or a surface proof",
    }


def short_id(ticket_id):
    m = TICKET_ID.search(ticket_id or "")
    if not m:
        raise ValueError(f"not a ticket id: {ticket_id!r}")
    return m.group(1)


class Tasks:
    """Thin corvint-tasks client; `run` is replaceable in tests."""

    def __init__(self, tasks_dir, binary="corvint-tasks"):
        self.tasks_dir, self.binary = tasks_dir, binary

    def run(self, args, stdin=None, attempts=6):
        # The store lock is shared with other agents: retry what the CLI marks retryable.
        for attempt in range(attempts):
            proc = subprocess.run([self.binary, *args], cwd=self.tasks_dir, input=stdin,
                                  capture_output=True, text=True)
            try:
                res = json.loads(proc.stdout)
            except json.JSONDecodeError:
                raise RuntimeError(f"corvint-tasks {' '.join(args[:2])}: {proc.stderr.strip() or proc.stdout[:400]}")
            if not res.get("retryable") or attempt == attempts - 1:
                return res
            time.sleep(10)

    def tickets_with_key(self, key):
        """Return [(ticket id, status)] whose body carries `Ledger key: <key>` exactly."""
        res = self.run(["ticket", "search", "--label", "surface-ledger", "--text", key,
                        "--limit", "all", "--fields", "ticketId,status,record.body"])
        if res.get("outcome") != "OK":
            raise RuntimeError(f"ticket search {key}: {res.get('warnings')}")
        marker = f"Ledger key: {key}"
        found = []
        for item in res.get("items", []):
            body = (item.get("record") or {}).get("body") or ""
            if marker in body.splitlines():
                found.append((item["ticketId"], item.get("status")))
        return found

    def is_parity_ticket(self, ticket_id):
        res = self.run(["ticket", "show", ticket_id])
        items = res.get("items") or [{}]
        body = ((items[0].get("record") or {}).get("body")) or ""
        return any(line.startswith("Ledger key: parity-") for line in body.splitlines())

    def create(self, request_id, payload, not_duplicate_of=()):
        args = ["ticket", "create", "--request-id", request_id, "--payload-stdin"]
        for t in not_duplicate_of:
            args += ["--not-duplicate-of", t]
        return self.run(args, stdin=json.dumps(payload))


def duplicate_matches(result):
    """Ticket ids a DUPLICATE_ID refusal names."""
    text = json.dumps(result)
    return sorted(set(re.findall(r"ticket:[a-z]+:[a-z]+:[A-Z]+-\d+", text)) |
                  set(re.findall(r"\b[A-Z]+-\d{3,}\b", " ".join(result.get("warnings") or []))))


def ensure_ticket(tasks, surface, area, ids, summaries, log):
    """Return the short ticket id for a group, filing one when needed; None if held."""
    key = ledger_key(surface, area)
    existing = tasks.tickets_with_key(key)
    open_ids = [t for t, status in existing if status not in ("COMPLETED", "CLOSED", "ARCHIVED", "CANCELLED")]
    if open_ids:
        return short_id(sorted(open_ids)[0])
    request_id = key if not existing else f"{key}-r{len(existing) + 1}"
    payload = ticket_payload(surface, area, ids, summaries)
    res = tasks.create(request_id, payload)
    if res.get("outcome") != "OK" and "DUPLICATE_ID" in (res.get("codes") or []):
        matches = duplicate_matches(res)
        own = [m for m in matches if tasks.is_parity_ticket(m)]
        others = [m for m in matches if m not in own]
        if others or not own:
            log(f"HOLD {key}: duplicate check names {', '.join(matches) or '(no ids)'}; "
                f"map the cells to that ticket by hand or file with --not-duplicate-of")
            return None
        res = tasks.create(request_id, payload, not_duplicate_of=own)
    if res.get("outcome") != "OK":
        raise RuntimeError(f"ticket create {key}: {res.get('codes')} {res.get('warnings')}")
    item = (res.get("items") or [{}])[0]
    ticket_id = item.get("ticketId") or (item.get("ticket") or {}).get("ticketId")
    if not ticket_id:
        ticket_id = next(iter(re.findall(r"ticket:[a-z]+:[a-z]+:[A-Z]+-\d+", json.dumps(item))), None)
    return short_id(ticket_id)


def record_tickets(registry_text, assignments, targets):
    """Add `surface: ticket` lines to each feature's tickets: block.

    assignments maps feature id -> {surface: ticket}. Existing entries are kept;
    a block is created after `unsupported:` (or before `release:` /
    `distributions:`, or at the end of the feature) when absent.
    """
    lines = registry_text.split("\n")
    out, i = [], 0
    order = {t: n for n, t in enumerate(targets)}
    while i < len(lines):
        m = FEATURE_ID.fullmatch(lines[i])
        if not m or m.group(1) not in assignments:
            out.append(lines[i])
            i += 1
            continue
        j = i + 1
        while j < len(lines) and lines[j].startswith("    "):
            j += 1
        out.extend(_with_tickets(lines[i:j], assignments[m.group(1)], order))
        i = j
    return "\n".join(out)


def _with_tickets(feature_lines, adds, order):
    blocks, start = {}, None
    for n, line in enumerate(feature_lines):
        m = re.match(r"^    ([a-z]+):\s*$", line)
        if m and m.group(1) in DECISION_ORDER:
            start = m.group(1)
            blocks[start] = [n, n + 1]
        elif start and line.startswith("      "):
            blocks[start][1] = n + 1
        else:
            start = None
    entries = {}
    if "tickets" in blocks:
        s, e = blocks["tickets"]
        for line in feature_lines[s + 1:e]:
            surface, _, value = line.strip().partition(":")
            entries[surface] = value.strip()
    for surface, ticket in adds.items():
        entries.setdefault(surface, ticket)
    block = ["    tickets:"] + [f"      {s}: {entries[s]}" for s in sorted(entries, key=lambda s: order.get(s, 99))]
    if "tickets" in blocks:
        s, e = blocks["tickets"]
        return feature_lines[:s] + block + feature_lines[e:]
    if "unsupported" in blocks:
        at = blocks["unsupported"][1]
    else:
        later = [blocks[b][0] for b in ("release", "distributions") if b in blocks]
        at = min(later) if later else len(feature_lines)
    return feature_lines[:at] + block + feature_lines[at:]


def registry_targets(registry_text):
    return parse_registry_meta(registry_text)[0]


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--apply", action="store_true", help="file tickets and edit features.yaml (default: dry run)")
    ap.add_argument("--gaps-file", help="read `featurecheck -gaps` output from this file instead of running it")
    ap.add_argument("--only", help="comma-separated ledger keys to handle (default: every group)")
    ap.add_argument("--tasks-dir", default=str(ROOT), help="directory corvint-tasks runs in (holds .taskman)")
    args = ap.parse_args(argv)

    registry_text = REGISTRY.read_text()
    targets = registry_targets(registry_text)
    if args.gaps_file:
        gaps_text = pathlib.Path(args.gaps_file).read_text()
    else:
        proc = subprocess.run(["go", "run", "./cmd/featurecheck", "-gaps"], cwd=ROOT,
                              capture_output=True, text=True, env={**os.environ, "GOWORK": "off"})
        if proc.returncode != 0:
            sys.exit(f"featurecheck -gaps failed:\n{proc.stderr}")
        gaps_text = proc.stdout
    summaries = feature_summaries(registry_text)
    groups = parse_gaps(gaps_text)
    if args.only:
        wanted = set(args.only.split(","))
        groups = [g for g in groups if ledger_key(g[0], g[1]) in wanted]
    if not groups:
        print("no unticketed planned cells")
        return 0

    tasks = Tasks(args.tasks_dir)
    assignments, held = {}, 0
    for surface, area, ids in groups:
        key = ledger_key(surface, area)
        if not args.apply:
            print(f"would file {key} ({len(ids)}): {', '.join(ids)}")
            continue
        ticket = ensure_ticket(tasks, surface, area, ids, summaries, print)
        if ticket is None:
            held += 1
            continue
        print(f"{key} -> {ticket} ({len(ids)} cell(s))")
        for fid in ids:
            assignments.setdefault(fid, {})[surface] = ticket
    if assignments:
        replace_registry(REGISTRY, registry_text, record_tickets(registry_text, assignments, targets))
    return 1 if held else 0


if __name__ == "__main__":
    sys.exit(main())
