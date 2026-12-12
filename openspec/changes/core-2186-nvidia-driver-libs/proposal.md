# Confined NVIDIA jobs: driver libraries outside the runtime grants, missing nvidia-uvm, JIT cache

Ticket: CORE-2186 (`queue:core:main`).

## Why

CORE-2182 granted confined NVENC and CUDA jobs the NVIDIA device nodes but left three host cases
open, all inferred from the driver's behaviour and none reproduced on hardware:

1. A driver whose libraries sit outside the runtime library grants (`/usr/lib`, `/lib`,
   `/usr/lib64`, `/lib64`, `/usr/local/lib`), such as NixOS's `/run/opengl-driver/lib` (linking
   into `/nix/store`) or a vendor install under `/opt`, cannot load `libcuda` under the shim.
2. When `/dev/nvidia-uvm` does not exist yet, CUDA asks the setuid `nvidia-modprobe` to create it.
   A confined job runs with no_new_privs, so that fails and the host falls back to software with no
   explanation.
3. No CUDA JIT cache directory is writable, so the PTX JIT recompiles ffmpeg's CUDA kernels on
   every job.

## What Changes

- With `--nvidia`, the shim resolves `libcuda.so.1`, `libnvidia-encode.so.1` and
  `libnvidia-ptxjitcompiler.so.1` in the dynamic loader's order (`LD_LIBRARY_PATH`, which the
  exec'd ffmpeg inherits, then `/etc/ld.so.cache`, then NixOS's `/run/opengl-driver/lib`), keeping
  only an ELF object of the shim's own class and machine. When the symlink-resolved file's
  directory is not already beneath a runtime grant, that one directory gets read and execute,
  optional. Nothing wider is granted, never `/`, and a host whose driver sits in the standard trees
  gets no new rule.
- The server does not create `/dev/nvidia-uvm`: doing so means running a setuid helper from the
  server. When the startup NVENC probe fails on a host with `/dev/nvidiactl` but no
  `/dev/nvidia-uvm`, the startup log warns with the reason and the command that loads the node.
  The probe result and its report are unchanged.
- The CUDA JIT cache stays unwritable, by decision: a cache directory shared across jobs would be a
  persistent write path one confined job could leave compiled GPU code in for the next, which the
  per-job ruleset exists to prevent. A per-job cache would be discarded with the job and save
  nothing. The cost is one in-memory PTX JIT of ffmpeg's CUDA filter kernels per job; it has not
  been measured (no NVIDIA host is available to this change) and is recorded under the hardware
  receipt below.

## Not in this change

- **The hardware run is outstanding.** No NVIDIA host with landlock has run a confined NVENC encode
  or CUDA tone-map with a driver outside the standard trees, a missing `nvidia-uvm`, or a timed
  JIT. That run should confirm the library grant suffices on NixOS and an `/opt` install, and
  measure the per-job JIT cost.
- A library found through ffmpeg's own `DT_RUNPATH` that is not also on one of the searched paths
  is not resolved.

## Impact

- `cmd/beamfall`: the `--nvidia` landlock ruleset.
- `internal/ffmpeg`, `internal/app`: the startup probe's NVENC unavailability reason.
