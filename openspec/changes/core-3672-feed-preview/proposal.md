# Play an item from a feed preview before following

Ticket: CORE-3672 (`queue:core:main`).

## Why

The follow panel previews a feed's metadata but cannot play anything, so a listener must follow
before hearing one item.

## What Changes

- Add the `previewFeed` mutation: reads a public feed through the existing egress-guarded engine,
  lists recent items, and for a chosen item registers a provisional Media and returns its ID.
- The Media streams through the existing proxy-tee path. No Subscription row is created.
- Playback progress made on a preview is copied to the catalogue Media when the listener follows.
- Additive wire change: one new mutation field and two result types.

## Non-goals

- Client UI (web, Apple, Android) for the preview list.
- Persisting preview streams across a server restart (the client calls `previewFeed` again).
