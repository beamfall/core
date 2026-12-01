//go:build !beamfall_appstore

// The web app is checked against the full surface; the App Store build
// suppresses fields the web console still names.

package graph

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/graphquery"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

var (
	webDocumentLiteral = regexp.MustCompile("(?s)\"((?:query|mutation)[ ({][^\"\\n]*)\"|`\\s*((?:query|mutation)[ ({][^`]*)`")
	webConstLiteral    = regexp.MustCompile("(?s)const\\s+([A-Z][A-Z0-9_]*)\\s*=\\s*(?:\"([^\"\\n]*)\"|`([^`]*)`)")
	webInterpolation   = regexp.MustCompile(`\$\{\s*([A-Z][A-Z0-9_]*)\s*\}`)
)

// webUnservedFields are top-level fields the web source names that core does
// not serve, each with its owner ticket. The dispatcher already refuses them
// as unknown; they stay listed so a new one fails here.
var webUnservedFields = map[string]string{
	"enqueueconvertjob": "CORE-3810",
}

// TestWebClientDocumentsUseOnlyDeclaredShape is the CORE-2878 client proof
// for the web app: every GraphQL document the shipped web source spells out
// names only declared arguments, input-object fields and nested fields, so
// the strict dispatcher refuses none of them. Documents that interpolate a
// value the file does not define as a constant are built at runtime and are
// counted, not checked.
func TestWebClientDocumentsUseOnlyDeclaredShape(t *testing.T) {
	root, err := os.OpenRoot(filepath.Join("..", "web", "app", "src"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	sources := root.FS()
	checked, dynamic := 0, 0
	err = fs.WalkDir(sources, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		name := entry.Name()
		typescript := strings.HasSuffix(name, ".ts") || strings.HasSuffix(name, ".tsx")
		if !typescript || strings.Contains(name, ".test.") || strings.Contains(name, ".spec.") {
			return nil
		}
		source, err := fs.ReadFile(sources, path)
		if err != nil {
			return err
		}
		constants := map[string]string{}
		for _, match := range webConstLiteral.FindAllStringSubmatch(string(source), -1) {
			constants[match[1]] = match[2] + match[3]
		}
		text := string(source)
		for _, index := range webDocumentLiteral.FindAllStringSubmatchIndex(text, -1) {
			if inComment(text, index[0]) {
				continue
			}
			document, ok := resolveWebInterpolations(submatch(text, index, 1)+submatch(text, index, 2), constants, 0)
			if !ok || concatenated(text, index[0], index[1]) {
				dynamic++
				continue
			}
			checked++
			if err := checkWebDocument(document); err != nil {
				t.Errorf("%s: %v\n%s", path, err, document)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 300 {
		t.Fatalf("checked %d web documents (%d dynamic); the extractor no longer finds the web corpus", checked, dynamic)
	}
	t.Logf("checked %d web documents, %d built at runtime", checked, dynamic)
}

func submatch(text string, index []int, group int) string {
	if index[2*group] < 0 {
		return ""
	}
	return text[index[2*group]:index[2*group+1]]
}

// inComment reports a match that starts on a comment line, where prose such
// as "the `profiles` query excludes ..." can look like a document.
func inComment(text string, start int) bool {
	line := strings.TrimSpace(text[strings.LastIndex(text[:start], "\n")+1 : start])
	return strings.HasPrefix(line, "*") || strings.HasPrefix(line, "/*") || strings.Contains(line, "//")
}

// concatenated reports a literal joined to another expression with "+": the
// document is assembled at runtime.
func concatenated(text string, start, end int) bool {
	before := strings.TrimRight(text[:start], " \t\r\n")
	after := strings.TrimLeft(text[end:], " \t\r\n")
	return strings.HasSuffix(before, "+") || strings.HasPrefix(after, "+")
}

func resolveWebInterpolations(document string, constants map[string]string, depth int) (string, bool) {
	if !strings.Contains(document, "${") {
		return document, true
	}
	if depth > 4 {
		return "", false
	}
	resolved := true
	document = webInterpolation.ReplaceAllStringFunc(document, func(reference string) string {
		value, ok := constants[webInterpolation.FindStringSubmatch(reference)[1]]
		if !ok {
			resolved = false
		}
		return value
	})
	if !resolved {
		return "", false
	}
	return resolveWebInterpolations(document, constants, depth+1)
}

func checkWebDocument(document string) error {
	parsed, err := parser.ParseQuery(&ast.Source{Input: document})
	if err != nil {
		return err
	}
	for _, operation := range parsed.Operations {
		for _, field := range flattenWebFields(operation.SelectionSet, parsed.Fragments, nil) {
			canonical := strings.ToLower(field.Name)
			if field.Name == "__typename" {
				continue
			}
			if _, unserved := webUnservedFields[canonical]; unserved {
				continue
			}
			if _, known := fieldHandlerRegistry[canonical]; !known {
				return clientError("unknown top-level field(s): " + field.Name)
			}
			arguments := map[string]any{}
			for _, argument := range field.Arguments {
				value, _ := argument.Value.Value(nil)
				arguments[argument.Name] = value
			}
			occurrence := graphquery.Occurrence{Name: field.Name, Canonical: canonical, Arguments: arguments, Selections: webSelections(field.SelectionSet, parsed.Fragments, nil)}
			if err := validateDeclaredOccurrence(occurrence, field.Name); err != nil {
				return err
			}
		}
	}
	return nil
}

func flattenWebFields(selections ast.SelectionSet, fragments ast.FragmentDefinitionList, visiting map[string]bool) []*ast.Field {
	var out []*ast.Field
	for _, selection := range selections {
		switch selection := selection.(type) {
		case *ast.Field:
			out = append(out, selection)
		case *ast.InlineFragment:
			out = append(out, flattenWebFields(selection.SelectionSet, fragments, visiting)...)
		case *ast.FragmentSpread:
			if fragment := fragments.ForName(selection.Name); fragment != nil && !visiting[selection.Name] {
				out = append(out, flattenWebFields(fragment.SelectionSet, fragments, withVisit(visiting, selection.Name))...)
			}
		}
	}
	return out
}

func webSelections(selections ast.SelectionSet, fragments ast.FragmentDefinitionList, visiting map[string]bool) []graphquery.Selection {
	var out []graphquery.Selection
	for _, field := range flattenWebFields(selections, fragments, visiting) {
		out = append(out, graphquery.Selection{Name: field.Name, Children: webSelections(field.SelectionSet, fragments, visiting)})
	}
	return out
}

func withVisit(visiting map[string]bool, name string) map[string]bool {
	next := map[string]bool{name: true}
	for key := range visiting {
		next[key] = true
	}
	return next
}
