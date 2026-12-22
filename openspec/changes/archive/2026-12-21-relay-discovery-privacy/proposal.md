## Why

CORE-4990, part of CORE-4989, protects the home server's location. A viewer using the relay can currently refresh the complete local and direct endpoint vector.

## What Changes

Filter connection discovery by the relay listener's trusted process marker. Preserve the existing ordered vector for every other listener.

## Impact

The v1 envelope, authentication and separate administrator status gate stay unchanged. Clients refreshing via the relay may receive a smaller endpoint set.

For optional automatic public certificates, let a home-side issuer replace the public relay chain separately from the LAN identity. The existing signer remains inside Core's TLS identity. No account, issuer or DNS service runs in Core.
