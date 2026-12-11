//go:build !beamfall_appstore

package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	sdk "github.com/beamfall/plugin-sdk"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func newLiveTypeTestHandler(t *testing.T, st *store.Store, configs LiveSourceConfigStore) *Handler {
	t.Helper()
	registry, err := newTestPluginRegistry([]plugin.Bundle{{
		ID:                 liveTestPluginID,
		Version:            "1.0.0",
		DisplayName:        plugin.L("Airwaves"),
		MediaLabel:         plugin.L("Channel"),
		MediaClasses:       []string{"video"},
		FeatureEligibility: []string{plugin.FeatureLiveSource},
		Layouts:            []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		LibraryTypes: []sdk.LibraryTypeSpec{{
			ID:          "live",
			DisplayName: plugin.L("Live"),
			Description: plugin.L("Watch channels from a playlist."),
			Icon:        "broadcast",
			Group:       "remote",
			Setup: sdk.LibrarySetupSpec{
				Kind: sdk.LibrarySetupProvider,
				Fields: []sdk.LibrarySetupField{
					{Name: "playlist", Type: sdk.SetupFieldURL, Label: plugin.L("Playlist"), Required: true, Secret: true},
					{Name: "guide", Type: sdk.SetupFieldURL, Label: plugin.L("Guide"), Secret: true},
					{Name: "headers", Type: sdk.SetupFieldHeaderList, Label: plugin.L("Headers"), Advanced: true},
					{Name: "groups", Type: sdk.SetupFieldTextList, Label: plugin.L("Groups"), Advanced: true},
				},
			},
		}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(
		manifest.NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, nil),
		auth.NewService(st),
		st,
		registry,
	)
	h.liveSourceConfigs = configs
	return h
}

func liveSetup(playlist string, headers []map[string]string) []map[string]any {
	return []map[string]any{
		{"name": "playlist", "value": playlist},
		{"name": "guide", "value": "https://guide.example/guide.xml"},
		{"name": "headers", "headers": headers},
		{"name": "groups", "values": []string{"News", "Sports"}},
	}
}

func TestCreateLiveProviderLibraryStoresSetupAndNeverEchoes(t *testing.T) {
	st := storetest.Open(t)
	openManagerAdminSession(t, st)
	configs := &fakeLiveSourceConfigs{}
	h := newLiveTypeTestHandler(t, st, configs)
	body, resp := rawGraph(t, h, authorizeManager, createTypedLibrary, map[string]any{
		"title":       "Live",
		"pluginID":    liveTestPluginID,
		"libraryType": "live",
		"setup":       liveSetup("https://lineup.example/"+liveTestSecretWord+".m3u", []map[string]string{{"name": "Authorization", "value": "Bearer " + liveTestSecretWord}}),
	})
	if len(resp.Errors) != 0 {
		t.Fatalf("errors = %+v", resp.Errors)
	}
	if strings.Contains(body, liveTestSecretWord) {
		t.Fatalf("response echoed a secret: %s", body)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp.Data["createLibrary"], &created); err != nil {
		t.Fatal(err)
	}
	saved, ok := configs.saved[store.LibraryID(created.ID)]
	if !ok {
		t.Fatalf("no live source config saved for %s", created.ID)
	}
	if !strings.Contains(saved.PlaylistURL, liveTestSecretWord) || saved.GuideURL != "https://guide.example/guide.xml" {
		t.Fatalf("saved locators do not match the setup")
	}
	if len(saved.Headers) != 1 || saved.Headers[0].Name != "Authorization" || len(saved.Groups) != 2 {
		t.Fatalf("saved headers/groups: %d headers, %d groups", len(saved.Headers), len(saved.Groups))
	}
}

func TestCreateLiveProviderLibraryRefusesBadHeadersBeforeCreate(t *testing.T) {
	st := storetest.Open(t)
	openManagerAdminSession(t, st)
	configs := &fakeLiveSourceConfigs{}
	h := newLiveTypeTestHandler(t, st, configs)
	before := countLibraries(t, st)
	body, resp := rawGraph(t, h, authorizeManager, createTypedLibrary, map[string]any{
		"title":       "Live",
		"pluginID":    liveTestPluginID,
		"libraryType": "live",
		"setup": liveSetup("https://lineup.example/list.m3u", []map[string]string{
			{"name": "X-Key", "value": liveTestSecretWord},
			{"name": "x-key", "value": liveTestSecretWord},
		}),
	})
	if len(resp.Errors) == 0 || !strings.HasPrefix(resp.Errors[0].Message, "library setup refused: headers") {
		t.Fatalf("errors = %+v", resp.Errors)
	}
	if strings.Contains(body, liveTestSecretWord) {
		t.Fatalf("response echoed a secret: %s", body)
	}
	if countLibraries(t, st) != before || len(configs.saved) != 0 {
		t.Fatal("a refused provider setup must create and save nothing")
	}
}

func TestCreateLiveProviderLibraryRollsBackWhenSaveFails(t *testing.T) {
	st := storetest.Open(t)
	openManagerAdminSession(t, st)
	configs := &fakeLiveSourceConfigs{setErr: errors.New("keychain locked: " + liveTestSecretWord)}
	h := newLiveTypeTestHandler(t, st, configs)
	before := countLibraries(t, st)
	body, resp := rawGraph(t, h, authorizeManager, createTypedLibrary, map[string]any{
		"title":       "Live",
		"pluginID":    liveTestPluginID,
		"libraryType": "live",
		"setup":       liveSetup("https://lineup.example/list.m3u", nil),
	})
	if len(resp.Errors) == 0 || resp.Errors[0].Message != "live source configuration could not be saved" {
		t.Fatalf("errors = %+v", resp.Errors)
	}
	if strings.Contains(body, liveTestSecretWord) {
		t.Fatalf("response echoed the store error: %s", body)
	}
	if after := countLibraries(t, st); after != before {
		t.Fatalf("libraries = %d, want %d: a failed save must soft-delete the new Library", after, before)
	}
}

// TestLiveProviderSetupSecretsStayOutOfLogsAndAudit proves setup values are
// write-only beyond the response: neither a saved nor a refused-at-save
// provider setup puts a secret in the logs or the activity log (CORE-4019).
func TestLiveProviderSetupSecretsStayOutOfLogsAndAudit(t *testing.T) {
	var logs bytes.Buffer
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(oldLogger)

	for _, saveErr := range []error{nil, errors.New("keychain locked: " + liveTestSecretWord)} {
		st := storetest.Open(t)
		openManagerAdminSession(t, st)
		h := newLiveTypeTestHandler(t, st, &fakeLiveSourceConfigs{setErr: saveErr})
		rawGraph(t, h, authorizeManager, createTypedLibrary, map[string]any{
			"title":       "Live",
			"pluginID":    liveTestPluginID,
			"libraryType": "live",
			"setup":       liveSetup("https://lineup.example/"+liveTestSecretWord+".m3u", []map[string]string{{"name": "Authorization", "value": "Bearer " + liveTestSecretWord}}),
		})
		entries, err := st.ActivityEntries(context.Background(), store.ActivityQuery{Limit: 500, IncludeMutationLifecycle: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) == 0 {
			t.Fatalf("save error %v: no activity recorded, so the audit check proves nothing", saveErr)
		}
		audit, err := json.Marshal(entries)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(audit), liveTestSecretWord) {
			t.Fatalf("save error %v: activity log carries a setup secret: %s", saveErr, audit)
		}
	}
	if strings.Contains(logs.String(), liveTestSecretWord) {
		t.Fatalf("logs carry a setup secret: %s", logs.String())
	}
}
