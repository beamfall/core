# Bind LAN live origins to the connected peer

Ticket: [beamfall/core#247](https://github.com/beamfall/core/issues/247).

## Why

Validating a URL, DNS answer or discovery-time device identifier does not prove which device owns
the socket used for a live stream. DNS rebinding, DHCP reassignment and replayed discovery data can
otherwise turn a tuner connector into an SSRF or confused-deputy path.

## What changes

- Add a dormant Core-owned binding registry. Core issues unguessable opaque identifiers scoped to
  one server, plugin, Library and enrolled device; lookup requires the full scope and current
  policy/revocation epoch.
- Store only numeric peer addresses (including IPv6 zone), an exact port, transport and verifier
  policy. Discovery and DNS can propose enrollment candidates but are absent from the open path.
- Add a pinned opener which validates the actual connected socket before writing HTTP headers or
  credentials, uses origin-form targets under Core-owned method/path/query allowlists, disables
  proxies and redirects, and applies cancellation, time, byte and concurrency bounds.
- Keep plaintext tuner transports, including HDHomeRun port 5004, disabled unless an explicit
  identity policy can verify the connected device with deployment-appropriate assurance.

## Non-goals

- Enabling or shipping an HDHomeRun/TVHeadend connector.
- Treating IP equality, interface locality or a discovery-time identifier as device identity.
- Exporting enrolled bindings in backups or refreshing them implicitly during playback.

## Delivery state

This change is a dormant security foundation. It deliberately has no connector, enrollment API or
app composition. The draft includes a standalone encrypted, backup-excluded CAS store, but registry
mutation composition, server-local key provisioning and operator UI remain explicit activation
blockers. No production code constructs the store, and this foundation MUST NOT be described as
end-to-end tuner support.

## Security boundary

The binding identifier is a random reference, not a bearer grant. Authorization comes from an
exact server/plugin/Library/device scope and current immutable binding snapshot. A mismatched peer,
port, zone, verifier, epoch or policy fails before request bytes are sent. Revocation cancels active
opens, and all errors expose stable reason codes rather than addresses, targets or credentials.

