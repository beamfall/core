# Web browse cards: no preview clip for films and TV

Ticket: CORE-0391 (`queue:core:main`), residual of ASSET-1-CLIENT.

## Why

The owner decided on 2026-11-23 (CORE-3407) that film and TV cards never play a preview clip:
previews are for clips, music videos, ambient, karaoke and home videos. tvOS, iPad and the Mac
Manager apply that rule through one policy (`FocusPreviewPolicy`), but the web Viewer card still
starts a muted loop after a 400 ms hover or keyboard-focus dwell on every video, films included.

## What Changes

- A web policy, `cardPreviewAllowed`, decides whether a card may preview: only Media, whose
  Library is found in the navigation manifest, and whose Library plugin is not `filmtv`. An item
  whose Library cannot be told never previews, matching the Apple rule.
- `MediaItemCard` checks the policy before it starts the hover or focus dwell, so a film or TV
  card never asks for preview info and keeps its artwork.
- The session context moves to `lib/sessionContext.ts` with a `useManifest` hook that returns
  null outside a SessionProvider, so a card reads the manifest without needing a session.
- `docs/design/visual-contracts.md` records the film and TV rule under the preview-clip card
  contract.

## Non-goals

- Server changes: `/api/preview-info` and the wire contract are unchanged.
- Android TV, which still previews films; that client is tracked separately.
