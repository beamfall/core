# Fold edition groups in Library browse and Entity pages

Ticket: CORE-2475 (follow-up to CORE-2467).

## Decision

The owner delegated the call. Edition folding is on by default, with no setting:

- **Library browse** (`libraryItems`) and the **`all-items` Source** list one card per
  edition group.
- **Person and category pages** (the `entity-media` Source and `mediaForEntity` of an
  Entity whose kind is not a container) list one card per edition group.
- **Container pages and playback** stay whole. A container kind (series, album, season,
  anything registered with `Container`) seeds play-next from its ordered Media, so its
  `entity-media` Source, its page and `MediaForEntity` keep every member, editions
  included. Hooks, the upload planner and next-up keep reading `MediaForEntity` unfolded.
- The **edition picker** is the existing Editions row on the representative's detail page
  (CORE-2439). It already lists the group's other cuts, so the web needs no change.

The representative is the rail rule from CORE-2467, so a browse card, a person-page card
and a Related card name the same cut: among the Media the surface may show (Library,
reveal, certification, trash, extras and, on browse, missing files), the member that is
not itself an edition, else the lowest Media ID. Profile Mute applies after the fold, as
on the rails: a muted representative hides its group and no other cut stands in.

Not folded: search results, random and shuffle Sources, folder view, Entity-kind browse,
`LibraryVisibleMedia` (Jellyfin compat) and Home Sources other than `all-items`. Those
either list files, list Entities or must find each cut by name.

## What Changes

- Store: one SQL walk ranks each edition group's visible members. Library browse applies
  its filters and text to every cut first, then folds the survivors, so a group shows when
  any cut matches, under the representative among the matches; Mute runs after the fold.
  Facets count the folded, unmuted cards. The date-sort SQL path declines on a plane
  holding any `edition-of` relation, so the folding Go path serves it. The `all-items`
  selection applies its field and Entity filters inside the fold too, with the
  representative chosen over every visible Library so the per-Library cursor arms agree.
- Store: the `entity-media` Source folds for non-container kinds as well as for rail reads
  that pass `excludeEditionGroupOf`. New `MediaForEntityPage` is `MediaForEntity` as a page
  lists it; the Graph `mediaForEntity` field reads it.
- No wire change: the same fields and arguments return fewer rows.

## Trade-offs

- Browse reads the fold's group pairs and loads filter values for every cut, not one per
  group, and runs the Mute check over every cut once. That is the pre-fold cost.
- Cost: the fold walks each group once per member, the sum of the squared group sizes over
  the plane; the `entity-media` fold walks a group once per credited member. Groups are a
  handful of cuts, so both stay small. If folding spreads to wider reads, resolve each group
  once (a stored group key) instead.

## Verification

Store regressions for catalog and encrypted planes: one browse card per group on the Go and
date paths, `all-items`, the person page, a hidden parent's fallback, an edition-only text or field match
(browse and `all-items`), Mute after the fold, and
containers plus `MediaForEntity` unchanged. Graph regressions for the person and container
`entity-media` Source and `mediaForEntity`. Title-cursor index-plan tests stay green.
