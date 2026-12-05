## 1. Runtime confinement

- [ ] 1.1 Drop all proxy capabilities, add only `NET_BIND_SERVICE`, and set `no-new-privileges`
- [ ] 1.2 Make the root filesystem read-only with bounded `/tmp` tmpfs
- [ ] 1.3 Preserve writable `/data` and `/config` named volumes and read-only Caddyfile

## 2. Contracts and documentation

- [ ] 2.1 Gate the capability, filesystem, port, network and proxy-trust posture
- [ ] 2.2 Render the CPU, Intel VAAPI and NVIDIA public Compose combinations
- [ ] 2.3 Document the confinement, required writable paths and non-root compatibility limit

## 3. Evidence

- [ ] 3.1 Validate the OpenSpec change strictly
- [ ] 3.2 Exercise the exact proxy image under the hardened runtime flags
