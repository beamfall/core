package playerspec

import (
	"encoding/json"
	"testing"
)

// TestStillWatchingPromptIsAResolutionOutput pins the CORE-3897 decision:
// stillWatchingPrompt is a §4.2 step 5 result, absent from presets.json and
// rejected in a declared spec, and a client rendering a compiled preset
// derives it as autoplayNext && stage == video.
func TestStillWatchingPromptIsAResolutionOutput(t *testing.T) {
	for _, name := range presetNames {
		layer, _ := presetMap(name)
		if _, ok := layer["queue"].(map[string]any)["stillWatchingPrompt"]; ok {
			t.Fatalf("preset %s declares stillWatchingPrompt", name)
		}
	}

	declared := []byte(`{"schemaVersion":1,"id":"x","extends":"video","queue":{"stillWatchingPrompt":false}}`)
	if _, _, ok := ValidateSpec(declared, Context{}); ok {
		t.Fatal("a declared spec setting queue.stillWatchingPrompt was accepted")
	}

	for _, hasVideo := range []bool{true, false} {
		for _, managed := range []bool{false, true} {
			in := Input{Facts: Facts{HasVideo: hasVideo}, Policy: Policy{Managed: managed, AutoplayAllowed: !managed}}
			spec := mustResolve(t, in)
			preset, err := Preset(StreamShapePreset(hasVideo))
			if err != nil {
				t.Fatal(err)
			}
			clientRule := preset.Queue.AutoplayNext && preset.Stage == StageVideo && !managed
			if spec.Queue.StillWatchingPrompt != clientRule {
				raw, _ := json.Marshal(spec.Queue)
				t.Fatalf("video=%v managed=%v: resolved queue %s, client rule gives stillWatchingPrompt=%v",
					hasVideo, managed, raw, clientRule)
			}
		}
	}
}
