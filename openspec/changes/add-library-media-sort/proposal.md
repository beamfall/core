# Plugin-declared multi-field Media sort in Library browse

Ticket: CORE-3812 (`queue:core:main`).

## Why

Karaoke's songbook reads by disc: label, then disc, then track (assign-media.md section 6). The
browse read sorts by one plugin text field then title (CORE-3362), so it cannot express that order,
and plugin-sdk grid sort keys are a fixed core list. Plugin-sdk v0.6.0 adds `Bundle.MediaSorts`, a
plugin-named order over its own Sortable text Media fields; core has to apply it.

## What Changes

- `libraryItems` accepts `sort: "field:<name>"` naming a Media sort the Library's plugin declares,
  not only a field. The SDK keeps sort names out of the field namespace, so the argument, its
  `field:` prefix and the wire contract are unchanged.
- Such a read orders by each of the sort's fields in turn, ignoring case, then by title, all in the
  requested direction. At each key an item without a value sorts after the items that have one;
  items with no value at any key sort last by title, as a single field sort leaves them.
- `letters` index the first key's valued items. A sort whose key is not a Sortable text field of
  the plugin, or an undeclared name, is refused.

## Impact

- Store: new `fields` browse sort with `SortFields`; graph resolves the plugin's declared sort.
- Needs plugin-sdk v0.6.0 (`MediaSortSpec`); core repins before this lands. No wire change.
- Clients: no change needed to request it; the karaoke songbook offering Disc order is CORE-3136.
