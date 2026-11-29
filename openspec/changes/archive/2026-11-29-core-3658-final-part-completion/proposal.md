## Why

CORE-3658: A progress report near the end of resume-eligible audio can mark the entire Media played while a short final Part has yet to start. That clears the listener's saved position.

## What Changes

- Require playback to reach the final Part or chapter before an ordinary report can trigger the existing near-end completion rule for resume-eligible audio.
- Keep progress resumable when the final boundary cannot be determined from the report and catalog. Continue to honor explicit completion.
- Keep the existing thresholds for video and audio without resume.

## Impact

The server's playback projection applies the same decision to online, player-bound and offline reports. The report fields and persisted schema stay the same.
