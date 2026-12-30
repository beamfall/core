package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseRegistryRequiresCanonicalFeatureStatus(t *testing.T) {
	withScanJobs(t, []scanJob{
		{dir: "server", ext: "_test.go", targets: []string{"server"}},
		{dir: "web", ext: ".test.ts", targets: []string{"web"}},
	})
	path := writeRegistry(t, `
schemaVersion: 1
targets: [server, web]
features:
  - id: search-keyword
    area: browse
    summary: Search the library by keyword.
    adr: ["0011"]
    applies: [server]
    status: shipped
`)

	_, features, err := parseRegistry(path)
	if err != nil {
		t.Fatalf("parseRegistry() error = %v", err)
	}
	if len(features) != 1 || features[0].status != "shipped" {
		t.Fatalf("features = %#v, want shipped status", features)
	}
}

func TestParseRegistryRejectsAmbiguousFeatureStatus(t *testing.T) {
	withScanJobs(t, []scanJob{{dir: "server", ext: "_test.go", targets: []string{"server"}}})
	path := writeRegistry(t, `
schemaVersion: 1
targets: [server]
features:
  - id: search-keyword
    area: browse
    summary: Search the library by keyword.
    adr: ["0011"]
    applies: [server]
    status: tested
`)

	_, _, err := parseRegistry(path)
	if err == nil || !strings.Contains(err.Error(), `invalid status "tested"`) {
		t.Fatalf("parseRegistry() error = %v, want invalid status", err)
	}
}

func TestParseRegistryRejectsInvalidRegistryShape(t *testing.T) {
	const valid = `
schemaVersion: 1
targets: [server, web]
features:
  - id: search-keyword
    area: browse
    summary: Search the library by keyword.
    adr: ["0011"]
    applies: [server]
    status: shipped
`
	tests := []struct {
		name     string
		registry string
		want     string
	}{
		{name: "wrong schema version", registry: strings.Replace(valid, "schemaVersion: 1", "schemaVersion: 2", 1), want: "schemaVersion must be 1"},
		{name: "missing id", registry: strings.Replace(valid, "id: search-keyword", "id:", 1), want: "missing required field(s): id"},
		{name: "missing area", registry: strings.Replace(valid, "area: browse\n", "", 1), want: "missing required field(s): area"},
		{name: "missing summary", registry: strings.Replace(valid, "summary: Search the library by keyword.\n", "", 1), want: "missing required field(s): summary"},
		{name: "empty adr", registry: strings.Replace(valid, `adr: ["0011"]`, "adr: []", 1), want: "missing required field(s): adr"},
		{name: "empty applies", registry: strings.Replace(valid, "applies: [server]", "applies: []", 1), want: "missing required field(s): applies"},
		{name: "missing status", registry: strings.Replace(valid, "status: shipped\n", "", 1), want: "missing required field(s): status"},
		{name: "duplicate id", registry: valid + strings.TrimPrefix(valid[strings.Index(valid, "  - id:"):], ""), want: `duplicate feature id "search-keyword"`},
		{name: "unknown top-level target", registry: strings.Replace(valid, "targets: [server, web]", "targets: [server, web, bogus]", 1), want: "unknown: bogus"},
		{name: "unknown applies only", registry: strings.Replace(valid, "applies: [server]", "applies: [bogus]", 1), want: `applies to unknown target "bogus"`},
		{name: "duplicate top-level target", registry: strings.Replace(valid, "targets: [server, web]", "targets: [server, web, web]", 1), want: `duplicate top-level target "web"`},
		{name: "duplicate applies target", registry: strings.Replace(valid, "applies: [server]", "applies: [server, server]", 1), want: `duplicate applies target "server"`},
		{name: "invalid status", registry: strings.Replace(valid, "status: shipped", "status: tested", 1), want: `invalid status "tested"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withScanJobs(t, []scanJob{
				{dir: "server", ext: "_test.go", targets: []string{"server"}},
				{dir: "web", ext: ".test.ts", targets: []string{"web"}},
			})
			_, _, err := parseRegistry(writeRegistry(t, tt.registry))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("parseRegistry() error = %v, want containing %q", err, tt.want)
			}
		})
	}
}

func TestStrictAreas(t *testing.T) {
	tests := []struct {
		name         string
		strict       bool
		strictAreas  string
		ratchet      bool
		wantCode     int
		wantStdout   []string
		wantStderr   []string
		absentStderr []string
		exactOutput  bool
	}{
		{
			name:        "unset preserves default output",
			wantCode:    0,
			exactOutput: true,
		},
		{
			name:        "comma separated areas fail for selected missing cells",
			strictAreas: " api, console ",
			wantCode:    1,
			wantStderr: []string{
				"featurecheck: 1 uncovered cell(s) in strict area(s) api, console — strict area mode failing:",
				"console-missing @ server",
			},
			absentStderr: []string{"console-unassessable @ web"},
		},
		{
			name:         "fully proven area passes despite other missing cells",
			strictAreas:  "api",
			wantCode:     0,
			absentStderr: []string{"strict area mode failing"},
		},
		{
			name:        "unknown area fails and lists valid areas",
			strictAreas: "consoel",
			wantCode:    2,
			wantStderr: []string{
				`featurecheck: unknown strict area(s) "consoel"; valid areas: api, console`,
			},
		},
		{
			name:        "ratchet and strict areas both run when both fail",
			strictAreas: "console",
			ratchet:     true,
			wantCode:    1,
			wantStderr: []string{
				"coverage ratchet failed:",
				"server proven=1 below ratchet minProven=2",
				"strict area(s) console",
				"console-missing @ server",
			},
			absentStderr: []string{"console-unassessable @ web"},
		},
		{
			name:     "global strict retains existing early failure",
			strict:   true,
			ratchet:  true,
			wantCode: 1,
			wantStderr: []string{
				"featurecheck: 1 uncovered cell(s) — strict mode failing",
			},
			absentStderr: []string{
				"coverage ratchet failed",
				"strict area mode failing",
				"console-unassessable @ web",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ratchetPath := setupFeaturecheckFixture(t)
			if !tt.ratchet {
				ratchetPath = ""
			}
			var stdout, stderr bytes.Buffer
			code := run(runOptions{
				strict:      tt.strict,
				strictAreas: tt.strictAreas,
				ratchetPath: ratchetPath,
			}, &stdout, &stderr)

			if code != tt.wantCode {
				t.Fatalf("run() code = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, tt.wantCode, stdout.String(), stderr.String())
			}
			if tt.exactOutput {
				const want = `feature-coverage ledger — 3 features x 2 targets
targets present: server, web(absent)
applicable cells: 3 | proven: 1 | missing: 1 | unassessable (target root absent): 1

PER-TARGET:
  server: applicable=2 proven=1 missing=1 unassessable=0
  web (unassessable): applicable=1 proven=0 missing=0 unassessable=1

PER-SURFACE DECISIONS:
  web (unassessable): supported=0 planned=1 unsupported=0 undecided=2 unticketed=0

PROVEN (1):
  ok  api-proven @ server

MISSING (1 applicable, assessable cells with no proof):
  --  console-missing @ server
`
				if stdout.String() != want || stderr.String() != "" {
					t.Fatalf("default output changed\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
				}
			}
			for _, want := range tt.wantStdout {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("stdout missing %q:\n%s", want, stdout.String())
				}
			}
			for _, want := range tt.wantStderr {
				if !strings.Contains(stderr.String(), want) {
					t.Errorf("stderr missing %q:\n%s", want, stderr.String())
				}
			}
			for _, absent := range tt.absentStderr {
				if strings.Contains(stderr.String(), absent) {
					t.Errorf("stderr unexpectedly contains %q:\n%s", absent, stderr.String())
				}
			}
		})
	}
}

func TestParseRegistryReadsSurfaceDecisions(t *testing.T) {
	withScanJobs(t, decisionScanJobs)
	_, features, err := parseRegistry(writeRegistry(t, decisionRegistry))
	if err != nil {
		t.Fatalf("parseRegistry() error = %v", err)
	}
	f := features[0]
	if got := f.unsupported["androidtv"]; got != "Remote-only input: joins by phone handoff. (owner 2026-11-18)" {
		t.Errorf("unsupported[androidtv] = %q", got)
	}
	if got := f.unsupported["iphone"]; got != "Covered by the iPad layout." {
		t.Errorf("unsupported[iphone] = %q", got)
	}
	if got := f.tickets["tvos"]; got != "CORE-2700" {
		t.Errorf("tickets[tvos] = %q", got)
	}
	if got, want := f.release, map[string]string{"web": "1.0", "tvos": "1.1"}; len(got) != 2 || got["web"] != want["web"] || got["tvos"] != want["tvos"] {
		t.Errorf("release = %#v, want %#v", got, want)
	}
	if f.status != "partial" {
		t.Errorf("status after blocks = %q, want partial", f.status)
	}
	if features[1].unsupported != nil || features[1].tickets != nil || features[1].release != nil {
		t.Errorf("second feature inherited blocks: %#v", features[1])
	}
}

func TestParseRegistryReadsDistributionChannels(t *testing.T) {
	withScanJobs(t, decisionScanJobs)
	registry := strings.Replace(decisionRegistry, "    tickets:\n", "    distributions:\n      web: [web]\n      tvos: [app-store]\n    tickets:\n", 1)
	_, features, err := parseRegistry(writeRegistry(t, registry))
	if err != nil {
		t.Fatalf("parseRegistry() error = %v", err)
	}
	got := features[0].distributions
	if len(got) != 2 || got["web"] != "[web]" || got["tvos"] != "[app-store]" {
		t.Fatalf("distributions = %#v, want web and tvos channels", got)
	}
}

func TestParseRegistryRejectsInvalidDistributionChannels(t *testing.T) {
	tests := []struct {
		name  string
		block string
		want  string
	}{
		{name: "surface outside applies", block: "    distributions:\n      web: [web]\n      tvos: [app-store]\n      ipad: [app-store]\n", want: `distributions for "ipad", which is not in applies`},
		{name: "missing applicable surface", block: "    distributions:\n      web: [web]\n", want: `distributions omits applicable surface "tvos"`},
		{name: "not a flow list", block: "    distributions:\n      web: web\n      tvos: [app-store]\n", want: "must be a one-line flow list"},
		{name: "empty list", block: "    distributions:\n      web: []\n      tvos: [app-store]\n", want: "has no channels"},
		{name: "unknown channel", block: "    distributions:\n      web: [web]\n      tvos: [side-load]\n", want: `names unknown channel "side-load"`},
		{name: "duplicate channel", block: "    distributions:\n      web: [web]\n      tvos: [app-store, app-store]\n", want: `duplicate channel "app-store"`},
		{name: "server is not a distribution surface", block: "    distributions:\n      server: [direct]\n      web: [web]\n      tvos: [app-store]\n", want: `names "server", which is not a surface`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withScanJobs(t, decisionScanJobs)
			registry := strings.Replace(decisionRegistry, "    tickets:\n", tt.block+"    tickets:\n", 1)
			_, _, err := parseRegistry(writeRegistry(t, registry))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("parseRegistry() error = %v, want containing %q", err, tt.want)
			}
		})
	}
}

func TestParseRegistryStripsDecisionComments(t *testing.T) {
	withScanJobs(t, decisionScanJobs)
	registry := strings.NewReplacer(
		"fullParity: [androidtv]", "fullParity: [androidtv] # owner rule",
		"    tickets:\n", "    tickets: # work\n",
		"      tvos: CORE-2700", "      tvos: CORE-2700 # implementation",
		`      tvos: "1.1"`, `      tvos: "1.1" # after launch`,
		"      iphone: Covered by the iPad layout.", "      iphone: \"Covered by #2 layout.\" # note",
	).Replace(decisionRegistry)
	_, features, err := parseRegistry(writeRegistry(t, registry))
	if err != nil {
		t.Fatalf("parseRegistry() error = %v", err)
	}
	f := features[0]
	if got := f.tickets["tvos"]; got != "CORE-2700" {
		t.Errorf("tickets[tvos] = %q", got)
	}
	if got := f.release["tvos"]; got != "1.1" {
		t.Errorf("release[tvos] = %q", got)
	}
	if got := f.unsupported["iphone"]; got != "Covered by #2 layout." {
		t.Errorf("unsupported[iphone] = %q", got)
	}
}

func TestParseRegistryRejectsInvalidSurfaceDecisions(t *testing.T) {
	tests := []struct {
		name string
		from string
		to   string
		want string
	}{
		{name: "unsupported surface also applies", from: "      iphone: Covered by the iPad layout.", to: "      web: Not for web.", want: `both in applies and unsupported for "web"`},
		{name: "empty reason", from: "      iphone: Covered by the iPad layout.", to: "      iphone:", want: `unsupported "iphone" has no reason`},
		{name: "unknown surface", from: "      iphone: Covered by the iPad layout.", to: "      fridge: No screen.", want: `names "fridge", which is not a surface`},
		{name: "server is not a surface", from: "      tvos: CORE-2700", to: "      server: CORE-2700", want: `names "server", which is not a surface`},
		{name: "ticket outside applies", from: "      tvos: CORE-2700", to: "      androidtv: CORE-2700", want: `ticket for "androidtv", which is not in applies`},
		{name: "malformed ticket", from: "      tvos: CORE-2700", to: "      tvos: soon", want: `ticket "soon" for "tvos" is not a ticket ID`},
		{name: "release outside applies", from: `      tvos: "1.1"`, to: `      androidtv: "1.1"`, want: `release for "androidtv", which is not in applies`},
		{name: "malformed release", from: `      tvos: "1.1"`, to: `      tvos: next`, want: `release "next" for "tvos" is not a version`},
		{name: "duplicate surface in block", from: `      tvos: "1.1"`, to: "      tvos: \"1.1\"\n      tvos: \"1.2\"", want: `duplicate release surface "tvos"`},
		{name: "inline block value", from: "    tickets:\n      tvos: CORE-2700", to: "    tickets: {tvos: CORE-2700}", want: "tickets must be a block"},
		{name: "repeated block", from: "    tickets:\n      tvos: CORE-2700", to: "    tickets:\n      tvos: CORE-2700\n    tickets:\n      ipad: CORE-2701", want: "more than one tickets block"},
		{name: "empty block", from: "    tickets:\n      tvos: CORE-2700", to: "    tickets:", want: "empty tickets block"},
		{name: "entry without colon", from: "      tvos: CORE-2700", to: "      tvos CORE-2700", want: "is not `surface: value`"},
		{name: "full-parity exclusion without owner decision", from: "(owner 2026-11-18)", to: "(team call)", want: `"androidtv" is a full-parity surface`},
		{name: "fullParity names server", from: "fullParity: [androidtv]", to: "fullParity: [server]", want: `fullParity names "server"`},
		{name: "fullParity duplicate", from: "fullParity: [androidtv]", to: "fullParity: [androidtv, androidtv]", want: `duplicate fullParity surface "androidtv"`},
		{name: "fullParity block list", from: "fullParity: [androidtv]", to: "fullParity:\n  - androidtv", want: "fullParity must be a one-line flow list"},
		{name: "fullParity bare value", from: "fullParity: [androidtv]", to: "fullParity: androidtv", want: "fullParity must be a one-line flow list"},
		{name: "fullParity repeated", from: "fullParity: [androidtv]", to: "fullParity: [androidtv]\nfullParity: [tvos]", want: "more than one fullParity list"},
		{name: "comment is not a reason", from: "      iphone: Covered by the iPad layout.", to: "      iphone: # TODO decide", want: `unsupported "iphone" has no reason`},
		{name: "comment is not an owner decision", from: "Remote-only input: joins by phone handoff. (owner 2026-11-18)", to: "# TODO ask (owner 2026-11-18)", want: `unsupported "androidtv" has no reason`},
		{name: "comment after owner text does not approve", from: "Remote-only input: joins by phone handoff. (owner 2026-11-18)", to: "Remote-only input. # (owner 2026-11-18)", want: `"androidtv" is a full-parity surface`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(decisionRegistry, tt.from) {
				t.Fatalf("fixture lacks %q", tt.from)
			}
			withScanJobs(t, decisionScanJobs)
			_, _, err := parseRegistry(writeRegistry(t, strings.Replace(decisionRegistry, tt.from, tt.to, 1)))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("parseRegistry() error = %v, want containing %q", err, tt.want)
			}
		})
	}
}

func TestSurfaceDecisionsReleaseGapsAndRatchet(t *testing.T) {
	setup := func(t *testing.T, ratchet string) string {
		t.Helper()
		t.Chdir(t.TempDir())
		for _, dir := range []string{"testing", "internal", "web", "apple"} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(registryPath, []byte(strings.TrimSpace(decisionRegistry)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		// web proves both features; nothing proves them on tvOS or iPad.
		if err := os.WriteFile(filepath.Join("web", "party.test.ts"), []byte("// feature:watch-party\n// feature:search-keyword\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join("testing", "ratchet.json")
		if err := os.WriteFile(path, []byte(ratchet), 0o600); err != nil {
			t.Fatal(err)
		}
		withScanJobs(t, []scanJob{
			{dir: "internal", ext: "_test.go", targets: []string{"server"}},
			{dir: "web", ext: ".test.ts", targets: []string{"web"}},
			{dir: "apple", ext: ".swift", targets: []string{"tvos", "iphone", "ipad"}},
			{dir: "absent-android", ext: ".kt", targets: []string{"androidtv"}},
		})
		return path
	}
	const tightRatchet = `{"schemaVersion":1,"targets":{"web":{"minProven":1,"maxUndecided":0,"maxUnticketed":0},"ipad":{"minProven":0,"maxUndecided":1,"maxUnticketed":1},"androidtv":{"minProven":0,"maxUndecided":1,"maxUnticketed":0}}}`
	tests := []struct {
		name       string
		options    runOptions
		ratchet    string
		wantCode   int
		wantStdout []string
		wantStderr []string
		absent     []string
	}{
		{
			name:     "decision counts per surface",
			wantCode: 0,
			wantStdout: []string{
				"  web: supported=2 planned=0 unsupported=0 undecided=0 unticketed=0",
				"  tvos: supported=0 planned=2 unsupported=0 undecided=0 unticketed=1",
				"  ipad: supported=0 planned=1 unsupported=0 undecided=1 unticketed=1",
				"  iphone: supported=0 planned=0 unsupported=1 undecided=1 unticketed=0",
				"  androidtv (unassessable): supported=0 planned=0 unsupported=1 undecided=1 unticketed=0",
			},
		},
		{
			name:     "release gate passes for a proven surface",
			options:  runOptions{release: "1.0"},
			wantCode: 0,
			absent:   []string{"release gate failing"},
		},
		{
			name:     "release gate fails for an unproven targeted surface",
			options:  runOptions{release: "1.1"},
			wantCode: 1,
			wantStderr: []string{
				"1 cell(s) targeted at release <= 1.1 are not proven — release gate failing:",
				"watch-party @ tvos (release 1.1)",
			},
		},
		{
			name:       "release compares numerically",
			options:    runOptions{release: "1.10"},
			wantCode:   1,
			wantStderr: []string{"watch-party @ tvos (release 1.1)"},
		},
		{
			name:       "malformed release flag",
			options:    runOptions{release: "one"},
			wantCode:   2,
			wantStderr: []string{`-release "one" is not a version`},
		},
		{
			name:     "gaps group unticketed planned cells",
			options:  runOptions{gaps: true},
			wantCode: 0,
			wantStdout: []string{
				"GAPS (2 planned, unproven cell(s) with no ticket, by surface/area):",
				"  tvos/browse (1): search-keyword",
				"  ipad/browse (1): search-keyword",
			},
		},
		{
			name:     "ratchet at current values passes",
			ratchet:  tightRatchet,
			wantCode: 0,
			wantStdout: []string{
				"RATCHET ok web: undecided=0 maxUndecided=0",
				"RATCHET ok ipad: unticketed=1 maxUnticketed=1",
				"RATCHET ok androidtv: undecided=1 maxUndecided=1",
				"RATCHET skip androidtv: target root absent",
			},
		},
		{
			name:     "ratchet fails when undecided or unticketed grows",
			ratchet:  strings.Replace(strings.Replace(tightRatchet, `"maxUndecided":1`, `"maxUndecided":0`, 1), `"maxUnticketed":1`, `"maxUnticketed":0`, 1),
			wantCode: 1,
			wantStderr: []string{
				"ipad undecided=1 above ratchet maxUndecided=0",
				"ipad unticketed=1 above ratchet maxUnticketed=0",
			},
		},
		{
			name:       "server takes no decision ceilings",
			ratchet:    `{"schemaVersion":1,"targets":{"server":{"minProven":0,"maxUndecided":0}}}`,
			wantCode:   1,
			wantStderr: []string{"server is not a surface"},
		},
		{
			name:       "negative ceiling",
			ratchet:    `{"schemaVersion":1,"targets":{"web":{"minProven":0,"maxUnticketed":-1}}}`,
			wantCode:   1,
			wantStderr: []string{"web maxUnticketed is negative"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ratchetPath := setup(t, tt.ratchet)
			if tt.ratchet != "" {
				tt.options.ratchetPath = ratchetPath
			}
			var stdout, stderr bytes.Buffer
			code := run(tt.options, &stdout, &stderr)
			if code != tt.wantCode {
				t.Fatalf("run() code = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, tt.wantCode, stdout.String(), stderr.String())
			}
			for _, want := range tt.wantStdout {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("stdout missing %q:\n%s", want, stdout.String())
				}
			}
			for _, want := range tt.wantStderr {
				if !strings.Contains(stderr.String(), want) {
					t.Errorf("stderr missing %q:\n%s", want, stderr.String())
				}
			}
			for _, absent := range tt.absent {
				if strings.Contains(stderr.String(), absent) {
					t.Errorf("stderr unexpectedly contains %q:\n%s", absent, stderr.String())
				}
			}
		})
	}
}

var decisionScanJobs = []scanJob{
	{dir: "internal", ext: "_test.go", targets: []string{"server"}},
	{dir: "web", ext: ".test.ts", targets: []string{"web"}},
	{dir: "apple", ext: ".swift", targets: []string{"tvos", "iphone", "ipad"}},
	{dir: "android", ext: ".kt", targets: []string{"androidtv"}},
}

// decisionRegistry covers every decision state: watch-party is supported on
// web, planned and ticketed on tvOS, unsupported on androidtv (a full-parity
// surface here, so with an owner decision) and on iphone, and undecided on
// ipad. search-keyword is planned and unticketed on tvOS and iPad.
const decisionRegistry = `
schemaVersion: 1
targets: [server, web, tvos, iphone, ipad, androidtv]
fullParity: [androidtv]
features:
  - id: watch-party
    area: playback
    summary: Synchronised group playback.
    adr: ["0050"]
    applies: [server, web, tvos]
    unsupported:
      androidtv: Remote-only input: joins by phone handoff. (owner 2026-11-18)
      iphone: Covered by the iPad layout.
    tickets:
      tvos: CORE-2700
    release:
      web: "1.0"
      tvos: "1.1"
    status: partial
  - id: search-keyword
    area: browse
    summary: Search the library by keyword.
    adr: ["0011"]
    applies: [server, web, tvos, ipad]
    status: shipped
`

func setupFeaturecheckFixture(t *testing.T) string {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(filepath.Join("testing"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join("internal"), 0o700); err != nil {
		t.Fatal(err)
	}
	registry := `
schemaVersion: 1
targets: [server, web]
features:
  - id: console-missing
    area: console
    summary: Missing Console proof.
    adr: ["0007"]
    applies: [server]
    status: partial
  - id: api-proven
    area: api
    summary: Proven API behavior.
    adr: ["0007"]
    applies: [server]
    status: shipped
  - id: console-unassessable
    area: console
    summary: Unassessable Web proof.
    adr: ["0007"]
    applies: [web]
    status: planned
`
	if err := os.WriteFile(registryPath, []byte(strings.TrimSpace(registry)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("internal", "proof_test.go"), []byte("// feature:api-proven\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ratchetPath := filepath.Join("testing", "ratchet.json")
	ratchet := `{"schemaVersion":1,"targets":{"server":{"minProven":2}}}` + "\n"
	if err := os.WriteFile(ratchetPath, []byte(ratchet), 0o600); err != nil {
		t.Fatal(err)
	}

	withScanJobs(t, []scanJob{
		{dir: "internal", ext: "_test.go", targets: []string{"server"}},
		{dir: "missing-web-root", ext: ".test.ts", targets: []string{"web"}},
	})
	return ratchetPath
}

func withScanJobs(t *testing.T, jobs []scanJob) {
	t.Helper()
	oldScanJobs := scanJobs
	scanJobs = jobs
	t.Cleanup(func() {
		scanJobs = oldScanJobs
	})
}

func writeRegistry(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "features.yaml")
	if err := os.WriteFile(path, []byte(strings.TrimSpace(body)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestScanRootsAcrossTheAppleSplit covers CORE-1514: the closed iPhone, iPad
// and tvOS code moves from beamfall-apple to beamfall-apple-mobile-tv. Before
// the split the old repo still credits those targets; after it they need the
// closed repo, and without it they are unassessable with a SKIP line rather
// than scored against the open half alone.
func TestScanRootsAcrossTheAppleSplit(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		preSplit, closedPresent       bool
		wantTVOS, wantMacOS, wantSkip bool
		wantClosedProof               bool
	}{
		{name: "pre-split layout", preSplit: true, wantTVOS: true, wantMacOS: true},
		{name: "split, closed repo present", closedPresent: true, wantTVOS: true, wantMacOS: true, wantClosedProof: true},
		{name: "split, closed repo absent", wantMacOS: true, wantSkip: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			open := filepath.Join(root, "beamfall-apple")
			closed := filepath.Join(root, "beamfall-apple-mobile-tv")
			writeSwift(t, filepath.Join(open, "Tests", "BeamfallTVTests", "HomeTests.swift"), "// feature:open-proof")
			if tc.preSplit {
				writeSwift(t, filepath.Join(open, "Apps", "BeamfallMobile", "App.swift"), "// feature:closed-proof")
			}
			if tc.closedPresent {
				writeSwift(t, filepath.Join(closed, "Tests", "BeamfallTVTests", "AppTests.swift"), "// feature:closed-proof")
			}
			jobs := []scanJob{
				{dir: open, ext: ".swift", targets: []string{"tvos", "macos"}, surfaces: appleSurfaceDirs},
				{dir: closed, ext: ".swift", targets: []string{"tvos"}, requiredUnless: filepath.Join(open, "Apps", "BeamfallMobile")},
			}
			var out strings.Builder
			covered, _, assessable := scanRoots(jobs, &out)
			if assessable["tvos"] != tc.wantTVOS || assessable["macos"] != tc.wantMacOS {
				t.Fatalf("assessable = %v, want tvos=%v macos=%v", assessable, tc.wantTVOS, tc.wantMacOS)
			}
			if skipped := strings.Contains(out.String(), "SKIP "+closed); skipped != tc.wantSkip {
				t.Fatalf("output %q: SKIP line = %v, want %v", out.String(), skipped, tc.wantSkip)
			}
			if tc.wantTVOS && !covered["tvos"]["open-proof"] {
				t.Fatal("the open repo's marker stopped crediting tvos")
			}
			if got := covered["tvos"]["closed-proof"] && !covered["macos"]["closed-proof"]; tc.wantClosedProof && !got {
				t.Fatalf("closed-repo marker coverage = %v, want tvos only", covered)
			}
		})
	}
}

func writeSwift(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// releaseRegistry targets 1.0 on four surfaces. At 1.0: web proves two cells
// and misses one with no ticket; tvOS misses a ticketed cell; iPad misses an
// unticketed one; androidtv has no source root, so its cell is unassessable.
// release-later targets 1.1 and must stay out of a 1.0 report.
const releaseRegistry = `
schemaVersion: 1
targets: [server, web, tvos, ipad, androidtv]
features:
  - id: pair-device
    area: auth
    summary: Pair a device.
    adr: ["0012"]
    applies: [server, web, tvos]
    tickets:
      tvos: CORE-2700
    release:
      web: "1.0"
      tvos: "1.0"
    status: partial
  - id: search-keyword
    area: browse
    summary: Search by keyword.
    adr: ["0011"]
    applies: [server, web, ipad]
    release:
      web: "1.0"
      ipad: "1.0"
    status: shipped
  - id: queue-edit
    area: playback
    summary: Edit the play queue.
    adr: ["0050"]
    applies: [web, androidtv]
    release:
      web: "1.0"
      androidtv: "1.0"
    status: planned
  - id: release-later
    area: playback
    summary: Ships after 1.0.
    adr: ["0050"]
    applies: [web]
    release:
      web: "1.1"
    status: planned
`

// releaseFixedNow stamps the JSON document in tests.
func releaseFixedNow() time.Time { return time.Date(2026, 11, 28, 9, 30, 15, 0, time.UTC) }

// setupReleaseFixture writes releaseRegistry, a web proof for the first two
// features and the given ratchet. androidRoot makes the androidtv root exist
// (so it is assessable) instead of absent behind a requiredUnless SKIP line.
func setupReleaseFixture(t *testing.T, androidRoot bool, ratchet string) string {
	t.Helper()
	t.Chdir(t.TempDir())
	for _, dir := range []string{"testing", "internal", "web", "apple"} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	jobs := []scanJob{
		{dir: "internal", ext: "_test.go", targets: []string{"server"}},
		{dir: "web", ext: ".test.ts", targets: []string{"web"}},
		{dir: "apple", ext: ".swift", targets: []string{"tvos", "ipad"}},
	}
	if androidRoot {
		if err := os.MkdirAll("android", 0o700); err != nil {
			t.Fatal(err)
		}
		jobs = append(jobs, scanJob{dir: "android", ext: ".kt", targets: []string{"androidtv"}})
	} else {
		jobs = append(jobs, scanJob{dir: "android", ext: ".kt", targets: []string{"androidtv"}, requiredUnless: "android-old"})
	}
	withScanJobs(t, jobs)
	files := map[string]string{
		registryPath:                         strings.TrimSpace(releaseRegistry) + "\n",
		filepath.Join("web", "pair.test.ts"): "// feature:pair-device\n// feature:search-keyword\n",
	}
	path := filepath.Join("testing", "ratchet.json")
	files[path] = ratchet
	for name, body := range files {
		if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestReleaseReportCountsAndExit(t *testing.T) {
	setupReleaseFixture(t, false, "{}")
	var stdout, stderr bytes.Buffer
	code := run(runOptions{release: "1.0", report: true}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run() code = %d, want 0 for -report\nstderr:\n%s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"release 1.0 feature progress: 6 cell(s) targeted, 2 proven, 1 missing with a ticket, 3 missing with no ticket",
		"  web: targeted=3 proven=2 missing-with-ticket=0 missing-no-ticket=1",
		"  tvos: targeted=1 proven=0 missing-with-ticket=1 missing-no-ticket=0",
		"  ipad: targeted=1 proven=0 missing-with-ticket=0 missing-no-ticket=1",
		"  androidtv (unassessable): targeted=1 proven=0 missing-with-ticket=0 missing-no-ticket=1",
		"MISSING (4 cell(s), by surface/area):",
		"  web/playback (1):\n    queue-edit      no ticket\n",
		"  tvos/auth (1):\n    pair-device     CORE-2700\n",
		"  ipad/browse (1):\n    search-keyword  no ticket\n",
		"  androidtv/playback (1):\n    queue-edit      no ticket [target root absent]\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("report missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "release-later") {
		t.Errorf("report lists a 1.1 cell in the 1.0 report:\n%s", out)
	}
	if strings.Contains(out, "feature-coverage ledger") {
		t.Errorf("report prints the full ledger:\n%s", out)
	}
	if strings.Contains(stderr.String(), "release gate failing") {
		t.Errorf("-report reported a release gate failure:\n%s", stderr.String())
	}
}

func TestReleaseStrictExitWithoutReport(t *testing.T) {
	tests := []struct {
		name     string
		options  runOptions
		wantCode int
		wantErr  []string
	}{
		{
			name:     "strict release fails on unproven cells",
			options:  runOptions{release: "1.0"},
			wantCode: 1,
			wantErr: []string{
				"4 cell(s) targeted at release <= 1.0 are not proven — release gate failing:",
				"pair-device @ tvos (release 1.0)",
				"search-keyword @ ipad (release 1.0)",
				"queue-edit @ web (release 1.0)",
				"queue-edit @ androidtv (release 1.0; target root absent)",
			},
		},
		{
			name:     "json exits zero on unproven cells",
			options:  runOptions{release: "1.0", jsonOut: true},
			wantCode: 0,
		},
		{
			name:     "report without a release is a usage error",
			options:  runOptions{report: true},
			wantCode: 2,
			wantErr:  []string{"-report, -json and -record-release-ratchet need -release X.Y"},
		},
		{
			name:     "json without a release is a usage error",
			options:  runOptions{jsonOut: true},
			wantCode: 2,
			wantErr:  []string{"need -release X.Y"},
		},
		{
			name:     "record without a release is a usage error",
			options:  runOptions{recordPath: "testing/ratchet.json"},
			wantCode: 2,
			wantErr:  []string{"need -release X.Y"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupReleaseFixture(t, false, "{}")
			var stdout, stderr bytes.Buffer
			if code := run(tt.options, &stdout, &stderr); code != tt.wantCode {
				t.Fatalf("run() code = %d, want %d\nstderr:\n%s", code, tt.wantCode, stderr.String())
			}
			for _, want := range tt.wantErr {
				if !strings.Contains(stderr.String(), want) {
					t.Errorf("stderr missing %q:\n%s", want, stderr.String())
				}
			}
		})
	}
}

func TestReleaseJSONSchema(t *testing.T) {
	setupReleaseFixture(t, false, "{}")
	var stdout, stderr bytes.Buffer
	code := run(runOptions{release: "1.0", jsonOut: true, now: releaseFixedNow}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run() code = %d, want 0\nstderr:\n%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "SKIP android") {
		t.Errorf("scan notes belong on stderr beside the JSON, got:\n%s", stderr.String())
	}
	// Decoding strictly pins the schema: an unknown or renamed field fails.
	var got releaseReport
	decoder := json.NewDecoder(bytes.NewReader(stdout.Bytes()))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&got); err != nil {
		t.Fatalf("stdout is not a release report: %v\n%s", err, stdout.String())
	}
	if decoder.More() {
		t.Fatalf("stdout holds more than one JSON document:\n%s", stdout.String())
	}
	if got.SchemaVersion != 1 || got.Release != "1.0" || got.Generated != "2026-11-28T09:30:15Z" {
		t.Errorf("header = {%d %q %q}, want {1 \"1.0\" \"2026-11-28T09:30:15Z\"}", got.SchemaVersion, got.Release, got.Generated)
	}
	wantSurfaces := []releaseSurface{
		{Surface: "web", Assessable: true, Targeted: 3, Proven: 2, Missing: 1, MissingUnticketed: 1},
		{Surface: "tvos", Assessable: true, Targeted: 1, Missing: 1, MissingTicketed: 1},
		{Surface: "ipad", Assessable: true, Targeted: 1, Missing: 1, MissingUnticketed: 1},
		{Surface: "androidtv", Targeted: 1, Missing: 1, MissingUnticketed: 1},
	}
	if len(got.Surfaces) != len(wantSurfaces) {
		t.Fatalf("surfaces = %#v, want %#v", got.Surfaces, wantSurfaces)
	}
	for i, want := range wantSurfaces {
		if got.Surfaces[i] != want {
			t.Errorf("surfaces[%d] = %#v, want %#v", i, got.Surfaces[i], want)
		}
	}
	wantCells := []releaseCell{
		{Feature: "pair-device", Area: "auth", Surface: "web", Release: "1.0", Status: "proven"},
		{Feature: "search-keyword", Area: "browse", Surface: "web", Release: "1.0", Status: "proven"},
		{Feature: "queue-edit", Area: "playback", Surface: "web", Release: "1.0", Status: "missing"},
		{Feature: "pair-device", Area: "auth", Surface: "tvos", Release: "1.0", Status: "missing", Ticket: "CORE-2700"},
		{Feature: "search-keyword", Area: "browse", Surface: "ipad", Release: "1.0", Status: "missing"},
		{Feature: "queue-edit", Area: "playback", Surface: "androidtv", Release: "1.0", Status: "unassessable"},
	}
	if len(got.Cells) != len(wantCells) {
		t.Fatalf("cells = %#v, want %#v", got.Cells, wantCells)
	}
	for i, want := range wantCells {
		if got.Cells[i] != want {
			t.Errorf("cells[%d] = %#v, want %#v", i, got.Cells[i], want)
		}
	}
	// The totals are derived from the cells; keep them from drifting apart.
	for _, row := range got.Surfaces {
		var targeted, proven, ticketed int
		for _, cell := range got.Cells {
			if cell.Surface != row.Surface {
				continue
			}
			targeted++
			if cell.Status == "proven" {
				proven++
			} else if cell.Ticket != "" {
				ticketed++
			}
		}
		if row.Targeted != targeted || row.Proven != proven || row.MissingTicketed != ticketed || row.Missing != targeted-proven {
			t.Errorf("%s totals %#v disagree with its cells", row.Surface, row)
		}
	}
	for _, key := range []string{`"schemaVersion"`, `"generated"`, `"surfaces"`, `"cells"`, `"missingUnticketed"`, `"ticket"`} {
		if !strings.Contains(stdout.String(), key) {
			t.Errorf("JSON missing key %s:\n%s", key, stdout.String())
		}
	}
}

func TestReleaseRatchetFloorAndCeiling(t *testing.T) {
	// Counts at 1.0 with every root present except androidtv's:
	// web proven=2 unticketed=1, tvos proven=0 unticketed=0, ipad proven=0
	// unticketed=1, androidtv unticketed=1 (floor skipped).
	const recorded = `{"schemaVersion":1,"targets":{"server":{"minProven":0}},"release":{"version":"1.0","surfaces":{` +
		`"web":{"minProven":2,"maxUnticketedMissing":1},` +
		`"tvos":{"minProven":0,"maxUnticketedMissing":0},` +
		`"ipad":{"minProven":0,"maxUnticketedMissing":1},` +
		`"androidtv":{"minProven":5,"maxUnticketedMissing":1}}}}`
	tests := []struct {
		name       string
		ratchet    string
		wantCode   int
		wantStdout []string
		wantStderr []string
	}{
		{
			name:     "recorded values pass while cells are unfinished",
			ratchet:  recorded,
			wantCode: 0,
			wantStdout: []string{
				"RATCHET ok release 1.0 web: proven=2 minProven=2",
				"RATCHET ok release 1.0 web: missing-no-ticket=1 maxUnticketedMissing=1",
				"RATCHET skip release 1.0 androidtv: target root absent",
			},
		},
		{
			name:       "an absent root skips the ceiling too",
			ratchet:    strings.Replace(recorded, `"androidtv":{"minProven":5,"maxUnticketedMissing":1}`, `"androidtv":{"minProven":5,"maxUnticketedMissing":0}`, 1),
			wantCode:   0,
			wantStdout: []string{"RATCHET skip release 1.0 androidtv: target root absent"},
		},
		{
			name:       "a dropped floor fails",
			ratchet:    strings.Replace(recorded, `"web":{"minProven":2`, `"web":{"minProven":3`, 1),
			wantCode:   1,
			wantStderr: []string{"release 1.0 web proven=2 below ratchet minProven=3"},
		},
		{
			name:       "a raised ceiling fails",
			ratchet:    strings.Replace(recorded, `"web":{"minProven":2,"maxUnticketedMissing":1}`, `"web":{"minProven":2,"maxUnticketedMissing":0}`, 1),
			wantCode:   1,
			wantStderr: []string{"release 1.0 web missing-no-ticket=1 above ratchet maxUnticketedMissing=0"},
		},
		{
			name:       "a surface with no entry has floor and ceiling zero",
			ratchet:    strings.Replace(recorded, `"ipad":{"minProven":0,"maxUnticketedMissing":1},`, ``, 1),
			wantCode:   1,
			wantStderr: []string{"release 1.0 ipad missing-no-ticket=1 above ratchet maxUnticketedMissing=0"},
		},
		{
			name:       "malformed version",
			ratchet:    strings.Replace(recorded, `"version":"1.0"`, `"version":"one"`, 1),
			wantCode:   1,
			wantStderr: []string{`release ratchet version "one" is not a version`},
		},
		{
			name:       "server is not a release surface",
			ratchet:    strings.Replace(recorded, `"tvos":{`, `"server":{"minProven":0,"maxUnticketedMissing":0},"tvos":{`, 1),
			wantCode:   1,
			wantStderr: []string{`release ratchet surface "server" is not a registry surface`},
		},
		{
			name:       "negative ceiling",
			ratchet:    strings.Replace(recorded, `"tvos":{"minProven":0,"maxUnticketedMissing":0}`, `"tvos":{"minProven":0,"maxUnticketedMissing":-1}`, 1),
			wantCode:   1,
			wantStderr: []string{"release ratchet tvos maxUnticketedMissing is negative"},
		},
		{
			name:     "a ratchet without a release section checks nothing extra",
			ratchet:  `{"schemaVersion":1,"targets":{"server":{"minProven":0}}}`,
			wantCode: 0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := setupReleaseFixture(t, false, tt.ratchet)
			var stdout, stderr bytes.Buffer
			code := run(runOptions{ratchetPath: path}, &stdout, &stderr)
			if code != tt.wantCode {
				t.Fatalf("run() code = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, tt.wantCode, stdout.String(), stderr.String())
			}
			for _, want := range tt.wantStdout {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("stdout missing %q:\n%s", want, stdout.String())
				}
			}
			for _, want := range tt.wantStderr {
				if !strings.Contains(stderr.String(), want) {
					t.Errorf("stderr missing %q:\n%s", want, stderr.String())
				}
			}
		})
	}
}

func TestRecordReleaseRatchet(t *testing.T) {
	const before = `{
  "schemaVersion": 1,
  "targets": {
    "server": { "minProven": 0 },
    "web": { "minProven": 1, "maxUndecided": 9, "maxUnticketed": 9 }
  }
}
`
	t.Run("rewrites only the release section from measured counts", func(t *testing.T) {
		path := setupReleaseFixture(t, true, before)
		var stdout, stderr bytes.Buffer
		if code := run(runOptions{release: "1.0", recordPath: path}, &stdout, &stderr); code != 0 {
			t.Fatalf("run() code = %d, want 0\nstderr:\n%s", code, stderr.String())
		}
		got, err := os.ReadFile(filepath.Clean(path))
		if err != nil {
			t.Fatal(err)
		}
		want := strings.TrimSuffix(before, "\n}\n") + `,
  "release": {
    "version": "1.0",
    "surfaces": {
      "web": { "minProven": 2, "maxUnticketedMissing": 1 },
      "tvos": { "minProven": 0, "maxUnticketedMissing": 0 },
      "ipad": { "minProven": 0, "maxUnticketedMissing": 1 },
      "androidtv": { "minProven": 0, "maxUnticketedMissing": 1 }
    }
  }
}
`
		if string(got) != want {
			t.Fatalf("recorded ratchet =\n%s\nwant\n%s", got, want)
		}
		if !strings.Contains(stdout.String(), "recorded the release 1.0 ratchet in") {
			t.Errorf("stdout does not say what was recorded:\n%s", stdout.String())
		}
		// The recorded numbers are the ones the next ratchet run measures.
		stdout.Reset()
		stderr.Reset()
		if code := run(runOptions{ratchetPath: path}, &stdout, &stderr); code != 0 {
			t.Fatalf("ratchet after record: code = %d, want 0\nstderr:\n%s", code, stderr.String())
		}
	})
	t.Run("refuses while a surface with release cells has no root", func(t *testing.T) {
		path := setupReleaseFixture(t, false, before)
		var stdout, stderr bytes.Buffer
		if code := run(runOptions{release: "1.0", recordPath: path}, &stdout, &stderr); code != 1 {
			t.Fatalf("run() code = %d, want 1\nstderr:\n%s", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "target root absent for androidtv") {
			t.Errorf("stderr does not name the absent surface:\n%s", stderr.String())
		}
		got, err := os.ReadFile(filepath.Clean(path))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != before {
			t.Errorf("refused record changed the ratchet:\n%s", got)
		}
	})
}

func TestFormatRatchetFileKeepsTheCommittedLayout(t *testing.T) {
	const committed = `{
  "schemaVersion": 1,
  "targets": {
    "server": { "minProven": 50 },
    "web": { "minProven": 59, "maxUndecided": 62, "maxUnticketed": 72 }
  },
  "release": {
    "version": "1.0",
    "surfaces": {
      "web": { "minProven": 7, "maxUnticketedMissing": 2 }
    }
  }
}
`
	var ratchet ratchetFile
	if err := json.Unmarshal([]byte(committed), &ratchet); err != nil {
		t.Fatal(err)
	}
	got, err := formatRatchetFile(ratchet, []string{"server", "web", "tvos"})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != committed {
		t.Errorf("formatRatchetFile() =\n%s\nwant\n%s", got, committed)
	}
	if _, err := formatRatchetFile(ratchet, []string{"server"}); err == nil {
		t.Error("formatRatchetFile() accepted a target the registry lacks")
	}
}

func TestReleaseJSONEmptyCellsIsAnArray(t *testing.T) {
	setupReleaseFixture(t, false, "{}")
	var stdout, stderr bytes.Buffer
	if code := run(runOptions{release: "0.5", jsonOut: true, now: releaseFixedNow}, &stdout, &stderr); code != 0 {
		t.Fatalf("run() code = %d, want 0\nstderr:\n%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"cells": []`) {
		t.Errorf("a release with no cells must serialize cells as [], got:\n%s", stdout.String())
	}
}

func TestRecordReleaseRatchetRefusesUnknownFields(t *testing.T) {
	const before = `{"schemaVersion":1,"note":"keep","targets":{"server":{"minProven":0}}}`
	path := setupReleaseFixture(t, true, before)
	var stdout, stderr bytes.Buffer
	if code := run(runOptions{release: "1.0", recordPath: path}, &stdout, &stderr); code != 1 {
		t.Fatalf("run() code = %d, want 1\nstderr:\n%s", code, stderr.String())
	}
	got, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != before {
		t.Errorf("refused record changed the ratchet:\n%s", got)
	}
}

func TestRecordReleaseRatchetRefusesUnusableBaselines(t *testing.T) {
	for name, before := range map[string]string{
		"trailing data": `{"schemaVersion":1,"targets":{"server":{"minProven":0}}}{"x":1}`,
		"no targets":    `{"schemaVersion":1}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := setupReleaseFixture(t, true, before)
			var stdout, stderr bytes.Buffer
			if code := run(runOptions{release: "1.0", recordPath: path}, &stdout, &stderr); code != 1 {
				t.Fatalf("run() code = %d, want 1\nstderr:\n%s", code, stderr.String())
			}
			got, err := os.ReadFile(filepath.Clean(path))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != before {
				t.Errorf("refused record changed the ratchet:\n%s", got)
			}
		})
	}
}

func TestRecordReleaseRatchetCannotRunWithRatchetCheck(t *testing.T) {
	path := setupReleaseFixture(t, true, `{"schemaVersion":1,"targets":{"server":{"minProven":0}}}`)
	var stdout, stderr bytes.Buffer
	if code := run(runOptions{release: "1.0", recordPath: path, ratchetPath: path}, &stdout, &stderr); code != 2 {
		t.Fatalf("run() code = %d, want 2\nstderr:\n%s", code, stderr.String())
	}
}

func TestScanMarkersSkipsNestedLaneWorktrees(t *testing.T) {
	root := t.TempDir()
	write := func(rel string) {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("// feature:live-feature\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("a_test.go")
	write(".wt-cl-1/stale_test.go")
	proven, _ := scanMarkers(scanJob{dir: root, ext: "_test.go", targets: []string{"server"}})
	if !proven["server"]["live-feature"] {
		t.Fatalf("the checkout's own test did not prove its marker: %v", proven)
	}
	write2 := filepath.Join(root, "a_test.go")
	if err := os.Remove(write2); err != nil {
		t.Fatal(err)
	}
	proven, _ = scanMarkers(scanJob{dir: root, ext: "_test.go", targets: []string{"server"}})
	if proven["server"]["live-feature"] {
		t.Fatalf("a nested lane worktree proved a marker: %v", proven)
	}
}

func TestFeatureMatrixJSON(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, dir := range []string{"testing", "internal", "web", "apple"} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const registry = `
schemaVersion: 1
targets: [server, web, tvos, iphone, ipad, androidtv]
fullParity: [androidtv]
features:
  - id: watch-party
    area: playback
    summary: "Synchronised group playback."
    adr: ["0050", "0237"]
    applies: [server, web, tvos]
    unsupported:
      androidtv: Remote-only input: joins by phone handoff. (owner 2026-11-18)
      iphone: Covered by the iPad layout.
    tickets:
      tvos: CORE-2700
    release:
      web: "1.0"
      tvos: "1.1"
    distributions:
      web: [web]
      tvos: [app-store, direct]
    status: partial
  - id: search-keyword
    area: browse
    summary: Search the library by keyword.
    adr: ["0011"]
    applies: [server, web, tvos, ipad]
    status: shipped
  - id: client-only
    area: ux
    summary: Client-only layout feature.
    adr: ["0012"]
    applies: [web]
    status: planned
`
	if err := os.WriteFile(registryPath, []byte(strings.TrimSpace(registry)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("internal", "party_test.go"), []byte("// feature:watch-party\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("web", "party.test.ts"), []byte("// feature:watch-party\n// feature:search-keyword\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	withScanJobs(t, []scanJob{
		{dir: "internal", ext: "_test.go", targets: []string{"server"}},
		{dir: "web", ext: ".test.ts", targets: []string{"web"}},
		{dir: "apple", ext: ".swift", targets: []string{"tvos", "iphone", "ipad"}},
		{dir: "absent-android", ext: ".kt", targets: []string{"androidtv"}, requiredUnless: "android-old"},
	})

	var stdout, stderr bytes.Buffer
	code := run(runOptions{matrixJSON: true, now: releaseFixedNow}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("run(-matrix-json) code = %d, want 0\nstderr:\n%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "SKIP absent-android") {
		t.Errorf("scan notes belong on stderr beside matrix JSON, got:\n%s", stderr.String())
	}

	var got featureMatrix
	dec := json.NewDecoder(bytes.NewReader(stdout.Bytes()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("stdout is not a valid featureMatrix: %v\n%s", err, stdout.String())
	}
	if dec.More() {
		t.Fatalf("stdout holds more than one JSON document:\n%s", stdout.String())
	}

	if got.Profile != "taskman-feature-matrix/0" {
		t.Errorf("profile = %q, want taskman-feature-matrix/0", got.Profile)
	}
	if got.SyncedAt != "2026-11-28T09:30:15Z" {
		t.Errorf("syncedAt = %q, want 2026-11-28T09:30:15Z", got.SyncedAt)
	}
	if got.Source != registryPath {
		t.Errorf("source = %q, want %q", got.Source, registryPath)
	}
	if strings.Join(got.Targets, ",") != "server,web,tvos,iphone,ipad,androidtv" {
		t.Errorf("targets = %v", got.Targets)
	}
	if strings.Join(got.FullParity, ",") != "androidtv" {
		t.Errorf("fullParity = %v", got.FullParity)
	}
	if len(got.Features) != 3 {
		t.Fatalf("len(features) = %d, want 3", len(got.Features))
	}

	wp := got.Features[0]
	if wp.FeatureID != "watch-party" || wp.Area != "playback" || wp.Summary != "Synchronised group playback." || wp.Status != "partial" {
		t.Errorf("watch-party metadata = %#v", wp)
	}
	if strings.Join(wp.ADR, ",") != "0050,0237" {
		t.Errorf("watch-party adr = %#v, want [0050 0237]", wp.ADR)
	}
	if c := wp.Surfaces["server"]; c.State != "supported" || c.Reason != "" || c.TicketID != "" || c.Release != "" || len(c.Distributions) != 0 {
		t.Errorf("watch-party.server = %#v", c)
	}
	if c := wp.Surfaces["web"]; c.State != "supported" || c.Release != "1.0" || strings.Join(c.Distributions, ",") != "web" {
		t.Errorf("watch-party.web = %#v", c)
	}
	if c := wp.Surfaces["tvos"]; c.State != "planned" || c.TicketID != "CORE-2700" || c.Release != "1.1" || strings.Join(c.Distributions, ",") != "app-store,direct" {
		t.Errorf("watch-party.tvos = %#v", c)
	}
	if c := wp.Surfaces["androidtv"]; c.State != "unsupported" || c.Reason != "Remote-only input: joins by phone handoff. (owner 2026-11-18)" {
		t.Errorf("watch-party.androidtv = %#v", c)
	}
	if c := wp.Surfaces["iphone"]; c.State != "unsupported" || c.Reason != "Covered by the iPad layout." {
		t.Errorf("watch-party.iphone = %#v", c)
	}
	if c := wp.Surfaces["ipad"]; c.State != "undecided" || c.Reason != "" {
		t.Errorf("watch-party.ipad = %#v", c)
	}
	if c := got.Features[1].Surfaces["server"]; c.State != "planned" {
		t.Errorf("search-keyword.server = %#v, want planned", c)
	}
	if c := got.Features[2].Surfaces["server"]; c.State != "undecided" {
		t.Errorf("client-only.server = %#v, want undecided", c)
	}

	// Cross-check derived counts against the default text report.
	var textOut, textErr bytes.Buffer
	if code := run(runOptions{}, &textOut, &textErr); code != 0 {
		t.Fatalf("run() code = %d, want 0\nstderr:\n%s", code, textErr.String())
	}
	for _, tgt := range got.Targets {
		if tgt == serverTarget {
			continue
		}
		var supported, planned, unsupported, undecided int
		for _, f := range got.Features {
			switch f.Surfaces[tgt].State {
			case "supported":
				supported++
			case "planned":
				planned++
			case "unsupported":
				unsupported++
			case "undecided":
				undecided++
			default:
				t.Fatalf("unexpected state %q for %s/%s", f.Surfaces[tgt].State, f.FeatureID, tgt)
			}
		}
		want := fmt.Sprintf("supported=%d planned=%d unsupported=%d undecided=%d", supported, planned, unsupported, undecided)
		if !strings.Contains(textOut.String(), "  "+tgt) || !strings.Contains(textOut.String(), want) {
			t.Errorf("text report missing %s %q:\n%s", tgt, want, textOut.String())
		}
	}

	// Reject incompatible JSON output flags.
	var badOut, badErr bytes.Buffer
	if code := run(runOptions{matrixJSON: true, jsonOut: true, release: "1.0"}, &badOut, &badErr); code != 2 {
		t.Fatalf("run(-matrix-json -json) code = %d, want 2", code)
	}
}

func TestMatrixRejectsSiblingAndGateModes(t *testing.T) {
	for _, opts := range []runOptions{
		{siblingsFresh: true},
		{ratchetPath: "ratchet.json", allowMissing: true},
		{strict: true},
		{strictAreas: "console"},
		{release: "1.0"},
		{gaps: true},
	} {
		opts.matrixJSON = true
		var stdout, stderr bytes.Buffer
		if code := run(opts, &stdout, &stderr); code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "runs alone") {
			t.Errorf("run(%+v) code=%d stdout=%q stderr=%q", opts, code, stdout.String(), stderr.String())
		}
	}
}

func TestFeatureMatrixJSONAbsentRootsDiagnostic(t *testing.T) {
	for _, tc := range []struct {
		name        string
		creditOnly  bool
		fallback    string
		wantMissing bool
	}{
		{"required", false, "", true},
		{"credit only", true, "", true},
		{"fallback exists", false, "internal", false},
		{"fallback missing", false, "no-fallback", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupFeaturecheckFixture(t)
			web := scanJobs[1]
			web.creditOnly = tc.creditOnly
			web.requiredUnless = tc.fallback
			withScanJobs(t, []scanJob{scanJobs[0], web, web})
			var stdout, stderr bytes.Buffer
			if code := run(runOptions{matrixJSON: true}, &stdout, &stderr); code != 0 {
				t.Fatalf("matrix exit %d: %s", code, stderr.String())
			}
			var matrix featureMatrix
			if err := json.Unmarshal(stdout.Bytes(), &matrix); err != nil || matrix.Profile != matrixProfile {
				t.Fatalf("invalid matrix output: %v: %s", err, stdout.String())
			}
			diag := incompleteMatrixDiagPrefix + web.dir + "\n"
			if strings.Contains(stderr.String(), diag) != tc.wantMissing {
				t.Fatalf("wanted missing-root diagnostic %v, got %q", tc.wantMissing, stderr.String())
			}
		})
	}
}

// TestRatchetFailureNamesAbsentRoots covers CORE-4736: an isolated checkout
// without ../beamfall-web failed the ratchet on counts alone; the failure now
// names the roots that credited nothing.
func TestRatchetFailureNamesAbsentRoots(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, dir := range []string{"testing", "internal"} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(registryPath, []byte(strings.TrimSpace(decisionRegistry)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	withScanJobs(t, []scanJob{
		{dir: "internal", ext: "_test.go", targets: []string{"server"}},
		{dir: "sibling-web", ext: ".test.ts", targets: []string{"web"}},
		{dir: "sibling-web", ext: ".test.tsx", targets: []string{"web"}},
		{dir: "sibling-apple", ext: ".swift", targets: []string{"tvos", "iphone", "ipad"}},
		{dir: "sibling-android", ext: ".kt", targets: []string{"androidtv"}},
	})
	if got := absentRoots(scanJobs, false); strings.Join(got, ",") != "sibling-android,sibling-apple,sibling-web" {
		t.Fatalf("absentRoots = %v", got)
	}
	// Optional roots are absent by design: credit-only kits, and roots whose
	// requiredUnless fallback exists. Neither is listed.
	optional := []scanJob{
		{dir: "sibling-kit", ext: ".swift", targets: []string{"tvos"}, creditOnly: true},
		{dir: "sibling-split", ext: ".swift", targets: []string{"tvos"}, requiredUnless: "internal"},
		{dir: "sibling-split-missing", ext: ".swift", targets: []string{"tvos"}, requiredUnless: "no-such-fallback"},
	}
	if got := absentRoots(optional, false); strings.Join(got, ",") != "sibling-split-missing" {
		t.Fatalf("absentRoots(optional, false) = %v, want only the root without its fallback", got)
	}
	ratchet := filepath.Join(t.TempDir(), "ratchet.json")
	if err := os.WriteFile(ratchet, []byte(`{"schemaVersion":1,"targets":{"server":{"minProven":1}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run(runOptions{ratchetPath: ratchet}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit = %d, want 1; stderr:\n%s", code, stderr.String())
	}
	if want := "these scan roots are absent and credited nothing: sibling-android, sibling-apple, sibling-web"; !strings.Contains(stderr.String(), want) {
		t.Fatalf("stderr lacks %q:\n%s", want, stderr.String())
	}
}

// TestRatchetMissingSiblingIsNotARegression covers CORE-4787 and the
// clean-checkout canary (beamfall/core#297): web stays assessable from Core's
// own app tests while ../beamfall-web is absent, so cells only that sibling
// proves looked unproven and unticketed and the ratchet reported a regression.
func TestRatchetMissingSiblingIsNotARegression(t *testing.T) {
	const ratchet = `{"schemaVersion":1,"targets":{"web":{"minProven":1,"maxUnticketed":0}}}`
	setup := func(t *testing.T, sibling string) string {
		t.Helper()
		t.Chdir(t.TempDir())
		for _, dir := range []string{"testing", "internal", "web"} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(registryPath, []byte(strings.TrimSpace(decisionRegistry)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		// Core's web app proves watch-party; only the sibling proves search-keyword.
		if err := os.WriteFile(filepath.Join("web", "party.test.ts"), []byte("// feature:watch-party\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		switch sibling {
		case "proves":
			if err := os.MkdirAll("sibling-web", 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join("sibling-web", "search.test.ts"), []byte("// feature:search-keyword\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		case "empty":
			if err := os.MkdirAll("sibling-web", 0o700); err != nil {
				t.Fatal(err)
			}
		}
		path := filepath.Join("testing", "ratchet.json")
		if err := os.WriteFile(path, []byte(ratchet), 0o600); err != nil {
			t.Fatal(err)
		}
		withScanJobs(t, []scanJob{
			{dir: "internal", ext: "_test.go", targets: []string{"server"}},
			{dir: "web", ext: ".test.ts", targets: []string{"web"}},
			{dir: "sibling-web", ext: ".test.ts", targets: []string{"web"}},
			{dir: "sibling-kit", ext: ".test.ts", targets: []string{"web"}, creditOnly: true},
			{dir: "apple", ext: "Tests.swift", targets: []string{"tvos", "iphone", "ipad"}},
			{dir: "android", ext: "Test.kt", targets: []string{"androidtv"}},
		})
		return path
	}
	tests := []struct {
		name         string
		sibling      string
		allowMissing bool
		wantCode     int
		wantStdout   []string
		wantStderr   []string
		absent       []string
	}{
		{
			name:     "absent sibling is a distinct missing-checkout failure",
			wantCode: 1,
			wantStderr: []string{
				"missing sibling checkout (not a ratchet regression):",
				"web: sibling root(s) not found: sibling-web; their proofs were not counted, so unticketed=1 against maxUnticketed=0 cannot be judged",
			},
			absent: []string{"coverage ratchet failed", "sibling-kit"},
		},
		{
			name:         "absent sibling is skipped under -allow-missing-repos",
			allowMissing: true,
			wantCode:     0,
			wantStdout: []string{
				"RATCHET ok web: proven=1 minProven=1",
				"RATCHET skip web: unticketed=1 maxUnticketed=0 not assessable, sibling root(s) absent: sibling-web (-allow-missing-repos)",
			},
			absent: []string{"missing sibling checkout"},
		},
		{
			name:       "present sibling credits its proof",
			sibling:    "proves",
			wantCode:   0,
			wantStdout: []string{"RATCHET ok web: unticketed=0 maxUnticketed=0"},
		},
		{
			name:         "present sibling without the proof is still a regression",
			sibling:      "empty",
			allowMissing: true,
			wantCode:     1,
			wantStderr:   []string{"coverage ratchet failed:", "web unticketed=1 above ratchet maxUnticketed=0"},
			absent:       []string{"missing sibling checkout"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := setup(t, tt.sibling)
			var stdout, stderr bytes.Buffer
			code := run(runOptions{ratchetPath: path, allowMissing: tt.allowMissing}, &stdout, &stderr)
			if code != tt.wantCode {
				t.Fatalf("run() code = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, tt.wantCode, stdout.String(), stderr.String())
			}
			for _, want := range tt.wantStdout {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("stdout missing %q:\n%s", want, stdout.String())
				}
			}
			for _, want := range tt.wantStderr {
				if !strings.Contains(stderr.String(), want) {
					t.Errorf("stderr missing %q:\n%s", want, stderr.String())
				}
			}
			for _, absent := range tt.absent {
				if strings.Contains(stdout.String()+stderr.String(), absent) {
					t.Errorf("output unexpectedly contains %q:\nstdout:\n%s\nstderr:\n%s", absent, stdout.String(), stderr.String())
				}
			}
		})
	}

	t.Run("the waiver needs -ratchet", func(t *testing.T) {
		setup(t, "")
		var stdout, stderr bytes.Buffer
		if code := run(runOptions{allowMissing: true}, &stdout, &stderr); code != 2 {
			t.Fatalf("run() code = %d, want 2; stderr:\n%s", code, stderr.String())
		}
		if want := "-allow-missing-repos only applies to -ratchet"; !strings.Contains(stderr.String(), want) {
			t.Fatalf("stderr lacks %q:\n%s", want, stderr.String())
		}
	})
}

// A legacy root that a present root replaces (beamfall-apple, once
// beamfall-apple-mobile-tv holds the iPhone, iPad and tvOS apps) is not a
// missing sibling for the targets the replacement covers (CORE-4787).
func TestMissingSiblingRootsSkipsReplacedLegacyRoot(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.MkdirAll("mobile-tv", 0o750); err != nil {
		t.Fatal(err)
	}
	jobs := []scanJob{
		{dir: "legacy", targets: []string{"tvos", "iphone", "macos"}},
		{dir: "mobile-tv", targets: []string{"tvos", "iphone"}, requiredUnless: "legacy/Apps/Mobile"},
		{dir: "ui", targets: []string{"tvos", "iphone", "macos"}, creditOnly: true},
	}
	assessable := map[string]bool{"tvos": true, "iphone": true, "macos": true}
	got := missingSiblingRoots(jobs, assessable)
	if len(got["tvos"]) != 0 || len(got["iphone"]) != 0 {
		t.Fatalf("replaced legacy root listed for mobile targets: %v", got)
	}
	if want := []string{"legacy"}; !reflect.DeepEqual(got["macos"], want) {
		t.Fatalf("macos missing roots = %v, want %v", got["macos"], want)
	}
	if err := os.Remove("mobile-tv"); err != nil {
		t.Fatal(err)
	}
	if got := missingSiblingRoots(jobs, assessable); !reflect.DeepEqual(got["tvos"], []string{"legacy", "mobile-tv"}) {
		t.Fatalf("with the replacement absent, tvos missing roots = %v", got["tvos"])
	}
}

func TestRegistryMetadataKeySyntaxAndCRLF(t *testing.T) {
	withScanJobs(t, decisionScanJobs)
	for _, key := range []string{"targets", "fullParity", "id"} {
		for _, quote := range []string{"'", `"`} {
			registry := strings.Replace(decisionRegistry, key+":", quote+key+quote+":", 1)
			if _, _, err := parseRegistry(writeRegistry(t, registry)); err == nil {
				t.Errorf("accepted quoted %s key", key)
			}
		}
	}
	registry := strings.ReplaceAll(decisionRegistry, "\n", "\r\n")
	_, parity, features, err := parseRegistryWithMeta(writeRegistry(t, registry))
	if err != nil || len(parity) != 1 || parity[0] != "androidtv" || features[0].id != "watch-party" {
		t.Fatalf("CRLF metadata: %v, %v", parity, err)
	}
}

func TestMalformedRegistryDeclarations(t *testing.T) {
	withScanJobs(t, decisionScanJobs)
	for _, bad := range []string{"fullParity: [web,,androidtv]", "fullParity: [androidtv]junk", "fullParity : [web]", "targets: [web]", "  - id: bad id"} {
		registry := strings.Replace(decisionRegistry, "fullParity: [androidtv]", bad, 1)
		if _, _, err := parseRegistry(writeRegistry(t, registry)); err == nil {
			t.Errorf("incorrectly accepted %q", bad)
		}
	}
}

func TestRegistryEscapedOwnerAndMetadata(t *testing.T) {
	withScanJobs(t, decisionScanJobs)
	for quoted, want := range map[string]string{
		`"Use \"desk\" #2 (owner 2026-11-18)"`: `Use "desk" #2 (owner 2026-11-18)`,
		`'Use ''desk'' #2 (owner 2026-11-18)'`: `Use 'desk' #2 (owner 2026-11-18)`,
	} {
		registry := strings.Replace(decisionRegistry, "Remote-only input: joins by phone handoff. (owner 2026-11-18)", quoted+" # note", 1)
		_, features, err := parseRegistry(writeRegistry(t, registry))
		if err != nil {
			t.Fatal(err)
		}
		if got := features[0].unsupported["androidtv"]; got != want {
			t.Errorf("lost owner: %q", got)
		}
	}
	registry := strings.NewReplacer("ipad, androidtv]", "ipad, androidtv] # targets", "id: watch-party", "id: watch-party # id").Replace(decisionRegistry)
	_, features, err := parseRegistry(writeRegistry(t, registry))
	if err != nil || features[0].id != "watch-party" {
		t.Fatalf("metadata: %+v, %v", features, err)
	}
}

// TestFeatureMatrixSummaryStripsInlineComments: the exported summary drops a
// trailing YAML comment before decoding, and keeps an embedded hash, escapes
// and doubled apostrophes (CORE-482).
func TestFeatureMatrixSummaryStripsInlineComments(t *testing.T) {
	for raw, want := range map[string]string{
		`Plain summary. # note`:      `Plain summary.`,
		`Issue#5 stays # note`:       `Issue#5 stays`,
		`"Say \"hi\" #2" # note`:     `Say "hi" #2`,
		`'It''s #2' # note`:          `It's #2`,
		`"Tab\tsplit # kept" # note`: "Tab\tsplit # kept",
		`'Quoted # kept'`:            `Quoted # kept`,
		`Unquoted without comment`:   `Unquoted without comment`,
	} {
		matrix := buildFeatureMatrix([]string{"server"}, nil, []feature{{id: "x", summary: raw}}, nil, nil, nil)
		if got := matrix.Features[0].Summary; got != want {
			t.Errorf("summary %q = %q, want %q", raw, got, want)
		}
	}
}
