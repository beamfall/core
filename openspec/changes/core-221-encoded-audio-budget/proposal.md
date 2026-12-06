# Account for encoded audio in HLS video bandwidth

## Ticket

CORE-221

## Why

Video HLS rungs reserve a fixed 256 kbit/s for audio and muxing, while the encoder now selects
explicit channel-scaled audio rates up to 640 kbit/s. Playback can therefore under-advertise a
variant and derive a bitrate-cap height from a total smaller than the bytes it configured FFmpeg
to produce.

## What changes

- Make the FFmpeg audio bitrate selector the shared authority for encoder arguments and playback
  bandwidth accounting.
- Derive encoded-audio plus the existing conservative 128 kbit/s fMP4/HLS overhead allowance from
  the exact signed audio profile. The allowance remains separate from the encoder's average target:
  a 192 kbit/s stereo AAC target therefore advertises a 320 kbit/s audio-and-mux budget.
- Apply FFmpeg audio maxrate/buffer controls (and constant-rate Opus) and verify generated high-
  entropy AAC, E-AC-3 and Opus fMP4 segments remain within the advertised allowance.
- Use that budget for playbackInfo, live-session masters, composed live output, and bitrate-cap rung
  selection with saturating arithmetic.
- Reject malformed channel counts before argv construction and invalidate ready public/encrypted
  precomputes whose stored bandwidth belongs to the legacy 256 kbit/s reserve model.
- Keep copied-audio and copied-video peak accounting outside this change until measured source
  evidence is available under CORE-220/CORE-222.

## What does not change

- Video maxrate values, codec choice, resolution vocabulary, and client capability negotiation do
  not change.
- No source bitrate is guessed for copied media.
- No new token field is required: the existing signed HLS audio codec/channel profile reconstructs
  the same budget at the byte layer.
