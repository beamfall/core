# Per-container skip offsets

Ticket: CORE-3670 (`queue:core:main`).

## Why

Listeners want to skip a fixed intro and outro for every item of a collection (a followed feed's
parent container), and want that to follow them across devices. Per-container speed is already a
per-Profile server preference; skipping is not.

## What Changes

- Two more per-Profile preferences, keyed by the container Entity id like the container speed:
  `playback.skip-first.container.<id>` and `playback.skip-last.container.<id>` (whole seconds).
  They use the existing `clientPrefs` / `setClientPref` storage: no migration, no wire change,
  and a Profile reads and writes only its own.
- Web audio player: the settings sheet edits both offsets; playback applies them.
- Apple and Android clients are out of scope (separate tickets).

## Impact

Web client only. No schema, wire or migration change.
