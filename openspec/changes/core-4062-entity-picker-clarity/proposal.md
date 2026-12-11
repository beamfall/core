# Entity picker: search live, load on pick, name the ID kind

Ticket: CORE-4062 (`queue:core:main`).

## Why

Manage Artwork, Item details, Markers and Tags open on the entity picker, whose placeholder said
"Search by title or paste an ID" beside a separate Load button. A first-time operator could not tell
whether typing searches on its own, whether Load is still needed after picking a result, or which
kind of ID the field takes. Picking already loaded the item, so Load only repeated the pick.

## What Changes

- The placeholder says only "Search by title"; helper text under the input, tied to it with
  `aria-describedby`, says to pick a match or paste an ID and press Enter, and names the ID kind
  (media, entity, or media or entity; a list of them for the several-item picker).
- Manage Artwork, Item details and Markers drop their Load button: a pick, or Enter on a pasted
  ID, loads the item at once, as Field locks and Entities already did.
- Tags keeps its Load button only for the Marker target, which is a plain text field with no picker.
- EN and fr-CA copy reviewed; de, es and pt carry the same keys.

## Non-goals

- Changing the search itself, its debounce, paging or kind filtering.
- Changing field labels ("Media ID", "Target ID") or the Console precompute action, which picks
  without loading.
