# Bound Plugin Store refresh time (CORE-4728)

## Why

A stalled registry can consume the web client's entire 30-second request window. The browser then discards the verified cache fallback.

## What Changes

- Bound each catalog refresh fetch to ten seconds and the combined network wait to twenty seconds, respecting earlier caller deadlines.
- Preserve stale status, signature verification, retry and package download behavior.

## Impact

Only the Store catalog read path changes. No wire, trust root or persistence changes.
