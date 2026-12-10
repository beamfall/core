# Viewer layout styles

[Fixtures](fixtures.json) publish the two per-Profile keys from ADR-0247, their values and the
default rule, so every Viewer client tests against one vocabulary. This is a core-local fixture,
like `listening-playback/v1`, not a `registry.json` boundary.

- `viewer.home.style`: `marquee` (default), `gallery` or `ledger`.
- `viewer.detail.style`: `stage` (default), `folio` or `brief`.

The keys use the existing `clientPrefs` / `setClientPref` transport. Values are exact lowercase
strings. An absent, empty or unknown value means the default; `resolveCases` lists examples.
Clients never write a value they do not know. A client that does not offer a style renders the
default and leaves the stored value alone.

The style is Profile-owned and managed-safe: a managed Profile may change it, and the server
makes no check. Plugins cannot read, set, default or pin it.
