# Single-use Offline Pack downloads

CORE-3736 lets an enrolled device hand one ciphertext download to an OS background transfer
without putting reusable sign-in credentials in the request. Keep the existing signed Offline
Pack protocol for manifest, status, key material, and authenticated content requests.
