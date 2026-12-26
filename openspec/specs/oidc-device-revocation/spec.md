# oidc-device-revocation Specification

## Purpose

Which OIDC-enrolled Devices lose access when their sign-in cannot be attributed to a subject (CORE-5068).

## Requirements

### Requirement: Upgrade revokes unattributed OIDC devices once

The upgrade SHALL revoke every Device enrolled by OIDC sign-in that records no subject key, delete its sessions and drop its Watch Party screens. It SHALL NOT revoke other Devices, and the revocation SHALL NOT run again on a later start.

#### Scenario: A legacy OIDC device is upgraded

- **WHEN** a catalog holding an OIDC Device with no subject key and a paired Device is upgraded
- **THEN** the OIDC Device is revoked and its sessions are deleted
- **AND** the paired Device keeps its session

#### Scenario: The server restarts after the upgrade

- **WHEN** a user signs in through OIDC after the upgrade and the server restarts
- **THEN** that Device and its session remain valid
