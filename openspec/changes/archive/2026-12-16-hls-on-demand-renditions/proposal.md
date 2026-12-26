# Encode HLS renditions on demand

CORE-4646 and CORE-4649

## Why

Paired HLS spends CPU encoding a neighbouring quality even when the viewer never
switches. A busy server can trade slower uncached quality switches for higher throughput.

## What Changes

Add an opt-in startup setting that uses the existing single-rendition path.
Keep the full adaptive ladder, admission limits and default pairing.
For balanced 4 Mbps 720p software H.264 on Apple silicon, on-demand mode
can use faster motion search on simple 8-bit SDR sources (CORE-4668).
This can increase segment size within the existing rate controls.
An uncached quality switch can replace the current encoder.

## Impact

The setting applies to live HLS sessions. No client API, storage
format or migration changes are required. Disable the option and restart to restore pairing.
