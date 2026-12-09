## 1. Specification

- [x] Define when the live master may declare CODECS.

## 2. Implementation

- [x] Pin libx264 profile, and level for rungs of 1080p or smaller.
- [x] Declare CODECS for qualifying rungs of software-encoded sessions.

## 3. Verification

- [x] Cover the rung rule, the master text and the per-session encoder gate.
- [x] Check the value against a real libx264 init segment.
- [x] Run strict OpenSpec validation, focused tests and lint.
