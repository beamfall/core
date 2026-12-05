## 1. Specification

- [x] Define authoritative encoded-audio budgeting and copied-media boundary.

## 2. Implementation

- [x] Share FFmpeg's selected audio rate with playback accounting.
- [x] Apply the exact encoded-audio budget to video ladders, caps, and live/composed masters.
- [x] Saturate malformed or overflowing calculations.

## 3. Verification

- [x] Cover stereo AAC, surround E-AC-3, cap fallback, decision/master parity, and overflow.
- [x] Run focused tests and the full affected playback package.
- [ ] Run strict OpenSpec validation, affected tests, and the full gate.
