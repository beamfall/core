# Revoke OIDC devices that record no subject

Ticket CORE-5068.

## Why

Unlinking an OIDC subject revokes the Devices enrolled through it. Devices enrolled before the subject was recorded carry no subject key, and nothing stored attributes them to one, so unlinking could never reach them.

## What changes

The owner chose to revoke every such Device and its sessions once, at upgrade (migration 0202). Their users sign in again, including users whose subject was never unlinked. Leaving them for manual revocation was rejected.

## Impact

Only Devices with the `dev-oidc-` ID prefix and no subject key are revoked. Other Devices, and OIDC Devices with a subject key, are unaffected.
