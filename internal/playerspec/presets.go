package playerspec

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
)

// presetsJSON is byte-identical to contracts/player-spec/v1/presets.json; the
// conformance suite enforces that.
//
//go:embed presets.json
var presetsJSON []byte

// PresetsJSON returns the embedded presets document.
func PresetsJSON() []byte { return slices.Clone(presetsJSON) }

type presetsDocument struct {
	SchemaVersion  int                       `json:"schemaVersion"`
	PresetsVersion string                    `json:"presetsVersion"`
	Presets        map[string]map[string]any `json:"presets"`
}

var presetDoc = mustLoadPresets()

// PresetsVersion is the pinned presets.json version every ref carries.
var PresetsVersion = presetDoc.PresetsVersion

func mustLoadPresets() presetsDocument {
	var doc presetsDocument
	dec := json.NewDecoder(bytes.NewReader(presetsJSON))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		panic(fmt.Sprintf("playerspec: embedded presets: %v", err))
	}
	for _, name := range presetNames {
		if _, ok := doc.Presets[name]; !ok {
			panic("playerspec: embedded presets: missing " + name)
		}
	}
	if len(doc.Presets) != len(presetNames) {
		panic("playerspec: embedded presets: unexpected preset")
	}
	return doc
}

// presetMap returns a deep copy of a preset in declared-spec form.
func presetMap(name string) (map[string]any, bool) {
	preset, ok := presetDoc.Presets[name]
	if !ok {
		return nil, false
	}
	return deepCopy(preset).(map[string]any), true
}

// StreamShapePreset is the last-resort preset: video when the stream has
// video, otherwise audio-track (ADR-0246 §5).
func StreamShapePreset(hasVideo bool) string {
	if hasVideo {
		return PresetVideo
	}
	return PresetAudioTrack
}

// Preset resolves a host preset with no plugin, overrides, filter or facts,
// for clients that compile presets and for tests.
func Preset(name string) (ResolvedPlayerSpec, error) {
	m, ok := presetMap(name)
	if !ok {
		return ResolvedPlayerSpec{}, fmt.Errorf("unknown preset %q", name)
	}
	return decodeMerged(m)
}

func deepCopy(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = deepCopy(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = deepCopy(val)
		}
		return out
	default:
		return v
	}
}

// deepMerge overlays src onto dst: objects merge by key; arrays and scalars
// replace (ADR-0246 §3.5).
func deepMerge(dst, src map[string]any) map[string]any {
	for k, sv := range src {
		if sm, ok := sv.(map[string]any); ok {
			if dm, ok := dst[k].(map[string]any); ok {
				dst[k] = deepMerge(dm, sm)
				continue
			}
		}
		dst[k] = deepCopy(sv)
	}
	return dst
}

// decodeMerged turns a fully merged declared-form map into the resolved
// shape. Conditional offers become true here and are narrowed by the static
// predicates; an omitted `when` is "always".
func decodeMerged(m map[string]any) (ResolvedPlayerSpec, error) {
	m = deepCopy(m).(map[string]any)
	if options, ok := m["playbackOptions"].(map[string]any); ok {
		for _, key := range []string{OptionQuality, OptionVersion} {
			if option, ok := options[key].(map[string]any); ok {
				if s, isString := option["offered"].(string); isString {
					option["offered"] = s != ""
				}
			}
		}
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return ResolvedPlayerSpec{}, err
	}
	var spec ResolvedPlayerSpec
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&spec); err != nil {
		return ResolvedPlayerSpec{}, fmt.Errorf("decode merged spec: %w", err)
	}
	for i := range spec.Sheet.Tabs {
		if spec.Sheet.Tabs[i].When == "" {
			spec.Sheet.Tabs[i].When = WhenAlways
		}
	}
	spec.SchemaVersion = SchemaVersion
	for _, kind := range segmentKinds {
		if spec.Markers.get(kind) == "" {
			spec.Markers.set(kind, MarkerNone)
		}
	}
	normalizeNil(&spec)
	return spec, nil
}

func normalizeNil(spec *ResolvedPlayerSpec) {
	if spec.Transport.Primary == nil {
		spec.Transport.Primary = []string{}
	}
	if spec.Transport.Secondary == nil {
		spec.Transport.Secondary = []string{}
	}
	if spec.Sheet.Tabs == nil {
		spec.Sheet.Tabs = []SheetTab{}
	}
	if spec.PlaybackOptions.Speed.Steps == nil {
		spec.PlaybackOptions.Speed.Steps = []float64{}
	}
	if spec.PlaybackOptions.SleepTimer.PresetsMinutes == nil {
		spec.PlaybackOptions.SleepTimer.PresetsMinutes = []int{}
	}
	if spec.More == nil {
		spec.More = []string{}
	}
}
