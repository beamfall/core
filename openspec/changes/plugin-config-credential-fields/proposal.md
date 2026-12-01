# Refuse credential-shaped plugin config fields

Ticket: CORE-0685 (`queue:core:main`), member GCR-008-C.

## Why

Plugin `ConfigFields` persist in Core operational config. The SDK documents them as non-secret, but
nothing enforced it: a plugin could declare a field named `api-key` or `password`, and the Console
would store the operator's credential in plaintext. That breaks invariant 5 (secrets live in 0600
files or a platform secure store) and ADR-0069.

## What Changes

- Core bundle and package validation refuse a config field whose slug names a credential: words
  such as `password`, `passphrase`, `secret`, `token`, `credential`, `auth`, `bearer`, `cookie`,
  joined suffixes such as `adminpassword`, and qualified keys such as `api-key` or `private-key`.
- Ordinary fields (`region`, `sort-key`, `keyboard-layout`) still validate.
- Secrets keep their existing routes: a scraper `AuthRef` or the plugin-scoped secret seam.
