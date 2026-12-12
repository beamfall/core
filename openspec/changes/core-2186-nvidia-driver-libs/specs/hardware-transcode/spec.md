## ADDED Requirements

### Requirement: Confined NVIDIA jobs can load a driver installed outside the runtime library trees

When the FFmpeg hardening shim confines a job with `--nvidia`, the Linux landlock ruleset SHALL
grant read and execute on the real directory of each NVIDIA driver library (`libcuda`,
`libnvidia-encode`, the PTX JIT) that the loader finds outside the runtime library grants, and
nothing for a library under those grants, for a job without `--nvidia`, or for the root directory.

#### Scenario: Loader order and host machine

- **WHEN** the shim looks a driver library up
- **THEN** it searches `LD_LIBRARY_PATH`, then `/etc/ld.so.cache`, then `/run/opengl-driver/lib`, and takes the first ELF object of its own class and machine

#### Scenario: Vendor driver under /opt

- **WHEN** `/etc/ld.so.cache` maps `libcuda.so.1` to a 32-bit object and then to `/opt/nvidia/lib64/libcuda.so.1`
- **THEN** the `--nvidia` ruleset grants `/opt/nvidia/lib64` read and execute and nothing for the 32-bit entry

#### Scenario: Driver in the standard library trees

- **WHEN** every NVIDIA driver library resolves beneath a runtime library grant
- **THEN** the ruleset adds no library rule

### Requirement: A missing nvidia-uvm node is reported at startup

When the startup NVENC probe fails on a Linux host where `/dev/nvidiactl` exists and
`/dev/nvidia-uvm` does not, the server SHALL log a warning naming the missing node and how to
create it before the server starts. The server SHALL NOT create the node itself.

#### Scenario: Fresh boot without nvidia-uvm

- **WHEN** the NVENC probe fails and `/dev/nvidia-uvm` is absent while `/dev/nvidiactl` exists
- **THEN** the startup log carries a warning whose reason names `/dev/nvidia-uvm`

### Requirement: The CUDA JIT cache stays unwritable for confined jobs

The `--nvidia` ruleset SHALL NOT grant a CUDA JIT cache directory shared across jobs.

#### Scenario: NVENC job ruleset

- **WHEN** a job is confined with `--nvidia`
- **THEN** no rule grants write access to a directory outside the job's own output directories
