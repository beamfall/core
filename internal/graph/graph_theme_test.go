package graph

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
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
