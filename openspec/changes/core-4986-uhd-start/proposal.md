# UHD startup (CORE-4986)

## Why

The physical tvOS player takes five to nine seconds to advance during UHD startup.

## What Changes

Use aligned two-second segments for live video transcode ladders offering UHD. Preserve the existing grids for other sessions.

## Impact

On-demand UHD transcodes only. Preserve direct play, audio-only and manual quality controls.
