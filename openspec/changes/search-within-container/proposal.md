# Search within a container's Media

Ticket: CORE-2969 (`queue:core:main`). Design: podcasts design doc §8.2 NEW-PC17.

## Why

A parent's archive (a show with hundreds of children) can only be browsed, not searched. The
archive search runs across a whole Library, so it cannot answer "which of this parent's children
mention X".

## What Changes

- The `entity-media` Source honours the existing `query` argument: when set, it returns only the
  parent's related Media whose title, notes or plugin-declared searchable Media field text
  (a transcript, when one exists) match, ranked by the archive search. No schema change; `query`
  is already a `sourceItems` argument.
- The Entity detail page shows a search box above a container's children and lists the matches.
- Semantic search (ADR-0041) is out of scope.
