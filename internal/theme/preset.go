package theme

import "encoding/json"

// PresetLayer returns the theme document for a shipped preset: its resolved
// role values for both schemes as colour overrides, so it layers over the base
// the way the web client's preset layer does (CORE-4483). The second result is
// false for an id that names no shipped preset.
func PresetLayer(id string) (string, bool) {
	palettes, ok := presetPalettes[id]
	if !ok {
		return "", false
	}
	raw, err := json.Marshal(map[string]any{
		"schema_version":  SchemaVersion,
		"color_overrides": palettes,
	})
	if err != nil {
		return "", false
	}
	return string(raw), true
}
