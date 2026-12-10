# Unmatched records: a page that is quick for the common fix and still powerful

Tickets: CORE-4051, CORE-4052 (`queue:core:main`)

## Why

On the owner's server (2026-12-10) the Unmatched records page held 200+ files in a handful of
groups. Fixing them took too many steps: the panel led with search fields and per-file overrides,
progress was a bare counter, the list was a short scroll box, and the library dropdown looked like
a list filter while it only picked the rescan target (CORE-4052). Content that is not in any
catalog (training videos) had no way out except hiding it.

## What changes

- The library selector filters the list ("All libraries" by default). Queue rows carry their
  library (`UnmatchedItemInfo.libraryID`), and the rescan button names the library it rescans.
- "Clear queue" becomes "Hide all from this list…", with "Nothing is deleted" beside the button.
- The group panel shows a one-line reason, the best candidate with a primary "Match all N", then
  the other candidates. Catalog search, catalog ID and per-file fixes sit behind disclosures.
- A bulk match shows a progress bar (done, failed, total), then a result summary that lists
  failures.
- The left list fills the page height and has search (name or folder), sort (most files, closest
  to matching, lowest score, name) and reason filters (just under the threshold, no result,
  ambiguous) with counts.
- Groups can be multi-selected for a bulk match to each group's best candidate, or for hiding.
- j/k move between groups, x toggles selection, Enter matches the focused group's best candidate.
- "Match all N" can show a preview first: how many files go to which title.
- "Not a catalog title?" offers "Ignore this folder" (the existing suppression). "Keep as personal
  video" and "Move to another library or type" need server mutations and land in a follow-up; the
  page shows them only once the server offers them.

## Non-goals

- Undo of a completed match needs a server unassign; it is a follow-up, not this change.
- Per-library thresholds (CORE-4054) and candidate origin countries (CORE-4053).

## Mockup

Owner-approved mockup: `unmatched-redesign.html` with desktop and mobile captures, in the
CORE-4051 notes.
