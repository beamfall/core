# Unmatched records: exits, a simpler fix panel, batch progress, a filterable list and bulk actions

Ticket: CORE-4051 (`queue:core:main`). Related: LISTCTL-1 (status tabs and scoped bulk action).

## Why

The owner's review of Console → Unmatched records (2026-12-10) found that the page assumes every
file belongs in a catalog, buries the one good guess under a search form, reports a bulk match
only at the end, calls a hide-everything action "Clear queue", and shows a short list that cannot
be searched, sorted, filtered or worked from the keyboard. An operator with a few hundred rows
has to open each group in turn.

## What changes

- **Exits for content that is not in the catalog.** Each group's panel gains a "Not in the
  catalog?" block with three ways out: keep the items as personal videos (they stay in the library
  under their file names and leave the list), move them to another library or type (opens
  Manage → Libraries, where the folder is moved into a library of the right type), and ignore the
  folder (hides every item in the group).
- **"Clear queue" becomes "Hide all records"**, with "Nothing is deleted" written next to the
  button and in its confirmation.
- **A simpler group panel.** One line says why the group did not match. The best candidate the
  scan recorded is shown on its own with a primary "Match all N" button. Search, a pasted catalog
  ID, the other candidates and per-file choices sit behind a "More ways to match" disclosure,
  open by default only when there is no best candidate.
- **Batch progress and a result summary.** Every page-level batch (match, hide, keep) shows a
  progress bar with done/total while it runs and a summary of how many succeeded and which items
  failed when it ends.
- **A list that fills the height** of the window, with a search box, a sort (most items, lowest
  score) and a reason filter (all, low score, no result, ambiguous).
- **Bulk and keyboard actions.** Each group row has a checkbox. With rows selected, the page offers
  "Match selected" (only groups with a recorded best candidate, after a preview listing each
  group and its candidate) and "Hide selected". A row whose best candidate is near the threshold
  (within 10 points) and whose title equals the folder's title gets a one-click "Accept".
  `j` and `k` move between groups and `Enter` moves focus into the open group's panel.

## Gaps (existing GraphQL fields only)

This change does not alter wire, GraphQL or contracts. The following parts of the review need a
server field that does not exist today and are recorded for follow-up:

- **Undo after a bulk match or hide.** There is no mutation that removes an applied match or
  restores a dismissed queue row, so the summary offers no undo.
- **Personal video and ignored folder persistence.** Both exits use `dismissUnmatched`, which hides
  the row until the next scan; there is no field that marks Media as personal or excludes a folder
  from matching.
- **Move to another library or type.** `moveManagedPath` moves within one library only, so the exit
  links to Manage → Libraries instead of moving the files itself, and bulk move is not offered.

## Non-goals

- No change to grouping, reasons, the Fix Match search or the Unmatched Record inbox.
- No status tabs (LISTCTL-1).

## Failure modes

- A batch keeps going when one item fails, then names the failed items; the queue reloads from the
  server afterwards, and if the reload fails the rows are dropped rather than left actionable.
- While a batch runs, selection, keyboard navigation and every other write are locked.
- Keyboard shortcuts are ignored while focus is in a text field, select or open dialog.

## Acceptance evidence

- Unit tests for the list search, sort, reason filter and one-click rule.
- `e2e/manage.spec.ts` (the unmatched bulk-match test) drives filter, keyboard navigation, the bulk-match preview and the
  progress summary against stubbed queue responses. Visual baselines at mobile and desktop widths
  are recorded by the landing run, not in this change.
- Strings in en, fr (served for fr-CA), de, es and pt.

## Rollback

Revert the commit. The change is web-only and stores nothing.
