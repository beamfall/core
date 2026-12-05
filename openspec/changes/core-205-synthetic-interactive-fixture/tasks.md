## 1. Contract

- [x] 1.1 Specify the isolated deterministic frame, marker, timestamp, and resource bounds.

## 2. Fixture

- [x] 2.1 Add the bounded synthetic producer and marker decoder.
- [x] 2.2 Add causal trace, replay, corruption, capacity, and deterministic-frame tests.
- [x] 2.3 Register the new leaf in the mirrored architecture whitelist and ownership table.
- [x] 2.4 Cover concurrency, marker frame boundaries, bounded pixel noise, and golden drift evidence.

## 3. Verification

- [x] 3.1 Run strict OpenSpec validation, focused tests, formatting, vet, and static diff checks.
- [x] 3.2 Keep production wiring and the future transport benchmark explicitly out of this slice.
