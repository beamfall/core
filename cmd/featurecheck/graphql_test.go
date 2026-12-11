package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeLedgerInputs(t *testing.T, manifest, internal string) ledgerPaths {
	t.Helper()
	dir := t.TempDir()
	paths := ledgerPaths{manifest: filepath.Join(dir, "manifest.json"), internal: filepath.Join(dir, "internal.json")}
	if err := os.WriteFile(paths.manifest, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.internal, []byte(internal), 0o600); err != nil {
		t.Fatal(err)
	}
	return paths
}

const ledgerManifest = `[{"field":"reveal"},{"field":"relock"},{"field":"healthprobe"},{"field":"newthing"}]`

func TestGraphQLLedger(t *testing.T) {
	internal := `[{"field":"healthProbe","reason":"liveness probe, not a product feature","date":"2026-12-11"}]`
	features := []feature{
		{id: "reveal-unlock", graphql: []string{"reveal"}},
		{id: "relock", graphql: []string{"Relock"}},
	}
	cases := []struct {
		name     string
		features []feature
		internal string
		max      int
		want     string // substring of the only failure; "" means none
	}{
		{"mapped and allowlisted leave one unmapped within the ceiling", features, internal, 1, ""},
		{"an unmapped field above the ceiling fails", features, internal, 0, "1 GraphQL field(s) have no feature row"},
		{"unknown field", append([]feature{{id: "ghost", graphql: []string{"nosuchfield"}}}, features...), internal, 1, `feature "ghost" names unknown GraphQL field`},
		{"claimed twice", append([]feature{{id: "dup", graphql: []string{"reveal"}}}, features...), internal, 1, "claimed by features"},
		{"allowlisted and claimed", append([]feature{{id: "dup", graphql: []string{"healthprobe"}}}, features...), internal, 1, "internal list and claimed"},
		{"allowlist entry without a reason", features, `[{"field":"healthprobe","reason":"","date":"2026-12-11"}]`, 2, "needs a field, a reason"},
		{"allowlist entry without a date", features, `[{"field":"healthprobe","reason":"x","date":"soon"}]`, 2, "needs a field, a reason"},
		{"allowlist entry for an unknown field", features, `[{"field":"gone","reason":"x","date":"2026-12-11"}]`, 2, "not in the schema manifest"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			paths := writeLedgerInputs(t, ledgerManifest, tc.internal)
			var out bytes.Buffer
			failures := checkGraphQLLedger(paths, tc.features, tc.max, &out)
			if tc.want == "" {
				if len(failures) != 0 {
					t.Fatalf("unexpected failures: %v", failures)
				}
				return
			}
			if len(failures) != 1 || !strings.Contains(failures[0], tc.want) {
				t.Fatalf("failures = %v, want one containing %q", failures, tc.want)
			}
		})
	}
}

func TestParseRegistryReadsGraphQLFields(t *testing.T) {
	withScanJobs(t, []scanJob{{dir: "server", ext: "_test.go", targets: []string{"server"}}})
	registry := func(extra string) string {
		return "schemaVersion: 1\ntargets: [server]\nfeatures:\n  - id: reveal-unlock\n    area: reveal\n    summary: PIN reveal.\n    adr: [\"0004\"]\n    applies: [server]\n    status: shipped\n" + extra
	}
	_, features, err := parseRegistry(writeRegistry(t, registry("    graphql: [reveal, relock]  # note\n")))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(features[0].graphql, ","); got != "reveal,relock" {
		t.Fatalf("graphql = %q", got)
	}
	for _, bad := range []string{"    graphql: reveal\n", "    graphql: [reveal, reveal]\n"} {
		if _, _, err := parseRegistry(writeRegistry(t, registry(bad))); err == nil {
			t.Fatalf("parseRegistry accepted %q", bad)
		}
	}
}
