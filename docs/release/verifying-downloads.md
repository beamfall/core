# Verifying a release download

Every Core release ships a `SHA256SUMS` file beside its artifacts (server archives, source
records, `wire-contract.json`, release-gate evidence). `script/release.sh` writes it and runs
`script/release-sums-check.sh` on the finished dist directory, which fails the release if an
artifact is unlisted or a digest does not match. The signed `release-manifest.json`, SBOM and
provenance are covered by the manifest signature instead.

To verify a download, put the artifact and `SHA256SUMS` in one directory and run:

```sh
shasum -a 256 -c SHA256SUMS --ignore-missing   # macOS
sha256sum -c SHA256SUMS --ignore-missing       # Linux
```

Each file you downloaded must print `OK`. Native client installers (macOS dmg, Windows installer,
Android APKs) are built by their own repos' release scripts; see each repo's release notes.
