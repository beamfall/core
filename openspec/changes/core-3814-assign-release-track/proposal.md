# Assign a track by artist, release and track

Ticket: CORE-3814 (`queue:core:main`), core part.

## Why

A track that exists on several releases (an album, a deluxe edition, a compilation) cannot be
assigned to one specific release today. Fix Match can pick a candidate and a manual ordinal, but the
lookup has no way to name the release the operator chose, so the album link, the disc and track
ordinal and the cover come from whichever release the scraper resolves first, and a refresh can move
the track to a different release.

## What Changes

- Scrapers may name `{parent}` in a lookup template and in map path predicates. It substitutes the
  key of the row the operator chose at the penultimate child level (the release). A lookup whose
  template names `{parent}` and has no parent is refused without fetching, and such a scraper is
  manual-only: automatic identification skips it.
- Map paths (`FieldMap`, `ArtworkMap`, `ItemFieldMap`, `ItemArtworkMap`) substitute `{sequence}`,
  `{index}` and `{parent}`; a path naming an unknown value is unresolved.
- `fixMatch` and `fixMatchPreview` take an optional `parentKey`. It needs a sequence or index, must
  be a row key at the penultimate child level for the candidate, and the last level listed under it
  must hold a row with the chosen sequence or index.
- The manual ordinal stores the parent key (`media_operator_ordinal.parent_key`), so refreshes keep
  the chosen release. Export carries it.
- After a parent-keyed apply, the one-cardinality Media relations the scraper wrote for that Media
  (the album-track link) are operator-locked, so rehydration from another scraper cannot move them.
- Child rows parse a partial date (`YYYY-MM`, `YYYY-MM-DD`) as their year.
- An entity map whose path is `$` takes the document root as one element.
- With plugin-sdk v0.7.7: grouped child listings (`GroupsPath`, `GroupSequence`), row `Detail`
  strings, `EntityMap.KindRelations`, the `parentKey` and `detail` wire fields (wire 3.27.0) and the
  web Assign panel.

## Non-goals

- Native clients' Assign surfaces.
- Automatic release selection: the parent comes only from an operator.

## Failure modes

- An unknown parent, a parent the candidate does not list, or a parent whose tracks lack the chosen
  ordinal is refused before any write.
- A refused apply changes neither the ordinal nor the Media's Entity links.
