## 1. Runtime confinement

- [x] 1.1 Drop all proxy capabilities, add only `NET_BIND_SERVICE`, and set `no-new-privileges`
- [x] 1.2 Make the root filesystem read-only with bounded `/tmp` tmpfs
- [x] 1.3 Preserve writable `/data` and `/config` named volumes and read-only Caddyfile

## 2. Contracts and documentation

- [x] 2.1 Gate the rendered proxy service's capability, filesystem, port, network and proxy-trust
  posture, including wrong-service adversarial fixtures
- [x] 2.2 Render the CPU, Intel VAAPI and NVIDIA public Compose combinations
- [x] 2.3 Document the confinement, required writable paths and non-root compatibility limit

## 3. Evidence

- [x] 3.1 Validate the OpenSpec change strictly
- [x] 3.2 Exercise the exact proxy image under the hardened runtime flags
  - Evidence (2026-12-05, runtime tree `b0b99b94928d324a630a991c1d50a2ad363c5379`): the pinned
    Caddy digest served on TCP/80 with only `NET_BIND_SERVICE`; the root filesystem rejected writes,
    `/data` and `/config` were the only persistent writable mounts, `/tmp` was a bounded
    `noexec,nosuid,nodev` tmpfs, and `NoNewPrivs` was active. The documented UID 0 compatibility
    posture remained confined by those controls.

## 4. Completion

- [ ] 4.1 Run `make gate` before merge
- [ ] 4.2 After landing, run `openspec archive harden-public-proxy-runtime` and commit the archive
