# Web Up Next at episode credits

## Why

CORE-5285 (queue-next-up, markers-skip). The Web player waits until the last 15 seconds of playback to offer the next episode, even when the current episode already declares its credits. The countdown also ignores the resolved profile autoplay policy.

## What changes

- At a valid episode credits range, offer the playable successor already issued to the player.
- Reuse the existing player card, a cancellable countdown when autoplay is allowed, and the manual option to skip to the exact end of the credits.
- Keep dismissal for the current episode through seeking, issuance refresh and media end. Keep Watch Party and still-watching ownership.

## Scope

Web player only. Marker detection, authored marker values, server issuance, and other clients keep their existing contracts.
