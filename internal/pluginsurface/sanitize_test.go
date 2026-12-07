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
	manyItems[0].ImageURL = "https://img.example.test/poster.jpg"
	manyItems[0].MediaID = "media_123-abc"
	manyItems[0].Meta = []MetaField{
		{Label: "Year", Value: "2024"},
		{Label: "", Value: "ignored"},
	}

	raw := QueryResponse{
		Title:             "<h1>Plugin Results</h1>",
		EmptyMessage:      "<p>Nothing found</p>",
		WorkflowSurfaceID: "workflow-queue",
		Filters: []FilterOption{
			{ID: "all", Label: "<b>All</b>"},
			{ID: "bad/id", Label: "Skip"},
		},
		HeaderToggles: []HeaderToggle{
			{ID: "require_approval", Label: "<b>Gate</b>", Checked: true, ActionID: "set-policy", Payload: json.RawMessage(`{"enabled":true}`)},
			{ID: "bad", Label: "NoAction", ActionID: "Bad!"},
		},
		HeaderActions: []ItemAction{
			{ID: "refresh", Label: "Refresh", Tone: "default"},
		},
		Items: manyItems,
	}

	got := SanitizeQueryResponse(raw)
	if got.Title != "Plugin Results" || got.EmptyMessage != "Nothing found" {
		t.Fatalf("markup not stripped: %+v", got)
	}
	if got.WorkflowSurfaceID != "workflow-queue" {
		t.Fatalf("workflowSurfaceID = %q", got.WorkflowSurfaceID)
	}
	if len(got.Filters) != 1 || got.Filters[0].Label != "All" {
		t.Fatalf("filters = %+v", got.Filters)
	}
	if len(got.HeaderToggles) != 1 || got.HeaderToggles[0].Label != "Gate" {
		t.Fatalf("headerToggles = %+v", got.HeaderToggles)
	}
	if len(got.HeaderActions) != 1 {
		t.Fatalf("headerActions = %+v", got.HeaderActions)
	}
	if len(got.Items) != MaxSurfaceItems {
		t.Fatalf("items len = %d, want %d", len(got.Items), MaxSurfaceItems)
	}
	first := got.Items[0]
	if first.Title != "Safe Title" || first.ImageURL != "https://img.example.test/poster.jpg" || first.MediaID != "media_123-abc" {
		t.Fatalf("first item sanitized badly: %+v", first)
	}
	if first.BadgeTone != BadgeToneNeutral || len([]rune(first.Description)) != MaxBodyRunes {
		t.Fatalf("badgeTone=%q descLen=%d", first.BadgeTone, len([]rune(first.Description)))
	}
	if len(first.Actions) != MaxItemActions {
		t.Fatalf("first actions = %+v (want %d)", first.Actions, MaxItemActions)
	}
	if got.Items[1].ImageURL != "" || got.Items[1].MediaID != "" {
		t.Fatalf("unsafe imageURL/mediaID leaked on item[1]: %+v", got.Items[1])
	}
}

func TestSanitizeActionResponseAndHelpers(t *testing.T) {
	if SanitizeImageURL("https://user:pass@example.com/a.jpg") != "" {
		t.Fatal("URL with userinfo accepted")
	}
	if SanitizeImageURL("data:text/html,<script>") != "" {
		t.Fatal("data URI accepted")
	}
	if SanitizeImageURL("http://192.168.1.50:8989/MediaCover/1/poster.jpg") == "" {
		t.Fatal("valid LAN HTTP image URL rejected")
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
		Item: &SurfaceItem{
			ID:         "it-1",
			Title:      "Item",
			BadgeLabel: "Pending",
			BadgeTone:  "warning",
			Actions:    []ItemAction{{ID: "cancel", Label: "Cancel", Tone: "danger"}},
		},
	})
	if !resp.OK || resp.Message != "Done" || !resp.Refresh || resp.Item == nil || resp.Item.BadgeTone != BadgeToneWarning {
		t.Fatalf("SanitizeActionResponse = %+v", resp)
	}
}
