## 1. Specification

- [x] Define conservative scratch reservation, headroom, overflow, and cleanup ownership.

## 2. Implementation

- [x] Add bounded per-session/global reservation accounting to live HLS admission.
- [x] Add operator max/headroom configuration and application wiring.
- [x] Preserve reservations through cleanup debt and release on successful removal.

## 3. Verification

- [x] Cover headroom and global quota refusal before encoder launch.
- [x] Cover overflow, capacity-probe failure, cancellation, cleanup debt, and retry release.
- [ ] Run strict OpenSpec validation, focused tests, vet, and hosted draft-PR checks.

## 4. Merge blockers discovered in review

- [x] Put every live output shape behind exact pre-publication accounting (uniform-grid, keyframe-copy, unknown-duration, composed-picture, and encrypted paths).
- [x] Re-probe before pause/resume and extend cumulative reservations before accounted uploads.
- [x] Cover cumulative long-session, seek-gap, rung-switch, oversized-write, cleanup-race, pause/resume, and external-writer accounting.
