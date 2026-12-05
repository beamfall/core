# Reference benchmark

Pinned toolchain: Go 1.27.4, linux/amd64, AMD EPYC 9V74. Command:

```text
go test ./internal/offlinepack -run '^TestHybrid' -bench '^BenchmarkHybrid' -benchmem -benchtime=20x
```

Recorded 2026-12-05:

| Operation | Time | Heap | Allocations |
| --- | ---: | ---: | ---: |
| Hybrid wrap | 163,397 ns | 22,227 B | 109 |
| Hybrid unwrap | 136,529 ns | 18,896 B | 103 |

Both operations are below the 25 ms and 1 MiB reference budgets. The raw envelope is 1,241 bytes
and its canonical unpadded-base64url form is 1,655 bytes, below the 2 KiB wire budget. Core invokes
the hybrid wrap once per Offline Pack revision, not once per item or BFOP media chunk.
