# Quality per Profile and a sleep timer for video in the web player

Tickets: CORE-3714 (web player: choose streaming quality) and the web half of CORE-3696 (sleep
timer for video), `queue:core:main`.

## Why

The web player already offers Auto and the HLS ladder's rungs and restarts the stream at the
playhead on a pick (CORE-1971), but it remembers one pick for the whole browser, so Profiles that
share a device overwrite each other's choice. The sleep timer exists only on the audio stage, so a
viewer falling asleep to a series has no way to stop playback.

## What Changes

- The remembered quality step is kept per Profile in this browser. A step stored before this
  change still applies until a Profile picks again, which moves it to that Profile.
- The video player's settings sheet gains the sleep timer row: Off, 15, 30, 45 and 60 minutes,
  and When this item ends (and When this chapter ends where the item has chapters). It uses the
  audio stage's timer, fade and pause, and its existing strings.
- A minutes timer carries on into the next item; an end-of-item timer ends with its item, and
  while it is armed Up Next and the "still watching" prompt stand down.

## Non-goals

- Fixed bitrate steps for an item with no HLS ladder: without one the player cannot step down.
- The Apple TV half of CORE-3696.
- No server, wire contract or string changes.
