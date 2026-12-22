#!/usr/bin/env python3
# scenario:agent-test-selection
"""Selftest for .corvint/test-read-scopes.json.

Corvint ignores the whole file when one entry is malformed, so every declared
package silently goes back to running on every change. This checks the shape.
`script/test-read-scopes.sh` checks that the declarations are true.
"""

import json
import pathlib
import unittest

ROOT = pathlib.Path(__file__).resolve().parent.parent
SCOPES = ROOT / ".corvint" / "test-read-scopes.json"


def load(text):
    def unique(pairs):
        found = dict(pairs)
        if len(found) != len(pairs):
            raise ValueError("duplicate key")
        return found

    return json.loads(text, object_pairs_hook=unique)


def canonical(path):
    """Whether path is a clean relative path outside .git."""
    parts = path.split("/")
    return not {"", ".", "..", ".git"} & set(parts)


def problems(root, doc):
    found = []
    if set(doc) != {"profile", "packages"} or doc.get("profile") != "corvint-test-read-scopes/0":
        return ["unknown shape or profile"]
    for package, entries in doc["packages"].items():
        if not canonical(package):
            found.append(f"{package}: not a clean relative path")
            continue
        if not any((root / package).glob("*_test.go")):
            found.append(f"{package}: no Go tests there")
        if entries != sorted(set(entries)):
            found.append(f"{package}: entries must be sorted and unique")
        for entry in entries:
            if not canonical(entry.removesuffix("/")):
                found.append(f"{package}: {entry} is not a clean relative path")
                continue
            path = root / entry
            if path.is_symlink() or not (path.is_dir() if entry.endswith("/") else path.is_file()):
                found.append(f"{package}: {entry} is not a file, or a directory ending in /")
    return found


class TestReadScopesTest(unittest.TestCase):
    def test_declarations_are_well_formed(self):
        doc = load(SCOPES.read_text(encoding="utf-8"))
        self.assertTrue(doc["packages"])
        self.assertEqual(problems(ROOT, doc), [])

    def test_bad_declarations_are_reported(self):
        def check(packages):
            return problems(ROOT, {"profile": "corvint-test-read-scopes/0", "packages": packages})

        self.assertEqual(check({"internal/web": ["README.md"]}), [])
        self.assertTrue(check({"internal/absent": []}))
        self.assertTrue(check({"internal/web": ["absent.md"]}))
        self.assertTrue(check({"internal/web": ["docs"]}))
        self.assertTrue(check({"internal/web": ["README.md", "LICENSE"]}))
        for path in ("./README.md", "docs//", "docs/../README.md", "/README.md", ".git/", ""):
            self.assertTrue(check({"internal/web": [path]}), path)
        for package in ("./internal/web", "internal/web/", "internal//web", "../internal/web"):
            self.assertTrue(check({package: []}), package)
        with self.assertRaises(ValueError):
            load('{"packages": {"internal/web": [], "internal/web": []}}')


if __name__ == "__main__":
    unittest.main()
