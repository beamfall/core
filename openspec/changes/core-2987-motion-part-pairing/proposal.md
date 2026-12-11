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
- GraphQL `media(id)` on an image answers `motionPart { mediaID durationMs }` when the still
  has a paired clip the viewer can see. Both the Parts read and the clip's own Media read run
  under the viewer's LibraryFilter, so a hidden still reads as unknown media and never leaks
  its clip. The client streams the clip through the existing direct-stream route.
- The web image viewer shows a LIVE badge on such an image. Holding the still, or pressing the
  badge, plays the clip muted inline over the still.

## Impact

- Core store, scan, GraphQL and the web viewer. Additive wire change: `Media.motionPart`;
  the conformance goldens are regenerated once by stack 8 with client-core-wire 3.28.0.
  Native clients, the Ambient loop and the plugin-photos side are follow-ups.
- Pairing by Apple ContentIdentifier needs the identifier read from MakerNote and QuickTime
  metadata. It is a follow-up. `pairing_key` records the method (`basename`), never a path.
