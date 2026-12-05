## 1. Contract

- [x] 1.1 Define the first-slice profile bounds, codec choices, queue/reorder prohibitions, hardware
  selection boundary, and transport-free plan.

## 2. Encoder plan

- [x] 2.1 Add the immutable validated interactive profile and plan types.
- [x] 2.2 Add closed software, NVENC, QSV, VA-API, VideoToolbox, and AMF low-delay recipes, falling
  back to software when the selected accelerator has no reviewed recipe.
- [x] 2.3 Add Opus low-delay framing and prove ordinary Rendition/HLS arguments remain unchanged.
- [ ] 2.4 Implement the exact interactive hardware-recipe probe and persist its build-bound verdict;
  until then production hardware planning remains unavailable and falls back to software.

## 3. Verification

- [x] 3.1 Cover every boundary and encoder with complete ordered argument goldens and closed-token
  assertions proving no caller source/destination path, muxer, file, or network value enters a plan;
  exact hardware goldens may contain only Core's selected render-device path.
- [x] 3.2 Run strict OpenSpec validation, formatting, focused unit tests, vet, and static diff checks.
- [x] 3.3 Defer spawn, RTP/WebRTC, PLI, adaptation, synthetic producer, and measured latency gates to
  later CORE-205 slices.
