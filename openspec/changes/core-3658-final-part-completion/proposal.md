## Why

CORE-3658: A progress report near the end of resume-eligible audio can mark the entire Media played while a short final Part has yet to start. That clears the listener's saved position.

## What Changes

- Require explicit completion for multipart resume-eligible audio (CORE-3011). Catalog Part boundaries and playback positions use different timing precision.
- Keep the existing near-end completion rule for single-Part resume-eligible audio when the report has reached the final chapter, if present. Keep progress resumable when the catalog cannot establish an unambiguous single-Part timeline.
- Keep the existing thresholds for video and audio without resume.

## Impact

The server's playback projection applies the same decision to online, player-bound and offline reports. The report fields and persisted schema stay the same.
