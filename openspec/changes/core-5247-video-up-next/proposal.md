# Keep TV Up Next available while an episode is paused

## Why

CORE-5247. Home currently omits a show from Up Next while one of its episodes is in Continue Watching. Viewers need both the episode to resume and the next episode they can start.

## What changes

For the video Up Next source, use the last resumable episode in play order as the starting point for finding a later unwatched episode. Retain the existing audio and unscoped source behavior.

## Impact

The Home shelves share the same catalog and progress records. This changes source selection without changing the wire contract or stored progress.
