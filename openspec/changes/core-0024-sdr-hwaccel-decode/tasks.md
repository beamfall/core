# Tasks (CORE-0024)

- [x] 1. Replace the filter-listing SDR probe with a production-argv decode probe against a software control
- [x] 2. Cache and prewarm SDR decode verdicts (h264, hevc, av1) per backend and FFmpeg identity
- [x] 3. Keep VideoToolbox frames on the device (`videotoolbox_vld`, `scale_vt`)
- [x] 4. Unit tests with a fake runner: on-device argv, fail-closed verdicts, software fallback
- [ ] 5. Surface decode verdicts in the ADR-0075 probe payload (config, graph, wire, web)
- [ ] 6. Manual 4K HDR10 benchmark receipt on reference hardware
