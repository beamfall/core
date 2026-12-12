## 1. Driver libraries

- [x] 1.1 Resolve `libcuda`, `libnvidia-encode` and the PTX JIT in loader order (`LD_LIBRARY_PATH`, `ld.so.cache`, `/run/opengl-driver/lib`), host ELF class and machine only
- [x] 1.2 Grant read and execute on each resolved directory outside the runtime grants, never `/`
- [x] 1.3 Tests: cache parsing (new and combined formats, truncation), loader order, wrong-machine skip, dedup, covered directory, no grant without `--nvidia`

## 2. nvidia-uvm

- [x] 2.1 `ffmpeg.NVENCUnavailableReason` names a missing `/dev/nvidia-uvm` beside `/dev/nvidiactl`; the startup log warns with it
- [x] 2.2 Test: reason only for a failed NVENC probe with the driver loaded and no `nvidia-uvm`

## 3. JIT cache

- [x] 3.1 Decision recorded: no shared writable cache; per-job JIT in memory

## 4. Hardware receipt

- [ ] 4.1 Confined NVENC with a CUDA tone-map on NixOS or an `/opt` driver, on a fresh boot without `nvidia-uvm`, and the per-job PTX JIT time measured
