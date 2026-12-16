## Why
CORE-4619 recovers the lyrics layout from the player preview. Wide metadata can crowd out lines, and slow reads leave a blank panel.

## What Changes
Bound artwork and metadata beside lyrics. Delay loading placeholders for fast reads and retain a localized empty result.

## Impact
Web audio stage only. Keep the existing lyrics source, timing, scrolling and playback. No network services, persistence or wire changes.
