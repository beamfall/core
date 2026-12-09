package playerspec

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/beamfall/core/internal/store"
)

var updateContract = flag.Bool("update", false, "rewrite contracts/player-spec/v1/schema.json and presets.json from core")

const contractDir = "../../contracts/player-spec/v1"

// TestContractSchemaIsGeneratedFromCore pins schema.json to the closed
// vocabularies and bounds the validator enforces.
func TestContractSchemaIsGeneratedFromCore(t *testing.T) {
	want := schemaDocument(t)
	compareOrUpdate(t, filepath.Join(contractDir, "schema.json"), want)
}

// TestContractPresetsAreTheEmbeddedPresets requires the published presets to
// be byte-identical to the presets core resolves with.
func TestContractPresetsAreTheEmbeddedPresets(t *testing.T) {
	compareOrUpdate(t, filepath.Join(contractDir, "presets.json"), PresetsJSON())
}

// TestPresetsAreValidDeclaredSpecs runs every preset through the plugin
// validator, so the host's own presets obey the rules plugins do.
func TestPresetsAreValidDeclaredSpecs(t *testing.T) {
	for _, name := range presetNames {
		layer, ok := presetMap(name)
		if !ok {
			t.Fatalf("preset %s missing", name)
		}
		layer["schemaVersion"] = SchemaVersion
		layer["id"] = name
		if quality, ok := layer["playbackOptions"].(map[string]any)["quality"].(map[string]any); ok && quality["offered"] == true {
			t.Fatalf("preset %s offers quality unconditionally", name)
		}
		raw, err := json.Marshal(layer)
		if err != nil {
			t.Fatal(err)
		}
		if _, diags, ok := ValidateSpec(raw, Context{}); !ok {
			t.Fatalf("preset %s is not a valid declared spec: %+v", name, diags)
		}
	}
}

func TestSegmentKindsMatchStore(t *testing.T) {
	if !slices.Equal(segmentKinds, store.SegmentKinds) {
		t.Fatalf("player spec marker kinds %v drifted from store.SegmentKinds %v", segmentKinds, store.SegmentKinds)
	}
}

// TestOverrideBoundsMatchStore pins the bounds and preset names the store
// validates Profile and Library overrides against (CORE-3876).
func TestOverrideBoundsMatchStore(t *testing.T) {
	if !slices.Equal(presetNames, store.PlayerSpecPresets) {
		t.Fatalf("presets %v drifted from store.PlayerSpecPresets %v", presetNames, store.PlayerSpecPresets)
	}
	if minSkip != store.PlayerSpecMinSkipSeconds || maxSkip != store.PlayerSpecMaxSkipSeconds ||
		minSpeedDefault != store.PlayerSpecMinSpeedDefault || maxSpeedDefault != store.PlayerSpecMaxSpeedDefault {
		t.Fatal("§3.3 bounds drifted from the store's override bounds")
	}
}

func TestCapabilityIDsAreClosedAndSorted(t *testing.T) {
	ids := CapabilityIDs()
	if !slices.IsSorted(ids) || len(slices.Compact(slices.Clone(ids))) != len(ids) {
		t.Fatalf("capability IDs not sorted and unique: %v", ids)
	}
	for _, control := range GuaranteedControls() {
		if slices.Contains(ids, "playerspec-control-"+control) {
			t.Fatalf("guaranteed control %s became a capability", control)
		}
	}
	for _, tab := range GuaranteedTabs() {
		if slices.Contains(ids, "playerspec-tab-"+tab) {
			t.Fatalf("guaranteed tab %s became a capability", tab)
		}
	}
	for _, id := range ids {
		if bytes.HasSuffix([]byte(id), []byte("-"+None)) {
			t.Fatalf("none value became capability %s", id)
		}
	}
}

func compareOrUpdate(t *testing.T, path string, want []byte) {
	t.Helper()
	if *updateContract {
		if err := os.WriteFile(path, want, 0o644); err != nil { // #nosec G306 -- a committed contract file must stay world-readable
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(path) // #nosec G304 -- path is the fixed contract directory joined with a literal name
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s drifted from core; run go test ./internal/playerspec -run Contract -update and review the diff", path)
	}
}

func enum(values []string) map[string]any {
	return map[string]any{"type": "string", "enum": values}
}

func list(item any, maxItems int) map[string]any {
	out := map[string]any{"type": "array", "items": item, "uniqueItems": true}
	if maxItems > 0 {
		out["maxItems"] = maxItems
	}
	return out
}

func object(props map[string]any, required ...string) map[string]any {
	out := map[string]any{"type": "object", "additionalProperties": false, "properties": props}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

func intRange(lo, hi int) map[string]any {
	return map[string]any{"type": "integer", "minimum": lo, "maximum": hi}
}

func offered() map[string]any {
	return object(map[string]any{"offered": map[string]any{"type": "boolean"}})
}

func schemaDocument(t *testing.T) []byte {
	t.Helper()
	moreItem := map[string]any{"type": "string", "anyOf": []any{
		enum(hostMoreActions),
		map[string]any{"pattern": "^action:[a-z0-9]+(-[a-z0-9]+)*$"},
	}}
	markerProps := map[string]any{}
	for _, kind := range segmentKinds {
		markerProps[kind] = enum(markerBehaviours)
	}
	doc := map[string]any{
		"$schema":              "https://json-schema.org/draft/2020-12/schema",
		"$id":                  "https://beamfall.dev/contracts/player-spec/v1/schema.json",
		"title":                "Beamfall plugin-declared Player Spec v1 (declared form)",
		"description":          "Generated from internal/playerspec. Structural rules only: the cross-field rules (one home per concept, speed steps include 1, play-pause fits in primary, navigation, Actions, appliesTo selectors, requiredCapabilities used) are enforced by the core validator and pinned by vectors-resolution.json.",
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"schemaVersion", "id"},
		"properties": map[string]any{
			"schemaVersion": map[string]any{"type": "integer", "minimum": 1, "description": "A value newer than the reader's is ignored with a warning."},
			"id":            map[string]any{"type": "string", "pattern": idPattern.String()},
			"appliesTo": object(map[string]any{
				"entityKinds":  list(map[string]any{"type": "string"}, 0),
				"mediaClasses": list(map[string]any{"type": "string"}, 0),
			}),
			"extends":              enum(presetNames),
			"requiredCapabilities": list(enum(CapabilityIDs()), 0),
			"stage":                enum(stages),
			"audioStage": object(map[string]any{
				"artworkSlot":  enum(artworkSlots()),
				"subtitleLine": enum(subtitleLines),
			}),
			"transport": object(map[string]any{
				"primary":   list(enum(controls), maxPrimary),
				"secondary": list(enum(controls), maxSecondary),
			}),
			"skip": object(map[string]any{
				"back":    intRange(minSkip, maxSkip),
				"forward": intRange(minSkip, maxSkip),
			}),
			"inputs": object(map[string]any{
				"horizontal":   enum(horizontalValues),
				"nextPrevious": enum(nextPreviousValues),
				"vertical":     enum(verticalValues),
				"systemSkip":   enum(systemSkipValues),
			}),
			"sheet": object(map[string]any{
				"tabs": map[string]any{"type": "array", "maxItems": maxTabs, "items": object(map[string]any{
					"tab":  enum(tabs),
					"when": enum(whens),
				}, "tab")},
			}),
			"playbackOptions": object(map[string]any{
				OptionSpeed: object(map[string]any{
					"offered": map[string]any{"type": "boolean"},
					"steps": map[string]any{"type": "array", "minItems": 1, "maxItems": maxSpeedSteps, "uniqueItems": true,
						"contains": map[string]any{"const": 1},
						"items":    map[string]any{"type": "number", "minimum": minSpeedStep, "maximum": maxSpeedStep}},
					"default":  map[string]any{"type": "number", "minimum": minSpeedDefault, "maximum": maxSpeedDefault},
					"remember": enum(speedRemember),
				}),
				OptionSleepTimer: object(map[string]any{
					"offered":        map[string]any{"type": "boolean"},
					"presetsMinutes": list(intRange(minSleepMinutes, maxSleepMins), maxSleepPresets),
					"endOfItem":      map[string]any{"type": "boolean"},
					"endOfChapter":   map[string]any{"type": "boolean"},
				}),
				OptionTrimSilence: offered(),
				OptionKeyTempo:    offered(),
				OptionQuality:     object(map[string]any{"offered": map[string]any{"enum": []any{"when-video", false}}}),
				OptionVersion:     object(map[string]any{"offered": map[string]any{"enum": []any{"when-multiple", false}}}),
			}),
			"queue": object(map[string]any{
				"upNext":           enum(upNextValues),
				"autoplayNext":     map[string]any{"type": "boolean"},
				"postPlay":         enum(postPlayValues),
				"countdownSeconds": intRange(minCountdown, maxCountdown),
			}),
			"markers": object(markerProps),
			"more":    list(moreItem, maxMore),
		},
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
