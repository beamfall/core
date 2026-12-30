# Require a token to claim first-run ownership

## Why

CORE-5300 implements ratified ADR-0265. A pending first-run wizard creates the server owner and first Manager Device. Require possession of the existing one-time setup token for every wizard claim.

## What Changes

- Require the valid one-time setup token for every pending wizard claim.
- Show the token step throughout pending web setup and keep reachable setup addresses discoverable. Display the token through existing operator-controlled setup paths.
- Preserve setup recovery, trusted host provisioning, and post-setup device enrollment.

## Impact

- Affected specs: first-run-setup
- Affected code: pairing service, setup HTTP routes, startup output, and web wizard.

## Related sign-in contract

Keep the administrator sign-in LAN refusal code and document the setup status probe separately from the token-required write. Keep the Compose, TrueNAS, and Unraid packaging guides aligned with the startup-console token flow.
