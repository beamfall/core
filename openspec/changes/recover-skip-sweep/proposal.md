## Why
CORE-5284 found a sweep with thousands of accumulated failures and no useful per-stage diagnosis. It advanced past failed items permanently for that run.

## What Changes
Retry a failed item once on a subsequent lease, retain the playback preemption rule, distinguish incomplete analysis from a valid no-match and report bounded, non-sensitive failure categories. Do not alter confidence thresholds or manufacture marker times.

## Impact
Skip detection job checkpoints and progress only. Existing counters cannot identify historical failures. Those require a fresh scheduled sweep after deployment.
