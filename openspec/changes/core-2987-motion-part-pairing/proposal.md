# Pair stills with their motion clips (CORE-2987)

## Why

A camera roll stores a Live Photo as a still and a short `.mov` with the same basename. Both
import as unrelated Media, so the grid shows every Live Photo twice and the clip has no link
to its still (PHOTOS-LIVE-PAIRING-1).

## What Changes

- Catalog migration 0173 and encrypted-library migration 0032 add `media_motion_part`, which
  pairs a still Media with the Media holding its motion clip.
- After each walk, the scan pairs an image Media with an untrashed video of 1 to 10 seconds in a
  `.mov` whose path differs only by extension, ignoring case. A basename that matches more
  than one image Media or clip pairs nothing.
- `Store.MediaParts` returns a visible Media's files as primary Parts and the paired clip as a
  motion Part. Discovery Sources hide a clip whose still is untrashed.
- Trashing the still shows the clip again, restoring it hides the clip, and deleting either
  side drops the pair. No file is moved or rewritten.

## Impact

- Core store and scan only. No wire change: clients read the motion Part once the wire carries
  Parts (a follow-up), along with hold-to-play and the Ambient loop.
- Pairing by Apple ContentIdentifier needs the identifier read from MakerNote and QuickTime
  metadata. It is a follow-up. `pairing_key` records the method (`basename`), never a path.
