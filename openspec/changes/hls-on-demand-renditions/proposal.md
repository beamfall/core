# Encode HLS renditions on demand

CORE-4646 and CORE-4649

## Why

Paired HLS spends CPU encoding a neighbouring quality even when the viewer never
switches. A busy server can trade slower uncached quality switches for higher throughput.

## What Changes

Add an opt-in startup setting that uses the existing single-rendition path.
Keep the full adaptive ladder, encoder policy, admission limits and default pairing.
An uncached quality switch can replace the current encoder.

## Impact

Only live HLS sessions eligible for paired output change. No client API, storage
format or migration changes are required. Disable the option and restart to restore pairing.
