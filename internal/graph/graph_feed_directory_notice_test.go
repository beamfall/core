package graph

import (
	"context"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store/storetest"
)

type noticingFeedSearcher struct{ notices []FeedDirectoryNotice }

func (noticingFeedSearcher) SearchFeeds(context.Context, string) ([]FeedSearchResult, error) {
	return nil, nil
}

func (s noticingFeedSearcher) DirectoryNotices() []FeedDirectoryNotice { return s.notices }

// TestPluginStatusShowsFeedDirectoryNotice proves a revoked or rate-limited
// directory key reaches the Manager as a status row of its own plugin only
// (CORE-3005).
func TestPluginStatusShowsFeedDirectoryNotice(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newConsoleHandler(t, st)
	openManagerAdminSession(t, st)
	handler.SetFeedSearcher(noticingFeedSearcher{notices: []FeedDirectoryNotice{
		{PluginID: "demo", ID: "directory-podcast-index", Label: plugin.L("Podcast Index"), State: "degraded", Detail: "Key rejected"},
		{PluginID: "other", ID: "directory-elsewhere", Label: plugin.L("Elsewhere"), State: "degraded"},
	}})

	data, errs := post(t, handler, `{"query":"query { consoleConfig { plugins { id status { id state detail } } } }"}`, authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("consoleConfig errors = %#v", errs)
	}
	var cfg ConsoleConfigInfo
	mustUnmarshal(t, data["consoleConfig"], &cfg)
	var saw bool
	for _, p := range cfg.Plugins {
		for _, status := range p.Status {
			if status.ID == "directory-elsewhere" {
				t.Fatalf("plugin %s shows another plugin's notice: %#v", p.ID, status)
			}
			if status.ID == "directory-podcast-index" {
				if p.ID != "demo" || status.State != "degraded" || !strings.Contains(status.Detail, "rejected") {
					t.Fatalf("plugin %s notice = %#v", p.ID, status)
				}
				saw = true
			}
		}
	}
	if !saw {
		t.Fatalf("plugins = %#v, want the demo directory notice", cfg.Plugins)
	}
}
