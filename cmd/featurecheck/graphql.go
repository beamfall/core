package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// The surface ledger's "server feature with no row" direction (ADR-0237,
// CORE-2611): every GraphQL field in the committed schema manifest is claimed
// by a feature's `graphql:` list or sits on the dated internal-field list.
const (
	schemaManifestPath = "internal/conformance/testdata/schema-manifest.json"
	internalFieldsPath = "testing/graphql-internal-fields.json"
)

var internalDateRE = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)

// internalField is a GraphQL field that is deliberately not a surface feature.
type internalField struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
	Date   string `json:"date"`
}

// ledgerPaths names the inputs of the GraphQL ledger check.
type ledgerPaths struct {
	manifest string
	internal string
}

var defaultLedgerPaths = ledgerPaths{manifest: schemaManifestPath, internal: internalFieldsPath}

// checkGraphQLLedger returns the failures of the GraphQL field ledger and
// writes the unmapped count to stdout. Field names compare case-insensitively
// because the manifest lowercases them.
func checkGraphQLLedger(paths ledgerPaths, features []feature, maxUnmapped int, stdout io.Writer) []string {
	if maxUnmapped < 0 {
		return []string{fmt.Sprintf("maxUnmappedFields=%d must not be negative", maxUnmapped)}
	}
	manifest, err := readManifestFields(paths.manifest)
	if err != nil {
		return []string{err.Error()}
	}
	internal, err := readInternalFields(paths.internal)
	if err != nil {
		return []string{err.Error()}
	}
	var failures []string
	allowed := map[string]bool{}
	for _, entry := range internal {
		name := strings.ToLower(entry.Field)
		switch {
		case entry.Field == "" || entry.Reason == "" || !internalDateRE.MatchString(entry.Date):
			failures = append(failures, fmt.Sprintf("internal GraphQL field %q needs a field, a reason and a YYYY-MM-DD date", entry.Field))
		case !manifest[name]:
			failures = append(failures, fmt.Sprintf("internal GraphQL field %q is not in the schema manifest", entry.Field))
		case allowed[name]:
			failures = append(failures, fmt.Sprintf("internal GraphQL field %q is listed twice", entry.Field))
		}
		allowed[name] = true
	}
	owner := map[string]string{}
	for _, f := range features {
		for _, field := range f.graphql {
			name := strings.ToLower(field)
			switch {
			case !manifest[name]:
				failures = append(failures, fmt.Sprintf("feature %q names unknown GraphQL field %q", f.id, field))
			case allowed[name]:
				failures = append(failures, fmt.Sprintf("GraphQL field %q is on the internal list and claimed by feature %q", field, f.id))
			case owner[name] != "" && owner[name] != f.id:
				failures = append(failures, fmt.Sprintf("GraphQL field %q is claimed by features %q and %q", field, owner[name], f.id))
			}
			owner[name] = f.id
		}
	}
	var unmapped []string
	for name := range manifest {
		if owner[name] == "" && !allowed[name] {
			unmapped = append(unmapped, name)
		}
	}
	sort.Strings(unmapped)
	if len(unmapped) > maxUnmapped {
		shown := unmapped
		if len(shown) > 20 {
			shown = shown[:20]
		}
		failures = append(failures, fmt.Sprintf("%d GraphQL field(s) have no feature row and are not internal, above ratchet maxUnmappedFields=%d (first %d: %s); add the field to a feature's graphql list or to %s",
			len(unmapped), maxUnmapped, len(shown), strings.Join(shown, ", "), internalFieldsPath))
	} else {
		fmt.Fprintf(stdout, "RATCHET ok graphql: unmapped=%d maxUnmappedFields=%d\n", len(unmapped), maxUnmapped)
	}
	return failures
}

func readManifestFields(path string) (map[string]bool, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("reading schema manifest: %w", err)
	}
	var rows []struct {
		Field string `json:"field"`
	}
	if err := json.Unmarshal(data, &rows); err != nil {
		return nil, fmt.Errorf("parsing schema manifest: %w", err)
	}
	fields := make(map[string]bool, len(rows))
	for _, row := range rows {
		fields[strings.ToLower(row.Field)] = true
	}
	if len(fields) == 0 {
		return nil, fmt.Errorf("schema manifest %s lists no fields", path)
	}
	return fields, nil
}

func readInternalFields(path string) ([]internalField, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("reading internal GraphQL field list: %w", err)
	}
	var entries []internalField
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("parsing internal GraphQL field list: %w", err)
	}
	return entries, nil
}
