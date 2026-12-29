package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func openTestPrewarmStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(context.Background(), filepath.Join(t.TempDir(), "catalog.db"), Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestPrewarmConfigDefaultsAndRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openTestPrewarmStore(t)

	got, err := st.PrewarmConfig(ctx)
	if err != nil {
		t.Fatalf("PrewarmConfig default: %v", err)
	}
	if got.Mode != PrewarmModeTranscode {
		t.Fatalf("default Mode = %q, want %q", got.Mode, PrewarmModeTranscode)
	}
	if len(got.PluginModes) != 0 {
		t.Fatalf("default PluginModes = %v, want empty", got.PluginModes)
	}
	if mode := got.ResolvePrewarmMode("movies"); mode != PrewarmModeTranscode {
		t.Fatalf("default ResolvePrewarmMode = %q, want %q", mode, PrewarmModeTranscode)
	}

	updated, err := st.SetPrewarmConfig(ctx, PrewarmConfig{
		Mode: PrewarmModeMetadata,
		PluginModes: map[string]string{
			"movies":        PrewarmModeTranscode,
			"music":         PrewarmModeOff,
			"familyarchive": PrewarmModeOff,
			"karaoke":       "", // inherit global
		},
	})
	if err != nil {
		t.Fatalf("SetPrewarmConfig: %v", err)
	}
	if updated.Mode != PrewarmModeMetadata {
		t.Fatalf("updated Mode = %q, want %q", updated.Mode, PrewarmModeMetadata)
	}
	if updated.PluginModes["movies"] != PrewarmModeTranscode {
		t.Fatalf("PluginModes[movies] = %q, want transcode", updated.PluginModes["movies"])
	}
	if updated.PluginModes["archive"] != PrewarmModeOff {
		t.Fatalf("PluginModes[archive] = %q, want off (normalized from legacy familyarchive)", updated.PluginModes["archive"])
	}
	if _, exists := updated.PluginModes["karaoke"]; exists {
		t.Fatalf("empty plugin mode should be omitted, got %v", updated.PluginModes)
	}

	if gotMode := updated.ResolvePrewarmMode("movies"); gotMode != PrewarmModeTranscode {
		t.Fatalf("ResolvePrewarmMode(movies) = %q, want transcode", gotMode)
	}
	if gotMode := updated.ResolvePrewarmMode("familyarchive"); gotMode != PrewarmModeOff {
		t.Fatalf("ResolvePrewarmMode(familyarchive) = %q, want off", gotMode)
	}
	if gotMode := updated.ResolvePrewarmMode("archive"); gotMode != PrewarmModeOff {
		t.Fatalf("ResolvePrewarmMode(archive) = %q, want off", gotMode)
	}
	if gotMode := updated.ResolvePrewarmMode("karaoke"); gotMode != PrewarmModeMetadata {
		t.Fatalf("ResolvePrewarmMode(karaoke) = %q, want metadata (inherited)", gotMode)
	}

	// Clearing all plugin overrides removes the override map cleanly.
	cleared, err := st.SetPrewarmConfig(ctx, PrewarmConfig{
		Mode:        PrewarmModeOff,
		PluginModes: map[string]string{"movies": ""},
	})
	if err != nil {
		t.Fatalf("SetPrewarmConfig clear: %v", err)
	}
	if cleared.Mode != PrewarmModeOff || len(cleared.PluginModes) != 0 {
		t.Fatalf("cleared config = %+v, want Mode=off and empty PluginModes", cleared)
	}
	if gotMode := cleared.ResolvePrewarmMode("movies"); gotMode != PrewarmModeOff {
		t.Fatalf("ResolvePrewarmMode after clear = %q, want off", gotMode)
	}
}

func TestPrewarmConfigValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openTestPrewarmStore(t)

	invalid := []PrewarmConfig{
		{Mode: ""},
		{Mode: "invalid"},
		{Mode: PrewarmModeTranscode, PluginModes: map[string]string{"movies": "bogus"}},
		{Mode: PrewarmModeTranscode, PluginModes: map[string]string{"Invalid Slug!": PrewarmModeOff}},
		{Mode: PrewarmModeTranscode, PluginModes: map[string]string{"": PrewarmModeOff}},
		{Mode: PrewarmModeTranscode, PluginModes: map[string]string{
			"archive":       PrewarmModeOff,
			"familyarchive": PrewarmModeTranscode,
		}},
	}

	for i, tc := range invalid {
		_, err := st.SetPrewarmConfig(ctx, tc)
		if err == nil {
			t.Fatalf("case %d (%+v): expected error, got nil", i, tc)
		}
		var ve ValidationError
		if !errors.As(err, &ve) {
			t.Fatalf("case %d (%+v): err = %T (%v), want ValidationError", i, tc, err, err)
		}
	}
}
