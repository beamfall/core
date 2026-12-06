# Structured provider fetch security boundary

Some owner-connected provider APIs require credentials in query fields. Plugins must not construct
those URLs or receive the credential values. Core's structured provider fetch path is a separate,
narrow boundary; it does not relax the public document fetcher's credential-query refusal.

Core issues an opaque client bound to one server, owner, plugin, Library, exact origin and owner
secret epoch. Each capability expires, can be revoked, and contains a closed map from purpose names
to exact paths, static query fields, bounded non-secret parameters, opaque secret references,
response types, byte limits, timeouts and admission limits. The owner secret adapter must verify the
expected epoch and resolve all referenced values atomically, returning no values when the epoch is
stale. Core treats the returned snapshot as borrowed read-only data and does not retain or mutate
it; Go string contents cannot be reliably zeroed, so adapters must keep their own retention bounded.

Only the hardened transport combines those values into a URL. It uses the existing proxy-free
transport and dial-time public-IP check, requests an identity-encoded response, refuses every
redirect, and bounds status, content type, encoding, response bytes and time. Private-network
origins remain unavailable until the separately reviewed LAN peer-binding capability is composed;
this path is not a general SSRF exception.

Provider-facing errors are fixed classes. Receipts contain only a one-way origin commitment,
purpose, allow decision, byte count and bounded duration. They do not contain the origin, path,
query, headers, credentials, upstream body or transport detail.
