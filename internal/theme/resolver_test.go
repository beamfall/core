package theme

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// vectorFile locates the design system's golden vectors. They stay in the
// private design-system repo (spec §11), so the test reads a sibling checkout
// and skips when there is none, like tools/gate/design-token-drift.mjs.
func vectorFile(t *testing.T) string {
	t.Helper()
	dir := os.Getenv("BEAMFALL_DESIGN_SYSTEM_DIR")
	if dir == "" {
		dir = filepath.Join("..", "..", "..", "beamfall-design-system")
	}
	path := filepath.Join(dir, "tokens", "theme", "vectors.json")
	if _, err := os.Stat(path); err != nil { // #nosec G703 -- test-only path the operator points at the design-system checkout
		t.Skipf("theme golden vectors not found at %s; set BEAMFALL_DESIGN_SYSTEM_DIR", path)
	}
	return path
}

type goldenFile struct {
	SchemaVersion int                          `json:"schema_version"`
	TokenRelease  string                       `json:"token_release"`
	Roles         []string                     `json:"roles"`
	Base          map[string]map[string]string `json:"base"`
	Vectors       []struct {
		ID      string                     `json:"id"`
		Layers  []any                      `json:"layers"`
		Options map[string]json.RawMessage `json:"options"`
		Expect  map[string]json.RawMessage `json:"expect"`
	} `json:"vectors"`
}

func decodeOptions(t *testing.T, raw map[string]json.RawMessage) Options {
	t.Helper()
	var opts Options
	for key, value := range raw {
		var err error
		switch key {
		case "highContrast":
			err = json.Unmarshal(value, &opts.HighContrast)
		case "reduceTransparency":
			err = json.Unmarshal(value, &opts.ReduceTransparency)
		case "reduceMotion":
			err = json.Unmarshal(value, &opts.ReduceMotion)
		case "device":
			opts.HasDevice = true
			err = json.Unmarshal(value, &opts.Device)
		default:
			t.Fatalf("unknown vector option %q", key)
		}
		if err != nil {
			t.Fatalf("option %s: %v", key, err)
		}
	}
	return opts
}

func normalize(t *testing.T, v any) any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestResolverGoldenVectors(t *testing.T) {
	raw, err := os.ReadFile(vectorFile(t))
	if err != nil {
		t.Fatal(err)
	}
	var golden goldenFile
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	if golden.SchemaVersion != SchemaVersion || golden.TokenRelease != TokenRelease {
		t.Fatalf("vectors are schema %d release %q; this port is schema %d release %q",
			golden.SchemaVersion, golden.TokenRelease, SchemaVersion, TokenRelease)
	}
	if !reflect.DeepEqual(golden.Roles, Roles) {
		t.Fatalf("roles = %v, vectors list %v", Roles, golden.Roles)
	}
	if !reflect.DeepEqual(golden.Base, basePalettes) {
		t.Fatalf("embedded base palettes differ from the vectors' base")
	}
	if len(golden.Vectors) == 0 {
		t.Fatal("no vectors")
	}
	for _, vector := range golden.Vectors {
		t.Run(vector.ID, func(t *testing.T) {
			result, err := Resolve(vector.Layers, decodeOptions(t, vector.Options))
			if wantErr, ok := vector.Expect["error"]; ok {
				var rej *Rejection
				if !errors.As(err, &rej) {
					t.Fatalf("Resolve() error = %v, want rejection %s", err, wantErr)
				}
				var want Rejection
				if err := json.Unmarshal(wantErr, &want); err != nil {
					t.Fatal(err)
				}
				if *rej != want {
					t.Fatalf("rejection = %+v, want %+v", *rej, want)
				}
				return
			}
			if err != nil {
				t.Fatalf("Resolve() error = %v", err)
			}
			got := normalize(t, result).(map[string]any)
			for key, wantRaw := range vector.Expect {
				var want any
				if err := json.Unmarshal(wantRaw, &want); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got[key], want) {
					gotJSON, _ := json.Marshal(got[key])
					t.Errorf("%s = %s\nwant %s", key, gotJSON, wantRaw)
				}
			}
		})
	}
}

// The tests below need no sibling checkout, so the gate still covers the port
// when the vectors are absent.

func TestResolveBlankIsBase(t *testing.T) {
	result, err := Resolve(nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(result.Dark, basePalettes["dark"]) || !reflect.DeepEqual(result.Light, basePalettes["light"]) {
		t.Fatalf("blank resolution differs from the base")
	}
	if len(result.Repairs) != 0 {
		t.Fatalf("repairs = %v, want none", result.Repairs)
	}
	want := Knobs{"standard", "standard", "standard", "house", "full", "glass", "on"}
	if result.Knobs != want || result.Scales != (Scales{1, 1, 1}) {
		t.Fatalf("knobs = %+v scales = %+v", result.Knobs, result.Scales)
	}
}

func TestResolveRepairsLowContrastAccent(t *testing.T) {
	doc, err := Decode([]byte(`{"schema_version":3,"seeds":{"accent":"#ff7a3d"}}`))
	if err != nil {
		t.Fatal(err)
	}
	result, err := Resolve([]any{doc}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, r := range result.Repairs {
		if r.Scheme == "light" && r.Role == "accent-on-light" && r.Reason == "contrast" {
			found = true
		}
	}
	if !found {
		t.Fatalf("repairs = %+v, want a light accent-on-light contrast repair", result.Repairs)
	}
}

func TestResolveRejections(t *testing.T) {
	cases := []struct {
		doc  string
		want Rejection
	}{
		{`[]`, Rejection{"not-an-object", "", 1}},
		{`{"seeds":{}}`, Rejection{"unsupported-schema-version", "/schema_version", 1}},
		{`{"schema_version":3,"zeta":1,"alpha":1}`, Rejection{"unknown-field", "/alpha", 1}},
		{`{"schema_version":3,"seeds":{"accent":"#ff7a3d80"}}`, Rejection{"invalid-color", "/seeds/accent", 1}},
		{`{"schema_version":3,"color_overrides":{"dark":{"a/b~":"#000000"}}}`, Rejection{"unknown-role", "/color_overrides/dark/a~1b~0", 1}},
		{`{"schema_version":3,"name":"   "}`, Rejection{"invalid-name", "/name", 1}},
		{`{"schema_version":3,"knobs":{"motion":"fast"}}`, Rejection{"invalid-knob", "/knobs/motion", 1}},
		{`{"schema_version":2,"base_theme_ref":"neon"}`, Rejection{"invalid-base-theme", "/base_theme_ref", 1}},
	}
	valid := map[string]any{"schema_version": float64(3)}
	for _, tc := range cases {
		doc, err := Decode([]byte(tc.doc))
		if err != nil {
			t.Fatal(err)
		}
		_, err = Resolve([]any{valid, doc}, Options{})
		var rej *Rejection
		if !errors.As(err, &rej) || *rej != tc.want {
			t.Errorf("%s: error = %v, want %+v", tc.doc, err, tc.want)
		}
	}
	_, err := Resolve(nil, Options{HasDevice: true, Device: map[string]any{"shape": "round"}})
	var rej *Rejection
	if !errors.As(err, &rej) || *rej != (Rejection{"unknown-field", "/device/shape", -1}) {
		t.Errorf("device error = %v", err)
	}
	if err := Validate(map[string]any{"schema_version": float64(3), "name": "Night"}); err != nil {
		t.Errorf("Validate(valid) = %v", err)
	}
}
