# Enforce per-codec bitrate caps on HLS

Ticket: CORE-223.

## Why

`VideoCodecCapability.maxBitrate` currently refuses oversized direct playback but is dropped when
Beamfall constructs the normal live HLS ladder and when it selects a ready precomputed rendition.
A client can therefore receive a transcoded or cached stream above the decoder ceiling it declared.

## What changes

- Carry independent H.264 and HEVC whole-variant bitrate ceilings through ladder selection and the
  signed HLS grant so playback-info and the byte route reconstruct the same rung set.
- Filter live rungs by their advertised peak bandwidth, including the encoder audio/mux allowance.
- Require a ready precomputed rendition's recorded whole peak bandwidth to fit the declared ceiling
  for its codec; an incompatible cache entry falls back to live HLS.
- Preserve the existing lowest-rung behavior when a positive ceiling is below every fixed rung.

## Impact

The change is additive to the internal signed stream-token payload and touches only playback
selection, ladder reconstruction, and their tests. It does not change entitlement or account
boundaries and does not infer peak bandwidth from source averages.
