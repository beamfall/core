package store

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestThemeSaveListSelectDelete(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

	created, err := st.SaveTheme(ctx, "profile-default", "", `{ "schema_version": 3, "name": "Dusk" }`, now)
	if err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || created.Document != `{"schema_version":3,"name":"Dusk"}` || !created.CreatedAt.Equal(now) {
		t.Fatalf("created = %+v", created)
	}
	updated, err := st.SaveTheme(ctx, "profile-default", created.ID, `{"schema_version":3,"name":"Dawn"}`, now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if updated.ID != created.ID || !updated.CreatedAt.Equal(now) || !updated.UpdatedAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("updated = %+v", updated)
	}
	themes, err := st.Themes(ctx, "profile-default")
	if err != nil || len(themes) != 1 || themes[0].Document != `{"schema_version":3,"name":"Dawn"}` {
		t.Fatalf("Themes = %+v, %v", themes, err)
	}

	// Another Profile can neither see, update, delete nor select the theme.
	if others, err := st.Themes(ctx, "profile-managed"); err != nil || len(others) != 0 {
		t.Fatalf("other Profile themes = %+v, %v", others, err)
	}
	if _, err := st.SaveTheme(ctx, "profile-managed", created.ID, `{"schema_version":3}`, now); !isValidation(err) {
		t.Fatalf("cross-Profile update err = %v", err)
	}
	if err := st.DeleteTheme(ctx, "profile-managed", created.ID); !isValidation(err) {
		t.Fatalf("cross-Profile delete err = %v", err)
	}
	if err := st.SetClientPref(ctx, "profile-managed", ThemeSelectedPrefKey, created.ID, now); !isValidation(err) {
		t.Fatalf("cross-Profile select err = %v", err)
	}

	if err := st.SetClientPref(ctx, "profile-default", ThemeSelectedPrefKey, created.ID, now); err != nil {
		t.Fatal(err)
	}
	if sel, ok, err := st.SelectedTheme(ctx, "profile-default"); err != nil || !ok || sel.ID != created.ID {
		t.Fatalf("SelectedTheme = %+v %v %v", sel, ok, err)
	}
	if err := st.DeleteTheme(ctx, "profile-default", created.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.SelectedTheme(ctx, "profile-default"); err != nil || ok {
		t.Fatalf("selection after delete = %v %v", ok, err)
	}
	prefs, err := st.ClientPrefs(ctx, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	for _, pref := range prefs {
		if pref.Key == ThemeSelectedPrefKey {
			t.Fatalf("theme.selected survived the delete: %+v", pref)
		}
	}
	if err := st.DeleteTheme(ctx, "profile-default", created.ID); !isValidation(err) {
		t.Fatalf("second delete err = %v", err)
	}
}

func TestThemeRejectsInvalidDocuments(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	for doc, want := range map[string]string{
		"":                                      "theme document is required",
		"{":                                     "theme document is not valid JSON",
		`{"seeds":{}}`:                          "invalid theme: unsupported-schema-version at /schema_version",
		`{"schema_version":3,"knobs":{"x":1}}`:  "invalid theme: unknown-field at /knobs/x",
		`{"schema_version":3,"seeds":"accent"}`: "invalid theme: invalid-seeds at /seeds",
		`[]`:                                    "invalid theme: not-an-object at /",
	} {
		_, err := st.SaveTheme(ctx, "profile-default", "", doc, time.Now())
		if !isValidation(err) || err.Error() != want {
			t.Errorf("SaveTheme(%q) err = %v, want %q", doc, err, want)
		}
	}
	if _, err := st.SaveTheme(ctx, "profile-missing", "", `{"schema_version":3}`, time.Now()); !isValidation(err) {
		t.Errorf("unknown Profile err = %v", err)
	}
}

func TestThemeLimits(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	now := time.Now()

	// The size cap applies to the compacted document.
	padded := `{"schema_version":3,"name":"x"` + strings.Repeat(" ", MaxThemeDocumentBytes) + `}`
	if _, err := st.SaveTheme(ctx, "profile-default", "", padded, now); err != nil {
		t.Fatalf("whitespace-padded document: %v", err)
	}
	large := `{"schema_version":3,"color_overrides":{"dark":{` + strings.Repeat(`"text":"#000000",`, 500) + `"text":"#000000"}}}`
	if _, err := st.SaveTheme(ctx, "profile-default", "", large, now); !isValidation(err) || err.Error() != "theme document is too large" {
		t.Fatalf("oversized document err = %v", err)
	}

	for i := 1; i < MaxThemesPerProfile; i++ {
		if _, err := st.SaveTheme(ctx, "profile-default", "", fmt.Sprintf(`{"schema_version":3,"name":"t%d"}`, i), now); err != nil {
			t.Fatalf("theme %d: %v", i, err)
		}
	}
	if _, err := st.SaveTheme(ctx, "profile-default", "", `{"schema_version":3}`, now); !isValidation(err) || err.Error() != "too many themes for this profile" {
		t.Fatalf("theme over the cap err = %v", err)
	}
	// Updates and other Profiles are not counted against the cap.
	themes, err := st.Themes(ctx, "profile-default")
	if err != nil || len(themes) != MaxThemesPerProfile {
		t.Fatalf("Themes = %d, %v", len(themes), err)
	}
	if _, err := st.SaveTheme(ctx, "profile-default", themes[0].ID, `{"schema_version":3}`, now); err != nil {
		t.Fatalf("update at the cap: %v", err)
	}
	if _, err := st.SaveTheme(ctx, "profile-managed", "", `{"schema_version":3}`, now); err != nil {
		t.Fatalf("other Profile at the cap: %v", err)
	}
}

func TestServerDefaultThemeSetAndClear(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	if got, err := st.ServerDefaultTheme(ctx); err != nil || got.Document != "" {
		t.Fatalf("initial default = %+v, %v", got, err)
	}
	if _, err := st.SetServerDefaultTheme(ctx, `{"schema_version":3,"bogus":1}`, now); !isValidation(err) {
		t.Fatalf("invalid default err = %v", err)
	}
	set, err := st.SetServerDefaultTheme(ctx, `{"schema_version": 3, "seeds": {"mood": "vivid"}}`, now)
	if err != nil || set.Document != `{"schema_version":3,"seeds":{"mood":"vivid"}}` {
		t.Fatalf("set = %+v, %v", set, err)
	}
	if got, err := st.ServerDefaultTheme(ctx); err != nil || got != set {
		t.Fatalf("default = %+v, %v; want %+v", got, err, set)
	}
	if _, err := st.SetServerDefaultTheme(ctx, "", now); err != nil {
		t.Fatal(err)
	}
	if got, err := st.ServerDefaultTheme(ctx); err != nil || got != (ServerTheme{}) {
		t.Fatalf("cleared default = %+v, %v", got, err)
	}
}

func TestThemesSurviveBackupRestore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	backupDir := t.TempDir()
	source, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, AllowedRoots: []string{backupDir}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	saved, err := source.SaveTheme(ctx, "profile-default", "", `{"schema_version":3,"name":"Kept"}`, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := source.SetClientPref(ctx, "profile-default", ThemeSelectedPrefKey, saved.ID, now); err != nil {
		t.Fatal(err)
	}
	def, err := source.SetServerDefaultTheme(ctx, `{"schema_version":3,"seeds":{"accent":"#4f8cff"}}`, now)
	if err != nil {
		t.Fatal(err)
	}
	result, err := source.backupPlaintextForTest(ctx, backupDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}
	restoreDir := t.TempDir()
	if err := RestoreBackup(ctx, result.Manifest, restoreDir); err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}
	restored, err := Open(ctx, restoreDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if sel, ok, err := restored.SelectedTheme(ctx, "profile-default"); err != nil || !ok || sel != saved {
		t.Fatalf("restored selection = %+v %v %v, want %+v", sel, ok, err, saved)
	}
	if got, err := restored.ServerDefaultTheme(ctx); err != nil || got != def {
		t.Fatalf("restored default = %+v, %v; want %+v", got, err, def)
	}
}
