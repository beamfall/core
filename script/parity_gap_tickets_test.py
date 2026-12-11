#!/usr/bin/env python3
"""Focused tests for script/parity-gap-tickets.py (CORE-2613). No store access."""
import importlib.util
import pathlib
import unittest

SCRIPT = pathlib.Path(__file__).resolve().parent / "parity-gap-tickets.py"
spec = importlib.util.spec_from_file_location("parity_gap_tickets", SCRIPT)
pgt = importlib.util.module_from_spec(spec)
spec.loader.exec_module(pgt)

GAPS = """\
PER-SURFACE DECISIONS:
  web: supported=1 planned=2 unsupported=0 undecided=0 unticketed=2

GAPS (3 planned, unproven cell(s) with no ticket, by surface/area):
  web/ux (2): ab-loupe, cheat-sheet
  windows/auth (1): ab-loupe
"""

REGISTRY = """\
targets: [server, web, tvos, ipad, windows]
features:
  - id: ab-loupe
    area: ux
    summary: A/B loupe.
    adr: ["0001"]
    applies: [web, ipad, windows]
    status: planned
    release:
      web: "1.0"
  - id: cheat-sheet
    area: ux
    summary: Cheat sheet.
    adr: ["0001"]
    applies: [web, tvos]
    status: planned
    unsupported:
      ipad: No keyboard.
  - id: other
    area: ux
    summary: Other.
    adr: ["0001"]
    applies: [web, tvos, ipad]
    status: planned
    tickets:
      tvos: CORE-0002
"""


class FakeTasks:
    def __init__(self, existing=None, dupes=None, parity=()):
        self.existing = existing or {}
        self.dupes = list(dupes or [])
        self.parity = set(parity)
        self.creates = []

    def tickets_with_key(self, key):
        return self.existing.get(key, [])

    def is_parity_ticket(self, ticket_id):
        return ticket_id in self.parity

    def create(self, request_id, payload, not_duplicate_of=()):
        self.creates.append((request_id, tuple(not_duplicate_of)))
        if self.dupes and not not_duplicate_of:
            return {"outcome": "ERROR", "codes": ["DUPLICATE_ID"],
                    "warnings": [f"DUPLICATE_ID: similar to {', '.join(self.dupes)}"]}
        n = 9000 + len(self.creates)
        return {"outcome": "OK", "items": [{"ticketId": f"ticket:core:main:CORE-{n}"}]}


class ParseTest(unittest.TestCase):
    def test_parse_gaps(self):
        self.assertEqual(pgt.parse_gaps(GAPS), [
            ("web", "ux", ["ab-loupe", "cheat-sheet"]),
            ("windows", "auth", ["ab-loupe"]),
        ])

    def test_parse_gaps_rejects_count_mismatch(self):
        with self.assertRaises(ValueError):
            pgt.parse_gaps("GAPS (1 planned):\n  web/ux (2): ab-loupe\n")

    def test_payload_milestone_and_key(self):
        sums = pgt.feature_summaries(REGISTRY)
        web = pgt.ticket_payload("web", "ux", ["ab-loupe"], sums)
        win = pgt.ticket_payload("windows", "auth", ["ab-loupe"], sums)
        self.assertEqual(web["milestone"], "v1-0")
        self.assertEqual(win["milestone"], "post-1-0")
        self.assertIn("Ledger key: parity-web-ux", web["body"].splitlines())
        self.assertIn("A/B loupe.", web["body"])


class RecordTest(unittest.TestCase):
    def test_blocks_are_placed_and_merged(self):
        targets = pgt.registry_targets(REGISTRY)
        got = pgt.record_tickets(REGISTRY, {
            "ab-loupe": {"windows": "CORE-9002", "web": "CORE-9001"},
            "cheat-sheet": {"web": "CORE-9001"},
            "other": {"web": "CORE-9001", "tvos": "CORE-7777"},
        }, targets)
        self.assertIn('    status: planned\n    tickets:\n      web: CORE-9001\n'
                      '      windows: CORE-9002\n    release:\n', got)
        self.assertIn('    unsupported:\n      ipad: No keyboard.\n    tickets:\n'
                      '      web: CORE-9001\n', got)
        # An existing entry is kept, never overwritten.
        self.assertIn('    tickets:\n      web: CORE-9001\n      tvos: CORE-0002\n', got)
        self.assertNotIn("CORE-7777", got)

    def test_record_is_idempotent(self):
        targets = pgt.registry_targets(REGISTRY)
        adds = {"ab-loupe": {"web": "CORE-9001"}}
        once = pgt.record_tickets(REGISTRY, adds, targets)
        self.assertEqual(pgt.record_tickets(once, adds, targets), once)


class EnsureTest(unittest.TestCase):
    def ensure(self, tasks, surface="web", area="ux"):
        logs = []
        got = pgt.ensure_ticket(tasks, surface, area, ["ab-loupe"], {}, logs.append)
        return got, logs

    def test_reuses_open_ticket_and_files_nothing(self):
        tasks = FakeTasks(existing={"parity-web-ux": [("ticket:core:main:CORE-0100", "OPEN")]})
        self.assertEqual(self.ensure(tasks)[0], "CORE-0100")
        self.assertEqual(tasks.creates, [])

    def test_files_with_key_request_id(self):
        tasks = FakeTasks()
        self.assertEqual(self.ensure(tasks)[0], "CORE-9001")
        self.assertEqual(tasks.creates, [("parity-web-ux", ())])

    def test_closed_only_files_a_new_revision(self):
        tasks = FakeTasks(existing={"parity-web-ux": [("ticket:core:main:CORE-0100", "COMPLETED")]})
        self.ensure(tasks)
        self.assertEqual(tasks.creates[0][0], "parity-web-ux-r2")

    def test_sibling_parity_duplicates_are_overridden(self):
        tasks = FakeTasks(dupes=["CORE-0200"], parity={"CORE-0200"})
        self.assertEqual(self.ensure(tasks)[0], "CORE-9002")
        self.assertEqual(tasks.creates[-1], ("parity-web-ux", ("CORE-0200",)))

    def test_other_duplicates_hold_the_group(self):
        tasks = FakeTasks(dupes=["CORE-0200", "CORE-0300"], parity={"CORE-0200"})
        got, logs = self.ensure(tasks)
        self.assertIsNone(got)
        self.assertEqual(len(tasks.creates), 1)
        self.assertIn("HOLD parity-web-ux", logs[0])


if __name__ == "__main__":
    unittest.main()
