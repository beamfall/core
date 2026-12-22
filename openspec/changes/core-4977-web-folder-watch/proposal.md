# Choose what clicking a video does, and watch beside the folders

Ticket: CORE-4977 (`queue:core:main`)

## Why

A Library of training videos is browsed to play them, yet a card always opens the details page first. Watching one also leaves the folders behind, so moving to the next video means going back and finding the place again.

## What changes

- Each Library remembers, in this browser, whether clicking a video opens its details or plays it. Until the viewer chooses, clicking works as it does today.
- The Folders view gains a watch layout: the folders, the open folder's videos and a player together. Choosing a video plays it in that player.

## Non-goals

- Syncing either choice between browsers or devices.
- Changing what clicking an image, a song or a folder does.
- A watch party inside the watch layout; the full player keeps that.
