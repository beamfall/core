## 1. Server

- [x] 1.1 Override table in catalog (0169) and encrypted-library (0030) planes, store accessors
- [x] 1.2 Apply the turn in the ffmpeg scaler and the derivative stamp
- [x] 1.3 `artwork.Service.RotateImage` and the `rotateMedia` mutation
- [x] 1.4 Publish client-core-wire 3.27.0 and regenerate goldens

## 2. Tests

- [x] 2.1 Store accumulation, derivative rebuild with original bytes unchanged, graph gating

## 3. Clients

- [x] 3.1 `media(id).rotation` and the `rotateMedia` answer's rotation and artwork slots
- [x] 3.2 Web image viewer stores Rotate through `rotateMedia` for a manager on a photo; vitest
