# Per-item batch field edit (assign media)

Ticket: CORE-3135 (`queue:core:main`), server and web manage part.

## Why

Managers who assign Media (a songbook, a karaoke disc) need to set different titles and artists on
many items at once. `bulkEditApply` writes one value to every selected item, and the per-item
metadata editor edits one item at a time. Neither gives a per-item preview, and neither checks a
field against what the item's plugin declares.

## What Changes

- New manager-gated query `batchEditPreview(edits)` and mutation `batchEditApply(edits)`. Each edit
  is `{mediaID, field, value}`; edits are grouped per Media in first-seen order.
- `title` sets the built-in title. Every other field must be a non-sensitive field the item's
  plugin declares, and its value must parse as the declared type.
- A bad row (unknown or invisible Media, encrypted library, undeclared field, repeated field,
  invalid value) fails that row only, with a problem code; the other rows go through.
- Preview writes nothing and returns each row's old and new values.
- Apply writes every admissible row in one transaction at the manual tier, which locks the fields
  against rescans and hydration. It records a `bulk-edit` op batch that `undoBatch` reverts
  (titles included) and an activity entry.
- Batches are bounded: 500 Media and 5000 edits.
- Web manage: a per-item edit section on the bulk operations page.
- `bulkEditApply` stays for the one-value case.

## Non-goals

- The songbook page (NEW-AM12).
- Publishing a new wire contract version; the goldens are regenerated locally.
