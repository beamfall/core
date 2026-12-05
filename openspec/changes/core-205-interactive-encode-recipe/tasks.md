## 1. Contract

- [x] 1.1 Define the first-slice profile bounds, codec choices, queue/reorder prohibitions, hardware
  selection boundary, and transport-free plan.

## 2. Encoder plan

- [ ] 2.1 Add the immutable validated interactive profile and plan types.
- [ ] 2.2 Add closed software, NVENC, QSV, VA-API, VideoToolbox, and AMF low-delay recipes, falling
  back to software when the selected accelerator has no reviewed recipe.
- [ ] 2.3 Add Opus low-delay framing and prove ordinary Rendition/HLS arguments remain unchanged.

## 3. Verification

- [ ] 3.1 Cover every boundary and encoder recipe with exact argument assertions and banned-token
  checks.
- [ ] 3.2 Run strict OpenSpec validation, formatting, focused unit tests, vet, and static diff checks.
- [ ] 3.3 Defer spawn, RTP/WebRTC, PLI, adaptation, synthetic producer, and measured latency gates to
  later CORE-205 slices.
