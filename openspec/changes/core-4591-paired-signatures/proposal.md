## Why

CORE-4591 tracks the risk of a forged classical signature on an update or a registry response. The public proxy is already pinned to Caddy 2.11.9 but its validator permits older tags.

## What Changes

Require both signatures when a trusted ML-DSA-65 public key accompanies an Ed25519 root. Keep legacy roots interoperable during rollout. Enforce the Caddy 2.10 minimum in rendered Compose checks.

## Impact

Release custodians must provision independent signing material. Registry publishers must distribute dual-signed data before operators enable paired roots. No production key is generated or rotated by this change.

Go 1.27.5 can use ML-DSA-65 certificates. Support a provisioned node key for compatible fleets while preserving existing SPKI pins and the P-256 default.

## Wire format and rollout

- The official release workflow requires a standard base64 independent 32-byte seed in the secret `BEAMFALL_RELEASE_MLDSA65_SEED` and its authenticated standard base64 public key in the variable `BEAMFALL_RELEASE_MLDSA65_PUBLIC_KEY`. Only the public key goes into the binaries and image. Use the release-manifest domain, key ID `release` and the same signing bytes as Ed25519. Verify the initial build through a trusted distribution channel. Earlier binaries and unpinned local builds enforce only Ed25519.
- Add a `mlDsa65` object to the trusted plugin roots file. Each `author:<id>` or `registry:<id>` maps to an unpadded base64url public key alongside the existing Ed25519 key. Artifact entries use these role-qualified IDs in the plugin-artifact domain over the same canonical bytes as each corresponding Ed25519 signature.
- For catalogs and revocations, use the registry companion key and the plugin-artifact domain with IDs `catalog:<id>` and `revocations:<id>` respectively. Wrap the complete Ed25519-signed JSON object as `signed_document` alongside a canonical `signature_extension`. Sign the exact inner object bytes without surrounding whitespace. Preserve them through publication and caching.
- Stage paired data on separate endpoints for compatible consumers. Deploy matching roots to publishers and consumers before switching traffic. Remove obsolete legacy IDs after migration. Older SDKs reject the wrapper.
- On a new node with compatible clients, provision an ML-DSA-65 PKCS#8 PEM at `tls/self-signed.key` with mode 0600 before initial startup. Existing nodes retain their keys. Replacing a node key requires re-enrollment.
