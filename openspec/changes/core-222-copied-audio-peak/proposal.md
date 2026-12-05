# CORE-222: Codec-aware copied-audio peak accounting

## Why

Audio-only HLS currently treats every copied codec other than TrueHD as DTS-HD Master Audio. That
misclassifies ordinary AAC, AC-3 and E-AC-3 as roughly 24.5 Mbit/s, causing false remote-cap
refusals and dishonest ABR metadata. Unknown and malformed source facts can also reach unchecked
integer arithmetic.

## What changes

- Dispatch copied-audio peak bounds by the normalized source codec.
- Use conservative codec/protocol maxima for AAC, AC-3, E-AC-3, TrueHD, DTS and DTS-HD MA.
- Saturate all channel/rate/depth multiplication and mux-overhead addition.
- Treat an unknown copied codec as unbounded instead of guessing it is DTS-HD MA.
- Keep encoded-audio rate selection and mux budgeting in CORE-221; this change consumes that
  boundary without duplicating its encoder table.

## Impact

The playback decision, signed HLS grant and generated master continue to carry one identical
`BANDWIDTH` value. Common copied codecs stop receiving the DTS-HD MA bound, while unknown or
malformed copied streams fail closed against configured caps.

