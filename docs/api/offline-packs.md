---
name: offline-pack-device-registration
description: How a client registers its device key before it can create an Offline Pack.
updated: 2026-12-23
---

# Offline Pack device key registration

These routes and `createOfflinePack` are part of the private client surface (`/api/...`), not the
versioned `/v1` Developer API.

A production server creates a new Offline Pack only for a registered device key. **A client that
predates registration, and sends a device attestation straight to `createOfflinePack`, can no
longer create packs.** All steps use the enrolled device's Session.

1. `POST /api/pack/attestation-challenge` returns `challenge` and `expiresAt`. The challenge is
   short-lived, single use and bound to the device and Session.
2. The device builds its hardware attestation (Android Key Attestation or Apple App Attest) over
   that challenge and its public key.
3. `POST /api/pack/device-key` with JSON `{"publicKey": "<base64>", "attestation": "<base64>"}`
   verifies and stores the key.
4. `createOfflinePack` then sends the same key as `devicePublicKey`, and as `deviceAttestation` the
   literal bytes `BFOP-registered-v1`, encoded like every binary argument as unpadded base64url:
   `QkZPUC1yZWdpc3RlcmVkLXYx`.

A server built with its own `Hooks.OfflinePackAttestationVerifier` serves registration only if
that verifier also implements `offlinepack.RegisteringDeviceKeyVerifier`: it verifies the
attestation, spends the challenge, and re-checks the registered key before each build.

Register again (with a new challenge) when the device key changes, or when the server no longer
accepts the registration. The server keeps registrations in `verified-device-keys.json` in its data
directory. If that file is corrupt or fails its integrity check at startup, the server renames it to
`verified-device-keys.json.rejected-<time>`, logs a warning and starts an empty registry, so devices
must register again.
