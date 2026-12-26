package conformance

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/graph"
)

// allowlistedActions maps a mutation field name to the reason it is genuinely
// tested but cannot be detected by the GraphQL-body scan below (e.g. the
// mutation body is assembled by a helper from a variable, so the field name
// never appears as a literal next to the word "mutation"). Add an entry ONLY
// after confirming a real behavior test exists; the stale-allowlist check
// fails the build if an entry stops being necessary.
//
// Currently empty: every mutation in graph.MutationFields() is invoked with a
// literal GraphQL mutation body in internal/graph/*_test.go.
var allowlistedActions = map[string]string{}

// TestEveryActionHasBehaviorTest is the action-completeness gate (ADR-0040 /
// the server-action-conformance plan): every state-changing GraphQL field
// reported by graph.MutationFields() must have at least one behavior test that
// invokes it through a GraphQL mutation. It scans internal/graph/*_test.go for
// a mutation invocation of each field.
//
// Detection is deliberately tolerant — for this bootstrap a false PASS (a
// mutation we count as tested when the test is weak) is preferable to a false
// FAIL (blocking the build over a body the scanner can't parse). A field is
// "tested" when its name appears as a whole GraphQL identifier inside a
// mutation document: either on a line that also contains the keyword
// "mutation", or within a few lines after a line that opens a mutation. The
// allowlist covers anything genuinely tested only via a helper-built body.
func TestEveryActionHasBehaviorTest(t *testing.T) {
	root := repoRoot(t)
	testDir := filepath.Join(root, "internal", "graph")

	entries, err := os.ReadDir(testDir)
	if err != nil {
		t.Fatalf("read %s: %v", testDir, err)
	}
	var blob strings.Builder
	scanned := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(testDir, e.Name())) // #nosec G304 -- path is a repository testdata or source path built by the test, not external input
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		blob.Write(data)
		blob.WriteByte('\n')
		scanned++
	}
	if scanned == 0 {
		t.Fatal("no internal/graph/*_test.go files found to scan for mutation coverage")
	}

	mutations := graph.MutationFields()
	detected := mutationIdentifiers(blob.String())

	var undetected []string
	for _, field := range mutations {
		if detected[field] {
			continue
		}
		if _, ok := allowlistedActions[field]; ok {
			continue
		}
		undetected = append(undetected, field)
	}
	sort.Strings(undetected)
	if len(undetected) > 0 {
		t.Errorf("%d mutation(s) in graph.MutationFields() have no detected behavior test in internal/graph/*_test.go (add a test, or allowlist with a reason): %v",
			len(undetected), undetected)
	}

	// Stale-allowlist check: an allowlist entry that the scanner DID detect, or
	// that names a field no longer in MutationFields(), is dead and must be
	// removed so the allowlist never silently hides a real gap.
	mutationSet := make(map[string]bool, len(mutations))
	for _, m := range mutations {
		mutationSet[m] = true
	}
	for field := range allowlistedActions {
		if !mutationSet[field] {
			t.Errorf("allowlistedActions has %q which is not in graph.MutationFields(); remove the stale entry", field)
			continue
		}
		if detected[field] {
			t.Errorf("allowlistedActions has %q but the scan DID detect a test for it; remove the unnecessary allowlist entry", field)
		}
	}
}

// mutationIdentifiers indexes the candidate lines once for all registry fields.
// Match whole identifiers with the same case folding as the original (?i) scan.
func mutationIdentifiers(source string) map[string]bool {
	identifier := regexp.MustCompile(`(?i)[a-z0-9_]+`)
	detected := make(map[string]bool)
	remaining := 0
	for line := range strings.SplitSeq(source, "\n") {
		if strings.Contains(strings.ToLower(line), "mutation") {
			remaining = 6 // The opening line and the next five.
		}
		if remaining == 0 {
			continue
		}
		remaining--
		for _, name := range identifier.FindAllString(line, -1) {
			// Fold long s and Kelvin sign to the same ASCII keys as (?i).
			detected[strings.ToLower(strings.ToUpper(name))] = true
		}
	}
	return detected
}
