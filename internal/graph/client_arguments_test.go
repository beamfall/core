//go:build !beamfall_appstore

package graph

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/vektah/gqlparser/v2/ast"
)

// This snapshot records explicit argument names in the embedded web app and
// MCP's built-in documents, plus Apple and Android at origin/main. It covers
// the names in bundled operation strings, including argument lists found in
// interpolated documents. Feature probes for unavailable Core fields are
// outside the declared operation surface.
//
// Apple: e4d5e5ab8e48eb6472f027980041de6497ab1446
// Apple UI: 3f11183d79549dcbe6a08d8cd9f441af9fcbac87
// Android: eb201185854f83c8a355bd58ea7ae4aa9ae9ad72
// Android UI: 63eb21e45395bd40d250473c6c362f60946d0e64
func TestShippedClientGraphQLArguments(t *testing.T) {
	data, err := os.ReadFile("testdata/client-graphql-arguments.json")
	if err != nil {
		t.Fatal(err)
	}
	var clients map[string]map[string][]string
	if err := json.Unmarshal(data, &clients); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"web", "apple", "android", "mcp"} {
		t.Run(name, func(t *testing.T) {
			if len(clients[name]) == 0 {
				t.Fatal("missing client argument snapshot")
			}
			for field, args := range clients[name] {
				selection := &ast.Field{Name: field}
				for _, arg := range args {
					selection.Arguments = append(selection.Arguments, &ast.Argument{Name: arg})
				}
				if _, err := validateRootSelection(selection); err != nil {
					t.Error(err)
				}
			}
		})
	}
}
