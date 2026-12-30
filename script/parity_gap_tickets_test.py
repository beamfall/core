#!/usr/bin/env python3
"""Focused tests for script/parity-gap-tickets.py (CORE-2613). No store access."""
import fcntl
import importlib.util
import os
import pathlib
import re
import tempfile
import unittest
from unittest import mock

SCRIPT = pathlib.Path(__file__).resolve().parent / "parity-gap-tickets.py"
spec = importlib.util.spec_from_file_location("parity_gap_tickets", SCRIPT)
pgt = importlib.util.module_from_spec(spec)
spec.loader.exec_module(pgt)

MALFORMED_REGISTRIES = (
    ("invalid status", lambda t: t.replace("status: planned", "status: typo", 1), "invalid status"),
    ("missing summary", lambda t: re.sub(r"    summary:.*\n", "", t, count=1), "missing required field(s): summary"),
    ("missing status", lambda t: re.sub(r"    status:.*\n", "", t, count=1), "missing required field(s): status"),
    ("empty applies", lambda t: re.sub(r"    applies:.*\n", "    applies: []\n", t, count=1), "missing required field(s): applies"),
    ("duplicate applies", lambda t: re.sub(r"    applies: \[(\w+)", r"    applies: [\1, \1", t, count=1), "duplicate applies"),
    ("duplicate schemaVersion", lambda t: t.replace("schemaVersion: 1\n", "schemaVersion: 1\nschemaVersion: 1\n", 1), "schemaVersion"),
    ("indented schemaVersion", lambda t: t.replace("features:\n", "features:\n  schemaVersion: 2\n", 1), "schemaVersion"),
    ("duplicate graphql field", lambda t: t.replace("    status: planned\n", "    status: planned\n    graphql: [switchProfile, switchProfile]\n", 1), "duplicate graphql field"),
    ("unbracketed graphql", lambda t: t.replace("    status: planned\n", "    status: planned\n    graphql: switchProfile\n", 1), "graphql must be a one-line flow list"),
    ("spaced tickets header", lambda t: t.replace("    status: planned\n", "    status: planned\n    tickets :\n      web: CORE-1\n", 1), "no space before the colon"),
    ("spaced unsupported header", lambda t: t.replace("    status: planned\n", "    status: planned\n    unsupported :\n      web: Reason\n", 1), "no space before the colon"),
)


LEADING_UNICODE_SPACES = ("\u00a0", "\u3000", "\u2003", "\u202f")


GAPS = """\
PER-SURFACE DECISIONS:
  web: supported=1 planned=2 unsupported=0 undecided=0 unticketed=2

GAPS (3 planned, unproven cell(s) with no ticket, by surface/area):
  web/ux (2): ab-loupe, cheat-sheet
  windows/ux (1): ab-loupe
"""

def scanner_source(targets):
    jobs = "".join(f'\t{{dir: "d", ext: ".x", targets: []string{{"{t}"}}}},\n' for t in targets)
    return "package main\n\nvar scanJobs = []scanJob{\n" + jobs + "}\n"


# The fixture registry's targets stand in for the scanner set; the check itself stays live.
_SCANNER_DIR = tempfile.TemporaryDirectory()
SCANNER_GO = pathlib.Path(_SCANNER_DIR.name) / "main.go"
SCANNER_GO.write_text(scanner_source(["server", "web", "tvos", "ipad", "windows"]))
pgt.SCANNER_SOURCE = SCANNER_GO

REGISTRY = """\
schemaVersion: 1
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
            ("windows", "ux", ["ab-loupe"]),
        ])

    def test_parse_gaps_rejects_count_mismatch(self):
        with self.assertRaises(ValueError):
            pgt.parse_gaps("GAPS (1 planned):\n  web/ux (2): ab-loupe\n")

    def test_parse_gaps_rejects_unicode_digits(self):
        self.assertEqual(pgt.parse_gaps("GAPS (1 planned):\n  web/ux (\uff11): ab-loupe\n"), [])
        self.assertEqual(pgt.parse_gaps("GAPS (1 planned):\n  web/ux (\u0661): ab-loupe\n"), [])

    def test_payload_milestone_and_key(self):
        sums = pgt.feature_summaries(REGISTRY)
        web = pgt.ticket_payload("web", "ux", ["ab-loupe"], sums)
        win = pgt.ticket_payload("windows", "auth", ["ab-loupe"], sums)
        self.assertEqual(web["milestone"], "v1-0")
        self.assertEqual(win["milestone"], "post-1-0")
        self.assertIn("Ledger key: parity-web-ux", web["body"].splitlines())
        self.assertIn("A/B loupe.", web["body"])


class RecordTest(unittest.TestCase):
    def test_lf_to_crlf_concurrent_edit_is_rejected_byte_exact(self):
        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory) / "features.yaml"
            path.write_bytes(REGISTRY.encode())
            gaps = path.with_name("gaps")
            gaps.write_text(GAPS)
            crlf = REGISTRY.replace("\n", "\r\n").encode()

            def interrupted(*args):
                path.write_bytes(crlf)
                return "CORE-1234"

            with mock.patch.object(pgt, "REGISTRY", path), mock.patch.object(
                pgt, "ensure_ticket", side_effect=interrupted
            ), self.assertRaisesRegex(RuntimeError, "registry changed"):
                pgt.main(["--apply", "--gaps-file", str(gaps)])
            self.assertEqual(path.read_bytes(), crlf)

    def test_apply_preserves_crlf_registry(self):
        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory) / "features.yaml"
            crlf = REGISTRY.replace("\n", "\r\n")
            path.write_bytes(crlf.encode())
            gaps = path.with_name("gaps")
            gaps.write_text(GAPS)
            with mock.patch.object(pgt, "REGISTRY", path), mock.patch.object(
                pgt, "ensure_ticket", return_value="CORE-1234"
            ):
                self.assertEqual(pgt.main(["--apply", "--gaps-file", str(gaps)]), 0)
            data = path.read_bytes()
            self.assertIn(b"      web: CORE-1234\r\n", data)
            self.assertNotIn(b"\n", data.replace(b"\r\n", b""))

    def test_concurrent_intake_edit_survives_gap_ticket_write(self):
        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory) / "features.yaml"
            path.write_text(REGISTRY)
            gaps = path.with_name("gaps")
            gaps.write_text(GAPS)
            newer = REGISTRY + (
                "  - id: new-feature\n    area: ux\n    summary: New.\n"
                '    adr: ["0001"]\n    applies: [web]\n    status: planned\n'
            )

            def interrupted(*args):
                path.write_text(newer)
                return "CORE-1234"

            with mock.patch.object(pgt, "REGISTRY", path), mock.patch.object(
                pgt, "ensure_ticket", side_effect=interrupted
            ), self.assertRaisesRegex(RuntimeError, "registry changed"):
                pgt.main(["--apply", "--gaps-file", str(gaps)])
            self.assertEqual(path.read_text(), newer)

            # A retry reads the new snapshot and publishes under the registry directory lock.
            original = pathlib.Path.replace
            held = []

            def probe_lock(staged, target):
                fd = os.open(target.parent, os.O_RDONLY)
                try:
                    fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
                    held.append(False)
                except BlockingIOError:
                    held.append(True)
                finally:
                    os.close(fd)
                return original(staged, target)

            with mock.patch.object(pgt, "REGISTRY", path), mock.patch.object(
                pgt, "ensure_ticket", return_value="CORE-1234"
            ), mock.patch.object(pathlib.Path, "replace", probe_lock):
                self.assertEqual(pgt.main(["--apply", "--gaps-file", str(gaps)]), 0)
            self.assertEqual(held, [True])
            self.assertIn("id: new-feature", path.read_text())
            self.assertIn("web: CORE-1234", path.read_text())
            fd = os.open(path.parent, os.O_RDONLY)
            try:
                fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)  # released after publish
            finally:
                os.close(fd)

    def test_record_commented_metadata(self):
        text = REGISTRY.replace("windows]", "windows] # targets").replace(
            "id: ab-loupe", "id: ab-loupe # note")
        self.assertEqual(pgt.registry_targets(text), pgt.registry_targets(REGISTRY))
        updated = pgt.record_tickets(text, {"ab-loupe": {"web": "CORE-1234"}}, pgt.registry_targets(text))
        self.assertIn("web: CORE-1234", updated)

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


class CommentedLayoutTest(unittest.TestCase):
    COMMENTED = REGISTRY.replace(
        "    status: planned\n    unsupported:\n      ipad: No keyboard.\n",
        "    status: planned\n\n    # why\n    unsupported:  # header note\n      # first\n"
        "      ipad: No keyboard.\n\n    tickets:  # inline\n      # keep\n      tvos: CORE-0003  # c\n\n"
        "      # tail\n",
    )

    def test_commented_header_and_blank_lines_do_not_duplicate_block(self):
        targets = pgt.registry_targets(self.COMMENTED)
        once = pgt.record_tickets(self.COMMENTED, {"cheat-sheet": {"web": "CORE-9", "server": "CORE-1"}}, targets)
        self.assertEqual(once.count("    tickets:"), self.COMMENTED.count("    tickets:"))
        self.assertIn(
            "    tickets:  # inline\n      # keep\n      web: CORE-9\n      tvos: CORE-0003  # c\n\n      # tail\n", once)
        self.assertNotIn("server: CORE-1", once)
        for kept in ("# why", "unsupported:  # header note", "      # first"):
            self.assertIn(kept, once)
        self.assertEqual(pgt.record_tickets(once, {"cheat-sheet": {"web": "CORE-9"}}, targets), once)

    def test_comment_only_gap_before_new_block_is_idempotent(self):
        text = REGISTRY.replace("    release:\n", "    # rel\n\n    release:  # r\n")
        targets = pgt.registry_targets(text)
        adds = {"ab-loupe": {"web": "CORE-9"}}
        once = pgt.record_tickets(text, adds, targets)
        self.assertIn("    # rel\n\n    tickets:\n      web: CORE-9\n    release:  # r\n", once)
        self.assertEqual(pgt.record_tickets(once, adds, targets), once)

    def test_unsupported_forms_refused(self):
        targets = pgt.registry_targets(REGISTRY)
        for old, new in (
            ("    tickets:\n      tvos: CORE-0002", "    tickets: {tvos: CORE-0002}"),
            ("    tickets:\n      tvos: CORE-0002", "    tickets:\n      tvos: CORE-0002\n    tickets:\n      web: CORE-1"),
            ("      tvos: CORE-0002", "        tvos: CORE-0002"),
            ("      tvos: CORE-0002", "\ttvos: CORE-0002"),
        ):
            with self.subTest(new=new), self.assertRaises(ValueError):
                pgt.record_tickets(REGISTRY.replace(old, new), {"other": {"web": "CORE-9"}}, targets)

    def test_schema_version_required_before_any_work(self):
        for text in (
            REGISTRY.replace("schemaVersion: 1\n", ""),
            REGISTRY.replace("schemaVersion: 1", "# schemaVersion: 1"),
            REGISTRY.replace("schemaVersion: 1", "schemaVersion: 2"),
            REGISTRY.replace("schemaVersion: 1", "schemaVersion: abc"),
            REGISTRY.replace("schemaVersion: 1", "schemaVersion: 1 # one"),
        ):
            with self.subTest(text=text[:40]), self.assertRaisesRegex(ValueError, "schemaVersion"):
                pgt.registry_targets(text)

    def test_cli_refuses_bad_registry_without_tickets_or_write(self):
        for text in (REGISTRY.replace("schemaVersion: 1\n", ""),
                     REGISTRY.replace("    tickets:\n      tvos", "    tickets: {x: y}\n      tvos")):
            with tempfile.TemporaryDirectory() as directory, self.subTest(text=text[:60]):
                path = pathlib.Path(directory) / "features.yaml"
                path.write_text(text)
                gaps = path.with_name("gaps")
                gaps.write_text(GAPS)
                with mock.patch.object(pgt, "REGISTRY", path), mock.patch.object(
                    pgt, "ensure_ticket", return_value="CORE-1234"
                ) as ensure, self.assertRaises(ValueError):
                    pgt.main(["--apply", "--gaps-file", str(gaps)])
                ensure.assert_not_called()
                self.assertEqual(path.read_text(), text)


class ScannerTargetTest(unittest.TestCase):
    def run_cli(self, text, *extra):
        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory) / "features.yaml"
            path.write_bytes(text.encode())
            gaps = path.with_name("gaps")
            gaps.write_text("GAPS (1 planned):\n  web/ux (1): ab-loupe\n")
            with mock.patch.object(pgt, "REGISTRY", path), mock.patch.object(
                pgt, "ensure_ticket", return_value="CORE-1234"
            ) as ensure:
                try:
                    pgt.main(["--gaps-file", str(gaps), *extra])
                    err = None
                except ValueError as exc:
                    err = exc
                return err, ensure, path.read_bytes() == text.encode()

    def test_mismatch_refused_before_any_ticket_or_write(self):
        unknown = REGISTRY.replace("windows]", "windows, bogus] # commented", 1)
        missing = REGISTRY.replace("tvos, ipad", "ipad", 1)
        for name, text, want in (("unknown", unknown, "unknown: bogus"), ("missing", missing, "missing: tvos")):
            with self.subTest(case=name):
                err, ensure, unchanged = self.run_cli(text, "--apply")
                self.assertIsNotNone(err)
                self.assertIn("registry targets do not match scanner targets", str(err))
                self.assertIn(want, str(err))
                ensure.assert_not_called()
                self.assertTrue(unchanged)

    def test_malformed_registry_refused_before_any_ticket_or_write(self):
        for name, mutate, want in MALFORMED_REGISTRIES:
            with self.subTest(case=name):
                text = mutate(REGISTRY)
                self.assertNotEqual(text, REGISTRY)
                err, ensure, unchanged = self.run_cli(text, "--apply")
                self.assertIsNotNone(err)
                self.assertIn(want, str(err))
                ensure.assert_not_called()
                self.assertTrue(unchanged)

    def test_valid_graphql_with_inline_comment_accepted(self):
        text = REGISTRY.replace("    status: planned\n", "    status: planned\n    graphql: [switchProfile, listProfiles] # fields\n", 1)
        err, _, _ = self.run_cli(text)
        self.assertIsNone(err)

    def test_unicode_space_cannot_fake_an_owner_decision(self):
        parity = REGISTRY.replace("targets: [server, web, tvos, ipad, windows]\n",
                                  "targets: [server, web, tvos, ipad, windows]\nfullParity: [tvos]\n", 1)

        def registry(entry):
            return parity.replace("    status: planned\n", f"    status: planned\n    unsupported:\n{entry}\n", 1)

        for name, entry in (("NBSP before comment", "      tvos:\u00a0# (owner 2026-12-29)"),
                            ("ideographic space", "      tvos:\u3000# (owner 2026-12-29)")):
            with self.subTest(refused=name):
                text = registry(entry)
                err, ensure, unchanged = self.run_cli(text, "--apply")
                self.assertIsNotNone(err)
                self.assertIn("has no reason", str(err))
                ensure.assert_not_called()
                self.assertTrue(unchanged)
        for name, entry in (("plain", "      tvos: Later (owner 2026-12-29) # note"),
                            ("quoted", '      tvos: "Later (owner 2026-12-29)" # note'),
                            ("unicode space in value", "      tvos:\u00a0Later (owner 2026-12-29)")):
            with self.subTest(accepted=name):
                err, _, _ = self.run_cli(registry(entry))
                self.assertIsNone(err, name)

    def test_leading_unicode_space_on_a_structural_line_refused(self):
        parity = REGISTRY.replace("targets: [server, web, tvos, ipad, windows]\n",
                                  "targets: [server, web, tvos, ipad, windows]\nfullParity: [tvos]\n", 1)
        for space in LEADING_UNICODE_SPACES:
            for name, text in (
                ("decision header", parity.replace("    status: planned\n", f"    status: planned\n    {space}unsupported:\n      tvos: Later\n", 1)),
                ("status", parity.replace("    status: planned", f"    {space}status: typo", 1)),
                ("block entry", parity.replace("    status: planned\n", f"    status: planned\n    unsupported:\n    {space}  tvos: Later\n", 1)),
            ):
                with self.subTest(space=hex(ord(space)), line=name):
                    err, ensure, unchanged = self.run_cli(text, "--apply")
                    self.assertIsNotNone(err)
                    self.assertIn("non-canonical leading whitespace", str(err))
                    ensure.assert_not_called()
                    self.assertTrue(unchanged)

    def test_embedded_separator_refused_before_any_ticket_or_write(self):
        for name, sep in (("CR", "\r"), ("VT", "\x0b"), ("NEL", "\x85"), ("PS", "\u2029")):
            with self.subTest(separator=name):
                text = REGISTRY.replace("windows]", "windows]" + sep + "# owner note", 1)
                err, ensure, unchanged = self.run_cli(text, "--apply")
                self.assertIsNotNone(err)
                self.assertIn("line separator featurecheck does not split on", str(err))
                ensure.assert_not_called()
                self.assertTrue(unchanged)

    def test_crlf_registry_still_accepted(self):
        err, _, _ = self.run_cli(REGISTRY.replace("\n", "\r\n"))
        self.assertIsNone(err)

    def test_commented_matching_targets_still_accepted(self):
        err, _, _ = self.run_cli(REGISTRY.replace("windows]", "windows] # commented", 1))
        self.assertIsNone(err)


class DecisionValidationTest(unittest.TestCase):
    PARITY = REGISTRY.replace("targets: [server, web, tvos, ipad, windows]\n",
                              "targets: [server, web, tvos, ipad, windows]\nfullParity: [ipad]\n")

    def run_cli(self, text):
        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory) / "features.yaml"
            path.write_text(text)
            gaps = path.with_name("gaps")
            gaps.write_text("GAPS (1 planned):\n  web/ux (1): ab-loupe\n")
            with mock.patch.object(pgt, "REGISTRY", path), mock.patch.object(
                pgt, "ensure_ticket", return_value="CORE-1234"
            ) as ensure:
                try:
                    pgt.main(["--gaps-file", str(gaps)])
                    return None, ensure
                except ValueError as err:
                    return err, ensure

    def test_commented_fake_owner_refused_before_side_effects(self):
        fake = self.PARITY.replace("ipad: No keyboard.", "ipad: Later # (owner 2026-12-29)")
        err, ensure = self.run_cli(fake)
        self.assertIsNotNone(err)
        self.assertIn("owner decision", str(err))
        ensure.assert_not_called()

    def test_quoted_owner_reason_is_valid(self):
        ok = self.PARITY.replace("ipad: No keyboard.", 'ipad: "Later (owner 2026-12-29)" # note')
        pgt.validate_decisions(ok, *pgt.parse_registry_meta(ok)[:2])
        self.assertIsNone(self.run_cli(ok)[0])

    def test_actual_registry_passes_in_memory(self):
        text = (pathlib.Path(__file__).resolve().parents[1] / "testing" / "features.yaml").read_text()
        targets, parity, ids = pgt.parse_registry_meta(text)
        self.assertTrue(ids)
        pgt.validate_decisions(text, targets, parity)

    def test_duplicate_applies_and_missing_colon_rejected(self):
        dup_applies = REGISTRY.replace("applies: [web, ipad, windows]", "applies: [web, web]")
        with self.assertRaisesRegex(ValueError, "duplicate applies target"):
            pgt.validate_decisions(dup_applies, *pgt.parse_registry_meta(dup_applies)[:2])
        no_colon = REGISTRY.replace("      ipad: No keyboard.", "      ipad No keyboard.")
        with self.assertRaisesRegex(ValueError, "unsupported entry"):
            pgt.validate_decisions(no_colon, *pgt.parse_registry_meta(no_colon)[:2])


class ValidateTest(unittest.TestCase):
    def run_main(self, gaps_text, registry=REGISTRY, extra=()):
        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory) / "features.yaml"
            path.write_text(registry)
            gaps = path.with_name("gaps")
            gaps.write_text(gaps_text)
            with mock.patch.object(pgt, "REGISTRY", path), mock.patch.object(
                pgt, "ensure_ticket", return_value="CORE-1234"
            ) as ensure:
                try:
                    return pgt.main(["--apply", "--gaps-file", str(gaps), *extra]), ensure, path.read_text()
                except ValueError as err:
                    self.assertEqual(path.read_text(), registry)
                    ensure.assert_not_called()
                    return err, ensure, None

    def test_stale_excluded_surface_creates_nothing(self):
        # cheat-sheet marks ipad unsupported; a stale gaps file still lists it.
        err, _, _ = self.run_main("GAPS (1 planned):\n  ipad/ux (1): cheat-sheet\n")
        self.assertIsInstance(err, ValueError)
        self.assertIn("does not apply", str(err))

    def test_invalid_later_group_blocks_earlier_writes(self):
        gaps = "GAPS (2 planned):\n  web/ux (1): ab-loupe\n  ipad/ux (1): cheat-sheet\n"
        err, ensure, _ = self.run_main(gaps)
        self.assertIsInstance(err, ValueError)

    def test_rejections(self):
        for line, why in (
            ("web/ux (1): nope", "unknown feature"),
            ("web/auth (1): ab-loupe", "area"),
            ("server/ux (1): ab-loupe", "server"),
            ("macos/ux (1): ab-loupe", "unknown"),
            ("tvos/ux (1): ab-loupe", "does not apply"),
            ("tvos/ux (1): other", "ticketed"),
            ("web/ux (2): ab-loupe, ab-loupe", "repeats"),
        ):
            with self.subTest(line=line):
                err, _, _ = self.run_main(f"GAPS (1 planned):\n  {line}\n")
                self.assertIsInstance(err, ValueError)
                self.assertIn(why, str(err))

    def test_valid_retry_and_only_still_work(self):
        # Only the valid group is selected; the stale one is not validated.
        gaps = "GAPS (2 planned):\n  web/ux (1): ab-loupe\n  ipad/ux (1): cheat-sheet\n"
        rc, ensure, text = self.run_main(gaps, extra=("--only", "parity-web-ux"))
        self.assertEqual(rc, 0)
        self.assertEqual(ensure.call_count, 1)
        self.assertIn("web: CORE-1234", text)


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

    def test_short_id_and_duplicate_matches_share_ascii_grammar(self):
        self.assertEqual(pgt.short_id("ticket:core-1:q_2:A2B-42"), "A2B-42")
        for bad in (None, "CORE-123\n", "CORE-\uff11\uff12", "CORE-123extra", "ticket:core:main:CORE-123:extra"):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                pgt.short_id(bad)
        self.assertEqual(
            pgt.duplicate_matches({"warnings": ["DUPLICATE_ID: similar to A2B-0200, (ticket:core:main:CORE-0300)."]}),
            ["A2B-0200", "ticket:core:main:CORE-0300"],
        )
        self.assertEqual(pgt.duplicate_matches({"warnings": ["similar to CORE-0200extra, CORE-\uff10\uff12\uff10\uff10"]}), [])

    def test_create_response_must_carry_a_full_ascii_ticket_id(self):
        tasks = FakeTasks()
        for item in ({"ticketId": "ticket:core:main:CORE-123\n"}, {"ref": "ticket:core:main:CORE-123extra"}):
            with self.subTest(item=item), mock.patch.object(
                tasks, "create", return_value={"outcome": "OK", "items": [item]}
            ), self.assertRaises(ValueError):
                self.ensure(tasks)


if __name__ == "__main__":
    unittest.main()
