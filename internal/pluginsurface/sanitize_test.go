package pluginsurface

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestValidateActionInput(t *testing.T) {
	if err := ValidateActionInput("search", "submit-item", json.RawMessage(`{"id":"1"}`), "Optional note"); err != nil {
		t.Fatalf("valid action input failed: %v", err)
	}
	for _, tc := range []struct {
		name    string
		surface string
		action  string
		payload json.RawMessage
		note    string
	}{
		{"bad surface", "Search_Bad", "submit", nil, ""},
		{"bad action", "search", "bad/action", nil, ""},
		{"oversize payload", "search", "submit", json.RawMessage(strings.Repeat("a", MaxActionPayloadBytes+1)), ""},
		{"invalid json", "search", "submit", json.RawMessage(`{invalid`), ""},
		{"oversize note", "search", "submit", nil, strings.Repeat("n", MaxActionNoteRunes+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateActionInput(tc.surface, tc.action, tc.payload, tc.note); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("ValidateActionInput err = %v, want ErrInvalidInput", err)
			}
		})
	}
}

func TestSanitizeQueryResponseCapsMarkupMediaAndURLs(t *testing.T) {
	manyItems := make([]SurfaceItem, 0, MaxSurfaceItems+10)
	for i := range MaxSurfaceItems + 10 {
		manyItems = append(manyItems, SurfaceItem{
			ID:          "item-" + string(rune('a'+i%26)),
			Title:       "<b>Safe Title</b>",
			Subtitle:    "<script>alert(1)</script>Subtitle",
			Description: strings.Repeat("x", MaxBodyRunes+50),
			ImageURL:    "javascript:alert(1)",
			BadgeLabel:  "<i>Queued</i>",
			BadgeTone:   "neon-pink",
			MediaID:     "../etc/passwd",
			Meta:        make([]MetaField, MaxMetaFields+3),
			Actions: []ItemAction{
				{ID: "run", Label: "<b>Run</b>", Tone: "primary", Payload: json.RawMessage(`{"k":"v"}`)},
				{ID: "bad/id", Label: "Skip"},
				{ID: "del", Label: "Remove", Tone: "danger"},
				{ID: "extra-1", Label: "1", Tone: "unknown"},
				{ID: "extra-2", Label: "2"},
				{ID: "extra-3", Label: "3"},
			},
		})
	}
	manyItems[0].ImageURL = "/api/v1/media/media_123-abc/poster.jpg"
	manyItems[0].MediaID = "media_123-abc"
	manyItems[0].Meta = []MetaField{
		{Label: "Year", Value: "2024"},
		{Label: "", Value: "ignored"},
	}

	count5 := 5
	negCount := -2
	raw := QueryResponse{
		Title:             "<h1>Plugin Results</h1>",
		Subtitle:          "<script>x</script>Filtered matches",
		EmptyMessage:      "<p>Nothing found</p>",
		WorkflowSurfaceID: "workflow-queue",
		ActiveFilter:      "all",
		NextCursor:        "<b>cursor</b>\n_page=2",
		Filters: []FilterOption{
			{ID: "all", Label: "<b>All</b>", Count: &count5},
			{ID: "ignored", Label: "Neg", Count: &negCount},
			{ID: "bad/id", Label: "Skip"},
		},
		HeaderToggles: []HeaderToggle{
			{ID: "require_approval", Label: "<b>Gate</b>", Checked: true, ActionID: "set-policy", Payload: json.RawMessage(`{"enabled":true}`)},
			{ID: "bad", Label: "NoAction", ActionID: "Bad!"},
		},
		HeaderActions: []ItemAction{
			{ID: "refresh", Label: "Refresh", Style: "primary", PromptPlaceholder: "<i>Why?</i>", Params: json.RawMessage(`{"all":true}`)},
		},
		Items: manyItems,
	}

	got := SanitizeQueryResponse(raw)
	if got.Title != "Plugin Results" || got.Subtitle != "xFiltered matches" || got.EmptyMessage != "Nothing found" {
		t.Fatalf("markup not stripped: %+v", got)
	}
	if got.WorkflowSurfaceID != "workflow-queue" || got.ActiveFilter != "all" || got.NextCursor != "cursor_page=2" {
		t.Fatalf("query metadata = workflow=%q activeFilter=%q nextCursor=%q", got.WorkflowSurfaceID, got.ActiveFilter, got.NextCursor)
	}
	if len(got.Filters) != 2 || got.Filters[0].Label != "All" || got.Filters[0].Count == nil || *got.Filters[0].Count != 5 || got.Filters[1].Count != nil {
		t.Fatalf("filters = %+v", got.Filters)
	}
	if len(got.HeaderToggles) != 1 || got.HeaderToggles[0].Label != "Gate" {
		t.Fatalf("headerToggles = %+v", got.HeaderToggles)
	}
	if len(got.HeaderActions) != 1 || got.HeaderActions[0].Tone != ActionTonePrimary || got.HeaderActions[0].Style != ActionTonePrimary || got.HeaderActions[0].PromptPlaceholder != "Why?" || string(got.HeaderActions[0].Payload) != `{"all":true}` || string(got.HeaderActions[0].Params) != `{"all":true}` {
		t.Fatalf("headerActions = %+v", got.HeaderActions)
	}
	if len(got.Items) != MaxSurfaceItems {
		t.Fatalf("items len = %d, want %d", len(got.Items), MaxSurfaceItems)
	}
	first := got.Items[0]
	if first.Title != "Safe Title" || first.ImageURL != "/api/v1/media/media_123-abc/poster.jpg" || first.MediaID != "media_123-abc" {
		t.Fatalf("first item sanitized badly: %+v", first)
	}
	if first.BadgeLabel != "Queued" || first.Badge != "Queued" {
		t.Fatalf("badge mirror failed: %+v", first)
	}
	if first.BadgeTone != BadgeToneNeutral || len([]rune(first.Description)) != MaxBodyRunes {
		t.Fatalf("badgeTone=%q descLen=%d", first.BadgeTone, len([]rune(first.Description)))
	}
	if len(first.Actions) != MaxItemActions || first.Actions[0].Style != ActionTonePrimary || string(first.Actions[0].Params) != `{"k":"v"}` {
		t.Fatalf("first actions = %+v (want %d)", first.Actions, MaxItemActions)
	}
	if got.Items[1].ImageURL != "" || got.Items[1].MediaID != "" {
		t.Fatalf("unsafe imageURL/mediaID leaked on item[1]: %+v", got.Items[1])
	}

	badgeFallback := SanitizeSurfaceItem(SurfaceItem{Title: "Card", Badge: "<b>New</b>", BadgeTone: BadgeToneSuccess})
	if badgeFallback.BadgeLabel != "New" || badgeFallback.Badge != "New" || badgeFallback.BadgeTone != BadgeToneSuccess {
		t.Fatalf("badge fallback mirror = %+v", badgeFallback)
	}
	badFilter := SanitizeQueryResponse(QueryResponse{ActiveFilter: "../bad"})
	if badFilter.ActiveFilter != "" {
		t.Fatalf("unsafe activeFilter accepted: %q", badFilter.ActiveFilter)
	}
}

func TestSanitizeActionResponseAndHelpers(t *testing.T) {
	if SanitizeImageURL("https://user:pass@example.com/a.jpg") != "" {
		t.Fatal("URL with userinfo accepted")
	}
	if SanitizeImageURL("data:text/html,<script>") != "" {
		t.Fatal("data URI accepted")
	}
	if SanitizeImageURL("http://192.168.1.50:8989/MediaCover/1/poster.jpg") != "" {
		t.Fatal("raw external HTTP image URL accepted")
	}
	if SanitizeImageURL("https://img.example.test/poster.jpg") != "" {
		t.Fatal("raw external HTTPS image URL accepted")
	}
	if SanitizeImageURL("//evil.example.com/poster.jpg") != "" {
		t.Fatal("protocol-relative image URL accepted")
	}
	for _, encoded := range []string{
		"/%2e%2e/admin",
		"/%2E%2E/admin",
		"/%2f/evil.com",
		"/%2F/evil.com",
		"/%5cevil.com",
		"/%5Cevil.com",
	} {
		if SanitizeImageURL(encoded) != "" {
			t.Fatalf("encoded traversal/redirect image URL %q accepted", encoded)
		}
	}
	if SanitizeImageURL("/api/v1/media/123/poster.jpg") != "/api/v1/media/123/poster.jpg" {
		t.Fatal("valid same-origin relative image URL rejected")
	}
	if SanitizeMediaID("..foo") != "" || SanitizeMediaID("a/b") != "" {
		t.Fatal("unsafe media ID accepted")
	}
	for _, tone := range []string{BadgeToneAccent, BadgeToneSuccess, BadgeToneWarning, BadgeToneDanger} {
		if SanitizeBadgeTone(tone) != tone {
			t.Fatalf("badge tone %q not preserved", tone)
		}
	}

	resp := SanitizeActionResponse(ActionResponse{
		OK:      true,
		Message: "<b>Done</b>",
		Refresh: true,
		MediaID: "media_ok-1",
		Payload: json.RawMessage(`{"status":"ok"}`),
		Item: &SurfaceItem{
			ID:         "it-1",
			Title:      "Item",
			BadgeLabel: "Pending",
			BadgeTone:  "warning",
			Actions:    []ItemAction{{ID: "cancel", Label: "Cancel", Tone: "danger"}},
		},
	})
	if !resp.OK || resp.Message != "Done" || !resp.Refresh || resp.MediaID != "media_ok-1" || string(resp.Payload) != `{"status":"ok"}` || resp.Item == nil || resp.Item.BadgeTone != BadgeToneWarning {
		t.Fatalf("SanitizeActionResponse = %+v", resp)
	}

	unsafeResp := SanitizeActionResponse(ActionResponse{
		OK:      true,
		MediaID: "../bad",
		Payload: json.RawMessage(`{invalid`),
	})
	if unsafeResp.MediaID != "" || len(unsafeResp.Payload) != 0 {
		t.Fatalf("unsafe ActionResponse fields survived: %+v", unsafeResp)
	}
}

func TestSanitizeRequestsAndEntityDetailPlacement(t *testing.T) {
	if PlacementEntityDetail != "entity-detail" {
		t.Fatalf("PlacementEntityDetail = %q, want entity-detail", PlacementEntityDetail)
	}
	if SanitizeID("ent_42-a:1") != "ent_42-a:1" || SanitizeID("../escape") != "" || SanitizeID("bad/id") != "" {
		t.Fatal("SanitizeID failed safety check")
	}

	q := SanitizeQueryRequest(QueryRequest{
		SurfaceID: " detail-panel ",
		Query:     "  alpha ",
		Filter:    " all ",
		MediaID:   " media_101 ",
		EntityID:  " entity_202 ",
	})
	if q.SurfaceID != "detail-panel" || q.MediaID != "media_101" || q.EntityID != "entity_202" {
		t.Fatalf("SanitizeQueryRequest valid = %+v", q)
	}
	qBad := SanitizeQueryRequest(QueryRequest{
		SurfaceID: "detail-panel",
		MediaID:   "../secret",
		EntityID:  "bad/entity",
	})
	if qBad.MediaID != "" || qBad.EntityID != "" {
		t.Fatalf("SanitizeQueryRequest leaked unsafe IDs: %+v", qBad)
	}

	a := SanitizeActionRequest(ActionRequest{
		SurfaceID: " detail-panel ",
		ActionID:  " sync-item ",
		MediaID:   "media_101",
		EntityID:  "entity_202",
		Note:      " hello ",
	})
	if a.SurfaceID != "detail-panel" || a.ActionID != "sync-item" || a.MediaID != "media_101" || a.EntityID != "entity_202" || a.Note != "hello" {
		t.Fatalf("SanitizeActionRequest valid = %+v", a)
	}
	aBad := SanitizeActionRequest(ActionRequest{
		SurfaceID: "detail-panel",
		ActionID:  "sync-item",
		MediaID:   "a/b",
		EntityID:  "../evil",
	})
	if aBad.MediaID != "" || aBad.EntityID != "" {
		t.Fatalf("SanitizeActionRequest leaked unsafe IDs: %+v", aBad)
	}
}
