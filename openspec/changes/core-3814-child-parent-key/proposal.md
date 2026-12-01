# Parent row key for manual ordinals and grouped child rows

Ticket: CORE-3814 (`queue:core:main`), core part. Blocks CORE-3132 (plugin-music assign media).

## Why

A music release's tracks sit under a disc, and the disc number lives on the group object, not on
each track. Fix Match child pickers already let the operator choose a release and then a track,
but the release key was lost: the stored manual ordinal held only the disc and track numbers, so
the item lookup could not name the release the operator picked. Some providers also give years as
`YYYY-MM`, which child rows rejected.

## What Changes

- `fixMatch` and `fixMatchPreview` take an optional `parentKey`, the key of the parent child row
  the operator picked. It needs a sequence or index, is at most 255 bytes and must be a valid child
  key segment.
- The manual ordinal stores `parent_key` (catalog migration 0159, encrypted library 0025) and
  `mediaOrdinal` exposes `parentKey`.
- Scrapes substitute `{parent}` in ItemLookupTemplate, EntityMaps and artwork maps. Templates and
  maps that name `{parent}` are skipped when no parent key is stored. `{parent}` is not used to
  scope container metadata, because only the operator ordinal carries it.
- ItemsPath with a `[*].` marker flattens nested arrays; GroupSequence reads each row's sequence
  from its group object.
- Child rows accept `YYYY-MM` years.
- The web assign panel sends the picked parent key with the ordinal on preview and Apply.

## Impact

Needs plugin-sdk with `GroupSequence` (CORE-3814 SDK branch) and a repin. Wire contract goldens
are regenerated; publishing the wire version is left to the landing stack.
