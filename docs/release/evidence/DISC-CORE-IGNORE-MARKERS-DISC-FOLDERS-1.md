# DISC-CORE-IGNORE-MARKERS-DISC-FOLDERS-1 (CORE-0364) evidence: ignore markers slice

This slice ships the ignore markers. Disc folders, symlinked folders and the
sample and minimum-size drops are not built yet; see "Not in this slice".

A folder holding a `.nomedia` or `.ignore` file is left out whole, and a
`.beamfallignore` file lists gitignore-style globs (`#` comments, `!` re-include,
trailing `/` for folders only, a pattern with a `/` anchored to the file's folder,
last match wins) that apply to its folder and everything below it. The new
`internal/scan/scanignore` package holds the rules. The scan's sequential walk,
its worker pool, the first-scan estimate and the rescan preview all reach them
through one helper (`internal/scan/scan_ignore.go`), so each call site is one
line. The Library root itself is never skipped. Rules files outside the root are
not read. A rules file is read only up to 64 KiB and 256 rules, and patterns
longer than 512 bytes or with invalid globs are dropped.

The watcher arms no ignored folder. A marker folder keeps its own watch so the
watcher sees the marker go: a new marker releases the watches below its folder
(through the backend's `Remove` when it has one), and a removed marker or an
edited `.beamfallignore` arms the folders that are no longer ignored. A folder
newly excluded by an edited `.beamfallignore` stays watched until the watcher
restarts, but the scan that the edit triggers still skips it.

- Base head: `60d0272175adde305dc45005cfc34431dfae734f` (origin/claude/stack-11), plus this change
- Run: 2026-12-11 UTC, go1.27.5 darwin/arm64, `GOWORK=off`

| Command | rc | Result |
|---|---|---|
| `go test -count=1 -run '^(TestMatcherHonoursMarkersAndInheritedGlobs\|TestMatcherReadsNoRulesOutsideRoot\|TestParseRulesBoundsHostileInput\|FuzzParseRules)$' ./internal/scan/scanignore/` | 0 | ok |
| `go test -count=1 -run '^TestScanEstimateAndPreviewHonourIgnoreMarkers$' ./internal/scan/` | 0 | ok |
| `go test -count=1 -run '^TestWatcherSkipsIgnoredFoldersAndFollowsMarkers$' ./internal/watcher/` | 0 | ok |
| `gofmt -l internal/scan internal/watcher` | 0 | no output |
| `golangci-lint run --new-from-rev 60d027217 ./internal/scan/ ./internal/scan/scanignore/ ./internal/watcher/` | 0 | 0 issues |

With `Matcher.Skip` and `HasMarker` stubbed to false, the scan test fails
(estimate 5 files, want 1) and the watcher test fails (`Private/Deeper` and
`Globbed` armed). With the marker-event handler stubbed out, the watcher test
fails because `Later/Sub` stays watched after the marker appears.

## Acceptance

| Item | Test |
|---|---|
| A `.nomedia` folder, an `.ignore` folder and `.beamfallignore` globs (`*.part`, `Scratch/`) leave their subtrees out of the scan (sequential and pool), the estimate and the preview | `TestScanEstimateAndPreviewHonourIgnoreMarkers` |
| The watcher arms no ignored folder, stops watching below a folder when a marker appears, and watches it again when the marker goes | `TestWatcherSkipsIgnoredFoldersAndFollowsMarkers` |
| Glob semantics: inheritance, anchoring, folder-only rules, negation | `TestMatcherHonoursMarkersAndInheritedGlobs` |
| Rules above the Library root are ignored; huge or malformed rules files are bounded | `TestMatcherReadsNoRulesOutsideRoot`, `TestParseRulesBoundsHostileInput`, `FuzzParseRules` |

## Not in this slice

- Treating `VIDEO_TS/` and `BDMV/` folders as one disc Media with a folder path and the right duration. This needs playback and probe support for folder paths.
- Following symlinked folders once, with cycle detection.
- Dropping and reporting `*-sample.*` files and files under a minimum size.
