# CORE-4231 (GCR-037-C, child of CORE-0684): VDP intake surface and warrant canary

Member: GCR-037-C, ADR-0167 §3 and §4.

| Criterion | Status | Evidence |
|---|---|---|
| RFC 9116 `security.txt` | Met | `internal/server/security_txt.go` serves `GET /.well-known/security.txt` with the two intake channels `SECURITY.md` already publishes (the security role address and GitHub private advisories), `Policy` linking `SECURITY.md`, `Preferred-Languages: en`, and `Expires` 364 days after the release build date (from now in a development build). The route is `internal-only`: no credential, no library content. Tests: `TestSecurityTxtServesRFC9116Contact`, `TestSecurityTxtExpiresCountsFromBuildDate`, `TestSecurityTxtContactsMatchSecurityPolicy` (each contact must appear in `SECURITY.md`). |
| Response SLA and safe harbor | Not met: owner | `SECURITY.md` deliberately states no response deadline. Triage SLAs and the disclose.io safe-harbor text (ADR-0167 §4) are commitments only the project owner can make. |
| Warrant canary | Not met: counsel | ADR-0167 §3: no canary text ships without a counsel opinion per operating jurisdiction (open question 2). No canary artifact is committed. |

`Expires` counts from the build date, so a server left on an old release reports its contact
data as stale rather than claiming it was checked today.

Checks (wsl-lanes, `GOWORK=off`, `-race -short`): `./internal/server -run
'SecurityTxt|TestRoutesAreRecorded|TestEveryMountedRouteIsClassified|TestAccessClassPolicy'`,
`./internal/app -run TestAppWiresRoutesAndSurfaces`, `./internal/conformance -run
'TestEveryRouteRegistered|TestCompatRouteInventory|TestEveryCommandRoute|Seam'`; `gofmt -l`;
`golangci-lint run --new-from-rev 041e4e50b` on the three packages: 0 issues. No gate run.
