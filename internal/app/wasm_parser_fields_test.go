package app

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/beamfall/core/internal/plugin/wasmrt"
	sdk "github.com/beamfall/plugin-sdk"
)

type parserGuest struct{ t *testing.T }

func (g parserGuest) Invoke(_ context.Context, id sdk.ID, op, _ string, payload, out any) error {
	req := payload.(wasmrt.ParseFilenameRequest)
	if id != "demo" || op != wasmrt.OpParseFilename || req.Context.FamilyScope != "scope" || req.Context.DirectoryMediaFileCount != sdk.DirectoryMediaFileCountSingle {
		g.t.Fatalf("unexpected parser request: %+v", req)
	}
	return json.Unmarshal([]byte(`{"matched":true,"parsed":{"Title":"Item"},"mediaFields":[{"name":"label","text":"one"}],"typedMediaFields":[{"name":"date","date":"2026-01-01T00:00:00Z"}]}`), out)
}

func TestWASMParserCarriesContextAndFields(t *testing.T) {
	p := wasmScanParser{host: parserGuest{t}, pluginID: "demo"}
	parsed, matched, fields, err := p.ParseWithFields(t.Context(), "item", sdk.ParseProbe{}, sdk.ParseContext{FamilyScope: "scope", DirectoryMediaFileCount: sdk.DirectoryMediaFileCountSingle})
	if err != nil || !matched || parsed.Title != "Item" || len(fields) != 2 || fields[0].Date.Year() != 2026 || fields[1].Text != "one" {
		t.Fatalf("guest parse: %+v %v %+v %v", parsed, matched, fields, err)
	}
}
