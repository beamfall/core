# BUGREV0926-FU-CORE-ENCRYPTED-DIRECT-RANGE-GAPS-1 (CORE-0598) evidence

Base: `origin/claude/stack-11` (`30c5d5bdc`), plus this change. Run 2026-12-11, go1.27.5
darwin/arm64, `GOWORK=off`.

## What was still open on the base

1. Direct play already streamed (`OpenDecryptFile`) and refused a buffered Range before
   decrypting (`TestDirectRejectsEncryptedLibraryRangeBeforeDecrypt`). The other Range-capable
   encrypted route, `serveLibraryFile` (precomputed HLS renditions, artwork, generated assets),
   still called `DecryptBytes` for every request, so each Range request decrypted the whole
   object into memory.
2. The only real-cipher range test read bytes 2-5 of a 10-byte object.
3. Encrypted direct play passed the catalog row's `ModTime` to `ServeContent`. That value is
   zero for an encrypted file, so no `Last-Modified` went out and `If-Modified-Since` never
   returned 304. A plaintext response uses the opened file's date.

## Change

- `serveEncryptedLibraryFile`: with the production adapter (`EncryptedFileReadSeeker`), the
  member is root-opened (`openRooted`: no symlink final component, same-inode binding) and
  streamed through `OpenDecryptFile`. A Range request decrypts only the 64 KiB v2 chunks it
  covers. Memory per request is one chunk plus `ServeContent`'s copy buffer. No plaintext is
  written to disk.
- A decryptor without the streaming form still decrypts whole objects. A Range request against
  ciphertext above `maxBufferedEncryptedRangeBytes` (8 MiB) gets the existing 416 before any
  decrypt. Ciphertext is never shorter than its plaintext, so the cap bounds the buffer. That
  fallback re-opens by name after the stat, but no production decryptor reaches it.
- Encrypted direct play takes `Last-Modified` from the opened file (`info.ModTime()`), the
  source a plaintext response uses.

## Checks

| Command | rc | Result |
|---|---|---|
| `go test -count=1 -run '^TestEncryptedLibraryDirectPlay' ./internal/app/` | 0 | ok |
| `go test -count=1 -run 'Encrypted' ./internal/mediahttp/` | 0 | ok |
| `gofmt -l internal/mediahttp internal/app` | 0 | no output |
| `golangci-lint run --new-from-rev=origin/claude/stack-11 ./internal/mediahttp/ ./internal/app/` | 0 | 0 issues |

Proven red:
- With the streaming branch and the cap disabled, `TestHLSPrecomputedEncryptedLibraryStreamsRange`
  fails (0 opens, 1 buffered decrypt). `TestHLSPrecomputedEncryptedLibraryRefusesLargeBufferedRange`
  also fails (206 instead of 416).
- On the base, `TestEncryptedLibraryDirectPlayRevalidatesWithLastModified` fails with an empty
  `Last-Modified`.
- With a temporary one-byte corruption at the end of chunk 1 in the v2 reader,
  `TestEncryptedLibraryDirectPlayRangesCrossChunkBoundaries` fails three of its five ranges.

Not run: `-race` and the whole-package runs from the ticket's Verify line (batch rule: focused
tests only; the stack gate covers the rest).

## Acceptance

| Item | Test |
|---|---|
| A Range request on an encrypted derivative streams and does no whole-object decrypt | `TestHLSPrecomputedEncryptedLibraryStreamsRange` |
| The buffered fallback refuses a Range above the cap before decrypting; a whole GET still serves | `TestHLSPrecomputedEncryptedLibraryRefusesLargeBufferedRange` |
| Real v2 cipher through the production adapter: ranges straddle a chunk boundary, span a whole chunk, and end in the final short chunk (explicit, open-ended, suffix) | `TestEncryptedLibraryDirectPlayRangesCrossChunkBoundaries` |
| Encrypted whole-object response carries `Last-Modified`, and `If-Modified-Since` returns 304 | `TestEncryptedLibraryDirectPlayRevalidatesWithLastModified` |

The real-cipher tests live in `internal/app/encrypted_direct_play_test.go`. That file holds the
production-wiring fixture, which the ticket text predates; the ticket names `app_test.go`.
