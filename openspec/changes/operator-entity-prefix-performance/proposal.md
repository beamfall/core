# Bound operator Entity prefix search by visible Library

Ticket: CORE-3131 performance follow-up (PR #166, `queue:core:main`).

## Why

The operator Entity picker is capped at 50 results, but its shared-catalog query previously sorted
every matching Entity before applying that cap. A million-Entity catalog therefore took hundreds
of milliseconds for actor, studio, category and other plugin-declared kinds.

A kind-first title index makes an ordinary visible prefix fast, but it still walks matching titles
from restricted Libraries before testing the caller's visible-Library set. That both loses the
latency bound when hidden rows share the prefix and makes response time vary with restricted title
prefixes. The seek must start with a visible Library, not merely filter one after the title range.

## What Changes

- Add the same partial covering index to the shared and encrypted catalogs, ordered by Library,
  kind, case-insensitive title and Entity ID. Trashed Entities stay outside the index.
- Seek one page of at most 50 rows in each visible Library, then merge those bounded pages by the
  existing SQLite-NOCASE title and ID order. A Library ID final tie-break makes otherwise identical
  cross-plane Entities deterministic without dropping either result.
- Pin the query plan to a Library + kind + title range with no temporary sort, and cover a large
  matching prefix in a Library the caller cannot see.

## Storage and migration cost

The index deliberately repeats Library ID, kind, title and Entity ID to avoid table reads on the
interactive path. A representative 100,000-row SQLite fixture with 4 KiB pages measured 7,356,416
additional bytes (73.6 bytes per live Entity), approximately 70 MiB per million live Entities.
Actual size varies with identifier and title length. The trade is accepted because the index is
partial (trashed rows are omitted), replaces an unbounded interactive scan, and is mirrored only
inside each encrypted Library's own catalog. The migration builds the index once when that catalog
upgrades; ordinary Entity writes thereafter maintain one additional index entry.

## Non-goals

- Changing SQLite's existing ASCII-only `NOCASE` semantics or prefix escaping.
- Adding fuzzy, substring or cross-kind behavior to the operator picker.
- Changing Reveal, sealed-Library or result-limit policy.
