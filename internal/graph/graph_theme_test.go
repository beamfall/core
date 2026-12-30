package graph

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	"github.com/beamfall/core/internal/theme"
)

func themeGraphBody(t *testing.T, query string, variables map[string]any) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func saveThemeWire(t *testing.T, handler *Handler, authorize func(*http.Request), themeID, document string) (ThemeInfo, []graphError) {
	t.Helper()
	vars := map[string]any{"document": document}
	if themeID != "" {
		vars["themeID"] = themeID
	}
	data, errs := post(t, handler, themeGraphBody(t,
		`mutation S($themeID: String, $document: String!) { saveTheme(themeID: $themeID, document: $document) { themeID document selected createdAt updatedAt repairs { scheme role from to reason } } }`,
		vars), authorize)
	var info ThemeInfo
	if len(errs) == 0 {
		mustUnmarshal(t, data["saveTheme"], &info)
	}
	return info, errs
}

func resolvedThemeWire(t *testing.T, handler *Handler, authorize func(*http.Request)) ResolvedThemeInfo {
	t.Helper()
	data, errs := post(t, handler, `{"query":"query { resolvedTheme { themeID layers resolution } }"}`, authorize)
	if len(errs) != 0 {
		t.Fatalf("resolvedTheme errors = %#v", errs)
	}
	var info ResolvedThemeInfo
	mustUnmarshal(t, data["resolvedTheme"], &info)
	return info
}

// TestThemesArePerProfileAndValidated covers CORE-1178: a Profile creates,
// updates, selects and deletes its own themes; another Profile can do none of
// that to them; schema failures are refused with the resolver's reason and
// contrast failures are stored as authored and reported as repairs.
func TestThemesArePerProfileAndValidated(t *testing.T) {
	t.Parallel()
	handler := newTestHandlerWithStore(storetest.Open(t))

	if _, errs := saveThemeWire(t, handler, authorizeViewer, "", `{"schema_version":3,"seeds":{"tint":"#ff0000"}}`); len(errs) == 0 || errs[0].Message != "invalid theme: unknown-field at /seeds/tint" {
		t.Fatalf("invalid document errors = %#v", errs)
	}

	authored := `{"schema_version":3,"seeds":{"accent":"#ff7a3d"}}`
	created, errs := saveThemeWire(t, handler, authorizeViewer, "", authored)
	if len(errs) != 0 {
		t.Fatalf("saveTheme errors = %#v", errs)
	}
	if created.ThemeID == "" || created.Document != authored || created.Selected {
		t.Fatalf("created = %+v", created)
	}
	var repaired bool
	for _, r := range created.Repairs {
		repaired = repaired || (r.Scheme == "light" && r.Role == "accent-on-light" && r.Reason == "contrast")
	}
	if !repaired {
		t.Fatalf("repairs = %+v, want the light accent contrast repair reported", created.Repairs)
	}

	// Another Profile sees none of it and cannot touch it.
	data, errs := post(t, handler, `{"query":"query { themes { themeID } }"}`, authorizeManaged)
	if len(errs) != 0 || string(data["themes"]) != "[]" {
		t.Fatalf("managed themes = %s, %#v", data["themes"], errs)
	}
	if _, errs := saveThemeWire(t, handler, authorizeManaged, created.ThemeID, `{"schema_version":3}`); len(errs) == 0 || errs[0].Message != "unknown theme" {
		t.Fatalf("cross-Profile update errors = %#v", errs)
	}
	deleteBody := themeGraphBody(t, `mutation D($themeID: String!) { deleteTheme(themeID: $themeID) }`, map[string]any{"themeID": created.ThemeID})
	if _, errs := post(t, handler, deleteBody, authorizeManaged); len(errs) == 0 || errs[0].Message != "unknown theme" {
		t.Fatalf("cross-Profile delete errors = %#v", errs)
	}
	selectBody := themeGraphBody(t, `mutation P($key: String!, $value: String) { setClientPref(key: $key, value: $value) { key } }`,
		map[string]any{"key": store.ThemeSelectedPrefKey, "value": created.ThemeID})
	if _, errs := post(t, handler, selectBody, authorizeManaged); len(errs) == 0 || errs[0].Message != "unknown theme" {
		t.Fatalf("cross-Profile select errors = %#v", errs)
	}

	// The owner selects it, and the resolved theme layers it last.
	if _, errs := post(t, handler, selectBody, authorizeViewer); len(errs) != 0 {
		t.Fatalf("select errors = %#v", errs)
	}
	resolved := resolvedThemeWire(t, handler, authorizeViewer)
	if resolved.ThemeID != created.ThemeID || len(resolved.Layers) == 0 || resolved.Layers[len(resolved.Layers)-1] != authored || !strings.Contains(resolved.Resolution, `"accent-on-light"`) {
		t.Fatalf("resolved = %+v", resolved)
	}

	if _, errs := post(t, handler, deleteBody, authorizeViewer); len(errs) != 0 {
		t.Fatalf("delete errors = %#v", errs)
	}
	if resolved := resolvedThemeWire(t, handler, authorizeViewer); resolved.ThemeID != "" {
		t.Fatalf("resolved after delete = %+v", resolved)
	}
}

// TestServerDefaultThemeIsOwnerSetAndResolvedForProfilesWithoutATheme covers
// the owner's server default: only an Admin Session sets it, every session
// reads it, and a Profile with no theme resolves to it.
func TestServerDefaultThemeIsOwnerSetAndResolvedForProfilesWithoutATheme(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	document := `{"schema_version":3,"seeds":{"accent":"#4f8cff"}}`
	setBody := themeGraphBody(t, `mutation S($document: String) { setServerDefaultTheme(document: $document) { document updatedAt repairs { role } } }`,
		map[string]any{"document": document})

	for name, authorize := range map[string]func(*http.Request){"viewer": authorizeViewer, "manager without admin session": authorizeManager, "managed": authorizeManaged} {
		if _, errs := post(t, handler, setBody, authorize); len(errs) == 0 {
			t.Fatalf("%s set the server default theme", name)
		}
	}
	openManagerAdminSession(t, st)
	data, errs := post(t, handler, setBody, authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("admin setServerDefaultTheme errors = %#v", errs)
	}
	var set ServerThemeInfo
	mustUnmarshal(t, data["setServerDefaultTheme"], &set)
	if set.Document != document || set.UpdatedAt == "" {
		t.Fatalf("set = %+v", set)
	}
	invalid := themeGraphBody(t, `mutation S($document: String) { setServerDefaultTheme(document: $document) { document } }`,
		map[string]any{"document": `{"schema_version":2}`})
	if _, errs := post(t, handler, invalid, authorizeManager); len(errs) == 0 || !strings.HasPrefix(errs[0].Message, "invalid theme: ") {
		t.Fatalf("invalid default errors = %#v", errs)
	}

	data, errs = post(t, handler, `{"query":"query { serverDefaultTheme { document accentColor } }"}`, authorizeManaged)
	if len(errs) != 0 {
		t.Fatalf("serverDefaultTheme errors = %#v", errs)
	}
	var read ServerThemeInfo
	mustUnmarshal(t, data["serverDefaultTheme"], &read)
	if read.Document != document {
		t.Fatalf("serverDefaultTheme = %+v", read)
	}
	resolved := resolvedThemeWire(t, handler, authorizeManaged)
	if resolved.ThemeID != "" || len(resolved.Layers) != 1 || resolved.Layers[0] != document {
		t.Fatalf("resolved for a Profile without a theme = %+v", resolved)
	}
	var result struct {
		Dark map[string]string `json:"dark"`
	}
	if err := json.Unmarshal([]byte(resolved.Resolution), &result); err != nil || result.Dark["accent"] != "#4f8cff" {
		t.Fatalf("resolution = %s, %v", resolved.Resolution, err)
	}
}

func setClientPrefWire(t *testing.T, handler *Handler, authorize func(*http.Request), key, value string) {
	t.Helper()
	body := themeGraphBody(t, `mutation P($key: String!, $value: String) { setClientPref(key: $key, value: $value) { key } }`,
		map[string]any{"key": key, "value": value})
	if _, errs := post(t, handler, body, authorize); len(errs) != 0 {
		t.Fatalf("setClientPref %s errors = %#v", key, errs)
	}
}

func resolvedRoles(t *testing.T, info ResolvedThemeInfo, scheme string) map[string]string {
	t.Helper()
	var result map[string]json.RawMessage
	if err := json.Unmarshal([]byte(info.Resolution), &result); err != nil {
		t.Fatal(err)
	}
	roles := map[string]string{}
	if err := json.Unmarshal(result[scheme], &roles); err != nil {
		t.Fatal(err)
	}
	return roles
}

// TestResolvedThemeAppliesPresetAndAccent covers CORE-4483: resolvedTheme
// honours theme.preset when no saved theme is selected, layers theme.accent
// over the preset or the selected theme, and ignores values it cannot use.
func TestResolvedThemeAppliesPresetAndAccent(t *testing.T) {
	t.Parallel()
	handler := newTestHandlerWithStore(storetest.Open(t))

	// An unknown preset and a malformed accent change nothing.
	setClientPrefWire(t, handler, authorizeViewer, "theme.preset", "retired")
	setClientPrefWire(t, handler, authorizeViewer, "theme.accent", "orange")
	if resolved := resolvedThemeWire(t, handler, authorizeViewer); len(resolved.Layers) != 0 {
		t.Fatalf("unusable preferences produced layers = %v", resolved.Layers)
	}

	// A preset applies when no theme is selected.
	setClientPrefWire(t, handler, authorizeViewer, "theme.preset", "moss")
	preset := resolvedThemeWire(t, handler, authorizeViewer)
	if preset.ThemeID != "" || len(preset.Layers) != 1 {
		t.Fatalf("preset resolved = %+v", preset)
	}
	want, _ := theme.PresetLayer("moss")
	if preset.Layers[0] != want {
		t.Fatalf("preset layer = %s", preset.Layers[0])
	}
	moss := resolvedRoles(t, preset, "dark")["accent"]
	if moss == "" || moss == "#e6be68" {
		t.Fatalf("moss dark accent = %q, want the preset's own accent", moss)
	}

	// The accent seed goes on top of the preset.
	setClientPrefWire(t, handler, authorizeViewer, "theme.accent", "#FF7A3D")
	withAccent := resolvedThemeWire(t, handler, authorizeViewer)
	if len(withAccent.Layers) != 2 || !strings.Contains(withAccent.Layers[1], `"#ff7a3d"`) {
		t.Fatalf("preset+accent layers = %v", withAccent.Layers)
	}
	if got := resolvedRoles(t, withAccent, "dark")["accent"]; got != "#ff7a3d" {
		t.Fatalf("dark accent = %q, want the seed", got)
	}

	// A selected theme replaces the preset, and the accent still goes on top.
	authored := `{"schema_version":3,"seeds":{"accent":"#4f8cff"}}`
	created, errs := saveThemeWire(t, handler, authorizeViewer, "", authored)
	if len(errs) != 0 {
		t.Fatalf("saveTheme errors = %#v", errs)
	}
	setClientPrefWire(t, handler, authorizeViewer, store.ThemeSelectedPrefKey, created.ThemeID)
	selected := resolvedThemeWire(t, handler, authorizeViewer)
	if selected.ThemeID != created.ThemeID || len(selected.Layers) != 2 || selected.Layers[0] != authored || !strings.Contains(selected.Layers[1], `"#ff7a3d"`) {
		t.Fatalf("selected+accent resolved = %+v", selected)
	}
	if got := resolvedRoles(t, selected, "dark")["accent"]; got != "#ff7a3d" {
		t.Fatalf("dark accent = %q, want the seed over the selected theme", got)
	}

	// Without the accent the selected theme speaks alone.
	setClientPrefWire(t, handler, authorizeViewer, "theme.accent", "")
	alone := resolvedThemeWire(t, handler, authorizeViewer)
	if len(alone.Layers) != 1 || alone.Layers[0] != authored {
		t.Fatalf("selected resolved = %+v", alone)
	}
}

func TestPluginSkinsInThemesResolutionAndReadOnly(t *testing.T) {
	t.Parallel()
	handler := newTestHandlerWithStore(storetest.Open(t))
	skinDoc := `{"schema_version":3,"name":"Sunset","color_overrides":{"dark":{"bg-root":"#101018","accent":"#ff8c42"}}}`
	handler.SetPluginSkinSource(func(_ context.Context) ([]PluginSkinEntry, error) {
		return []PluginSkinEntry{
			{ID: "bfp:demo.pack:sunset", Document: skinDoc},
			{ID: "bfp:demo.pack:broken", Document: `{"schema_version":3,"color_overrides":{"dark":{"bogus":"#ff0000"}}}`},
		}, nil
	})

	// List includes valid plugin skin and skips broken skin gracefully.
	data, errs := post(t, handler, `{"query":"query { themes { themeID document selected repairs { role } } }"}`, authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("themes errors = %#v", errs)
	}
	var list []ThemeInfo
	mustUnmarshal(t, data["themes"], &list)
	if len(list) != 1 || list[0].ThemeID != "bfp:demo.pack:sunset" || list[0].Selected {
		t.Fatalf("themes = %+v, want unselected valid bfp skin only", list)
	}

	// Selecting the plugin skin via theme.preset applies it in resolvedTheme and marks it selected in themes.
	setClientPrefWire(t, handler, authorizeViewer, "theme.preset", "bfp:demo.pack:sunset")
	resolved := resolvedThemeWire(t, handler, authorizeViewer)
	if resolved.ThemeID != "" || len(resolved.Layers) != 1 || resolved.Layers[0] != skinDoc {
		t.Fatalf("resolved with bfp skin = %+v", resolved)
	}
	if got := resolvedRoles(t, resolved, "dark")["accent"]; got != "#ff8c42" {
		t.Fatalf("dark accent = %q, want #ff8c42", got)
	}
	data, errs = post(t, handler, `{"query":"query { themes { themeID selected } }"}`, authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("themes errors = %#v", errs)
	}
	mustUnmarshal(t, data["themes"], &list)
	if len(list) != 1 || !list[0].Selected {
		t.Fatalf("expected bfp skin selected=true, got %+v", list)
	}

	// A custom theme replaces the plugin skin selection.
	created, errs := saveThemeWire(t, handler, authorizeViewer, "", `{"schema_version":3,"seeds":{"accent":"#4f8cff"}}`)
	if len(errs) != 0 {
		t.Fatalf("saveTheme errors = %#v", errs)
	}
	setClientPrefWire(t, handler, authorizeViewer, store.ThemeSelectedPrefKey, created.ThemeID)
	data, errs = post(t, handler, `{"query":"query { themes { themeID selected } }"}`, authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("themes errors = %#v", errs)
	}
	mustUnmarshal(t, data["themes"], &list)
	for _, item := range list {
		if item.ThemeID == "bfp:demo.pack:sunset" && item.Selected {
			t.Fatalf("plugin skin should not be selected when custom theme is active: %+v", list)
		}
	}

	// Plugin skins are strictly read-only.
	if _, errs := saveThemeWire(t, handler, authorizeViewer, "bfp:demo.pack:sunset", skinDoc); len(errs) == 0 || errs[0].Message != "plugin skins are read-only" {
		t.Fatalf("saveTheme on bfp skin errors = %#v", errs)
	}
	deleteBody := themeGraphBody(t, `mutation D($themeID: String!) { deleteTheme(themeID: $themeID) }`, map[string]any{"themeID": "bfp:demo.pack:sunset"})
	if _, errs := post(t, handler, deleteBody, authorizeViewer); len(errs) == 0 || errs[0].Message != "plugin skins are read-only" {
		t.Fatalf("deleteTheme on bfp skin errors = %#v", errs)
	}
}
