## Why

CORE-4591 tracks the risk of a forged classical signature on an update or a registry response. The public proxy is already pinned to Caddy 2.11.9 but its validator permits older tags.

## What Changes

Require both signatures when a trusted ML-DSA-65 public key accompanies an Ed25519 root. Keep legacy roots interoperable during rollout. Enforce the Caddy 2.10 minimum in rendered Compose checks.

## Impact

Release custodians must provision independent signing material. Registry publishers must distribute dual-signed data before operators enable paired roots. No production key is generated or rotated by this change.

Go 1.27.5 can use ML-DSA-65 certificates. Support a provisioned node key for compatible fleets while preserving existing SPKI pins and the P-256 default.
