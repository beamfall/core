## 1. Copied-audio peak primitive

- [ ] 1.1 Add codec-dispatched conservative copied-audio peak bounds.
- [ ] 1.2 Add saturating arithmetic and fail-closed unknown handling.

## 2. Verification

- [ ] 2.1 Cover copied AAC, AC-3, E-AC-3, TrueHD, DTS core and DTS-HD MA.
- [ ] 2.2 Cover unknown codec, invalid facts and overflow.
- [ ] 2.3 Prove playback-info and HTTP-master bandwidth equality.
- [ ] 2.4 Run strict OpenSpec validation, focused tests and repository gates available in the environment.
