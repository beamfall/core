# libraryEntities sends no Entity whose Media a ceiling hides

Ticket: CORE-3832 (`queue:core:main`).

## Why

The `libraryEntities` read (the Photos Places list, and every Entity-kind browse) listed every
untrashed Entity of a kind. Its `mediaCount` already honoured the certification ceiling, so a
managed Profile received Places whose every photo it may not see, with `mediaCount` 0 and the
place name in `title`. Clients hid those cards; the server still sent the names.

## What Changes

- Under a certification ceiling for the Library's plugin that hides Media from browse, an Entity
  that reaches Media (its own or its child Entities') but none the caller can see is left out of
  the kind totals, `total`, the page and `letters`, and is not named as a parent or counted as a
  child on another card.
- Visibility is the Media browse's: a Locked ceiling and an AccessGrant keep the Entity, as they
  keep its Media. An Entity that reaches no Media at all is unchanged, as are unrestricted reads.
- The same rule covers Entity search, the Entity detail read (a hidden Entity reads as not
  found), related Entities, shared-neighbor matches, the operator name picker and the
  `entity-items` layout source (the home Places grid). These reads have no browse plan, so an
  Entity reaches its own Media and the Media of Entities that link to it.
- No wire change: `mediaCount` keeps reporting the visible count.
- Reach is multi-level (CORE-3833): an Entity reaches the Media of its descendants through up to
  four relation hops, so an Entity with no Media of its own whose descendants' Media are all
  hidden is hidden too. Card credits and container links on visible cards never name a
  hidden-only target Entity.
