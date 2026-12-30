package graph

import (
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestGraphResolvesLegacyFamilyArchiveAlias(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	openManagerAdminSession(t, st)
	registry, err := newTestPluginRegistry([]plugin.Bundle{{
		ID:          "archive",
		Version:     "0.2.0",
		DisplayName: plugin.L("Archive"),
		MediaLabel:  plugin.L("Video"),
		Layouts:     []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
		ConfigFields: []plugin.ConfigFieldSpec{
			{Name: "mode", Type: "text", Label: plugin.L("Mode"), Default: "local"},
		},
	}})
	if err != nil {
		t.Fatalf("newTestPluginRegistry: %v", err)
	}
	handler := NewHandler(
		manifest.NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, registry),
		auth.NewService(st),
		st,
		registry,
	)

	data, errs := post(t, handler,
		`{"query":"mutation($title:String!,$pluginID:String){ createLibrary(title:$title, pluginID:$pluginID){ id title pluginID } }","variables":{"title":"Memories","pluginID":"familyarchive"}}`,
		authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("createLibrary(familyarchive) errors = %#v", errs)
	}
	var created CreatedLibraryInfo
	mustUnmarshal(t, data["createLibrary"], &created)
	if created.PluginID == nil || *created.PluginID != "archive" {
		t.Fatalf("created.PluginID = %v, want archive", created.PluginID)
	}

	data, errs = post(t, handler,
		`{"query":"mutation($pluginID:String!,$values:JSON!){ setPluginConfig(pluginID:$pluginID, values:$values){ plugins { id config { name value } } } }","variables":{"pluginID":"familyarchive","values":{"mode":"custom"}}}`,
		authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("setPluginConfig(familyarchive) errors = %#v", errs)
	}
	var cfg ConsoleConfigInfo
	mustUnmarshal(t, data["setPluginConfig"], &cfg)
	if len(cfg.Plugins) != 1 || cfg.Plugins[0].ID != "archive" || len(cfg.Plugins[0].Config) != 1 || cfg.Plugins[0].Config[0].Value != "custom" {
		t.Fatalf("setPluginConfig result = %#v, want archive mode=custom", cfg.Plugins)
	}

	data, errs = post(t, handler,
		`{"query":"mutation($pluginID:String!,$active:Boolean!){ setPluginActive(pluginID:$pluginID, active:$active){ plugins { id active } } }","variables":{"pluginID":"familyarchive","active":false}}`,
		authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("setPluginActive(familyarchive) errors = %#v", errs)
	}
	mustUnmarshal(t, data["setPluginActive"], &cfg)
	if len(cfg.Plugins) != 1 || cfg.Plugins[0].ID != "archive" || cfg.Plugins[0].Active {
		t.Fatalf("setPluginActive result = %#v, want archive active=false", cfg.Plugins)
	}
}
