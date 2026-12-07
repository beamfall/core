package plugin

import (
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestResolveEffectiveConfigPrecedence(t *testing.T) {
	minVal := 1.0
	maxVal := 10.0
	fields := []ConfigFieldSpec{
		{
			Name:     "mode",
			Type:     "text",
			Label:    L("Mode"),
			Default:  "auto",
			Scopes:   []string{"server", "library", "profile"},
			Options:  []ConfigOption{{Value: "auto", Label: L("Auto")}, {Value: "strict", Label: L("Strict")}, {Value: "fast", Label: L("Fast")}},
			Required: true,
		},
		{
			Name:    "depth",
			Type:    "number",
			Label:   L("Depth"),
			Default: "2",
			Scopes:  []string{"server", "library"},
			Min:     &minVal,
			Max:     &maxVal,
		},
		{
			Name:  "global-only",
			Type:  "flag",
			Label: L("Global"),
		},
	}

	serverVals := map[string]string{"mode": "strict", "global-only": "1"}
	libraryVals := map[string]string{"depth": "6"}
	profileVals := map[string]string{"mode": "fast"}

	libResolved := ResolveEffectiveConfig(fields, serverVals, libraryVals, profileVals, ConfigScopeLibrary)
	byName := map[string]ResolvedConfigField{}
	for _, r := range libResolved {
		byName[r.Spec.Name] = r
	}
	if got := byName["mode"]; got.EffectiveValue != "strict" || got.EffectiveSource != "server" ||
		got.InheritedValue != "strict" || got.InheritedSource != "server" || got.Overridden {
		t.Fatalf("library view mode = %+v", got)
	}
	if got := byName["depth"]; got.EffectiveValue != "6" || got.EffectiveSource != "library" ||
		got.InheritedValue != "2" || got.InheritedSource != "default" || !got.Overridden {
		t.Fatalf("library view depth = %+v", got)
	}

	profResolved := ResolveEffectiveConfig(fields, serverVals, libraryVals, profileVals, ConfigScopeProfile)
	byProf := map[string]ResolvedConfigField{}
	for _, r := range profResolved {
		byProf[r.Spec.Name] = r
	}
	if got := byProf["mode"]; got.EffectiveValue != "fast" || got.EffectiveSource != "profile" ||
		got.InheritedValue != "strict" || got.InheritedSource != "server" || !got.Overridden {
		t.Fatalf("profile view mode = %+v", got)
	}
	if got := byProf["depth"]; got.EffectiveValue != "6" || got.EffectiveSource != "library" || got.Overridden {
		t.Fatalf("profile view depth = %+v", got)
	}

	// Clearing library override falls back to server/default cleanly.
	afterClear := ResolveEffectiveConfig(fields, serverVals, nil, nil, ConfigScopeLibrary)
	for _, r := range afterClear {
		if r.Spec.Name == "depth" && (r.EffectiveValue != "2" || r.EffectiveSource != "default" || r.Overridden) {
			t.Fatalf("after clear depth = %+v", r)
		}
	}
}

func TestValidateScopedConfigPatchConstraints(t *testing.T) {
	minVal := 1.0
	maxVal := 10.0
	fields := []ConfigFieldSpec{
		{
			Name:      "tag",
			Type:      "text",
			Label:     L("Tag"),
			Scopes:    []string{"server", "library"},
			Pattern:   `^[a-z0-9-]+$`,
			MaxLength: 8,
		},
		{
			Name:   "limit",
			Type:   "number",
			Label:  L("Limit"),
			Scopes: []string{"server", "library"},
			Min:    &minVal,
			Max:    &maxVal,
		},
		{
			Name:     "token",
			Type:     "text",
			Label:    L("Required Token"),
			Required: true,
		},
		{
			Name:   "enabled",
			Type:   "flag",
			Label:  L("Enabled"),
			Scopes: []string{"server", "library"},
		},
	}

	writes, clears, err := ValidateScopedConfigPatch(fields, ConfigScopeLibrary, map[string]any{
		"tag":     "abc-1",
		"limit":   float64(5),
		"enabled": true,
	}, []string{"limit"})
	if err != nil {
		t.Fatalf("valid library patch failed: %v", err)
	}
	if writes["tag"] != "abc-1" || writes["enabled"] != "1" || !slices.Equal(clears, []string{"limit"}) {
		t.Fatalf("unexpected patch result writes=%#v clears=%#v", writes, clears)
	}

	// Clearing required field is rejected at server scope without default.
	if _, _, err := ValidateScopedConfigPatch(fields, ConfigScopeServer, nil, []string{"token"}); err == nil {
		t.Fatal("expected error clearing required field at server scope")
	}

	// Disallowed scope rejected.
	if _, _, err := ValidateScopedConfigPatch(fields, ConfigScopeLibrary, map[string]any{"token": "abc"}, nil); err == nil {
		t.Fatal("expected error writing server-only field at library scope")
	}

	// Constraints: min, max, maxLength, pattern, type errors.
	badCases := []struct {
		name   string
		values map[string]any
	}{
		{"below min", map[string]any{"limit": float64(0)}},
		{"above max", map[string]any{"limit": float64(11)}},
		{"too long", map[string]any{"tag": "abcdefghi"}},
		{"bad pattern", map[string]any{"tag": "BAD_TAG"}},
		{"bad bool", map[string]any{"enabled": "true"}},
		{"bad number", map[string]any{"limit": "5"}},
		{"unknown field", map[string]any{"missing": "x"}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := ValidateScopedConfigPatch(fields, ConfigScopeServer, tc.values, nil); err == nil {
				t.Fatalf("%s: expected validation error", tc.name)
			}
		})
	}
}

func TestConfigChangeBusConcurrent(t *testing.T) {
	bus := NewConfigChangeBus()
	var received atomic.Int64
	unsubA := bus.Subscribe(func(evt ConfigChangeEvent) {
		if evt.PluginID != "" {
			received.Add(1)
		}
	})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			unsub := bus.Subscribe(func(ConfigChangeEvent) {
				received.Add(1)
			})
			bus.Publish(ConfigChangeEvent{
				PluginID:    ID("demo"),
				Scope:       ConfigScopeLibrary,
				ScopeID:     "lib-1",
				UpdatedKeys: []string{"limit"},
				At:          time.Now().UTC(),
			})
			if i%2 == 0 {
				unsub()
			}
		}(i)
	}
	wg.Wait()
	before := received.Load()
	unsubA()
	if before == 0 {
		t.Fatal("expected bus events to be delivered")
	}
}
