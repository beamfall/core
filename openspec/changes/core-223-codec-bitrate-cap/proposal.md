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
- Synthesize a lower-bitrate single-rung floor when the ceiling cannot fit any fixed rung, and fail
  closed when selected audio plus mux overhead leaves no legal positive video budget.

## Impact

The change requires additive fields in the signed stream-token payload and touches playback
selection, ladder reconstruction, and their tests. Those fields are reserved for the coordinated
client-core wire 3.19 publication after the already allocated 3.16-3.18 batches land consumer-first;
this change must not publish them into an earlier batch. It does not change entitlement or account
boundaries and does not infer peak bandwidth from source averages.
