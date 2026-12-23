package wasmrt

import (
	"encoding/json"
	"testing"
	"time"

	sdk "github.com/beamfall/plugin-sdk"
)

func TestCapabilityForOperationNewOps(t *testing.T) {
	tests := []struct {
		op      string
		wantCap string
	}{
		{op: OpWriteSidecar, wantCap: "write-metadata"},
		{op: OpValidateLibrarySetup, wantCap: "library-setup"},
		{op: OpApplyLibrarySetup, wantCap: "library-setup"},
		{op: OpLiveLineup, wantCap: "live-source"},
		{op: OpLiveSchedule, wantCap: "live-source"},
		{op: OpLiveResolve, wantCap: "live-source"},
	}
	for _, tc := range tests {
		got, err := CapabilityForOperation(tc.op)
		if err != nil {
			t.Fatalf("CapabilityForOperation(%q) unexpected error: %v", tc.op, err)
		}
		if got != tc.wantCap {
			t.Fatalf("CapabilityForOperation(%q) = %q, want %q", tc.op, got, tc.wantCap)
		}
	}
	if _, err := CapabilityForOperation("nonexistent_op"); err == nil {
		t.Fatal("CapabilityForOperation(nonexistent_op) = nil, want error")
	}
}

func TestProtocolNewOpPayloadsRoundTrip(t *testing.T) {
	assertRoundTrip := func(name string, in any, out any) {
		t.Helper()
		raw, err := json.Marshal(in)
		if err != nil {
			t.Fatalf("%s marshal: %v", name, err)
		}
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("%s unmarshal: %v", name, err)
		}
	}

	var writeReq WriteSidecarRequest
	assertRoundTrip("WriteSidecarRequest", WriteSidecarRequest{
		MediaID:     "media-1",
		Path:        "/library/movie.mkv",
		SidecarPath: "/library/movie.nfo",
		Format:      "nfo",
		Fields:      map[string]any{"title": "Example"},
	}, &writeReq)
	if writeReq.Path != "/library/movie.mkv" || writeReq.Format != "nfo" {
		t.Fatalf("WriteSidecarRequest round-trip mismatch: %+v", writeReq)
	}

	var writeResp WriteSidecarResponse
	assertRoundTrip("WriteSidecarResponse", WriteSidecarResponse{
		OK:      true,
		Content: "<movie><title>Example</title></movie>",
		Format:  "nfo",
	}, &writeResp)
	if !writeResp.OK || writeResp.Content == "" {
		t.Fatalf("WriteSidecarResponse round-trip mismatch: %+v", writeResp)
	}

	var valReq ValidateLibrarySetupRequest
	assertRoundTrip("ValidateLibrarySetupRequest", ValidateLibrarySetupRequest{
		TypeID:  "live-tv",
		Folders: []string{"/media/live"},
		Values: []LibrarySetupFieldInput{
			{
				Name:    "headers",
				Headers: []LibrarySetupHeaderInput{{Name: "Authorization", Value: "Bearer tok"}},
			},
		},
	}, &valReq)
	if valReq.TypeID != "live-tv" || len(valReq.Values) != 1 || len(valReq.Values[0].Headers) != 1 {
		t.Fatalf("ValidateLibrarySetupRequest round-trip mismatch: %+v", valReq)
	}

	var valResp ValidateLibrarySetupResponse
	assertRoundTrip("ValidateLibrarySetupResponse", ValidateLibrarySetupResponse{
		Refusals: []LibrarySetupRefusal{{Field: "headers", Index: 0, Code: sdk.SetupRefusalRejected}},
	}, &valResp)
	if len(valResp.Refusals) != 1 || valResp.Refusals[0].Code != sdk.SetupRefusalRejected {
		t.Fatalf("ValidateLibrarySetupResponse round-trip mismatch: %+v", valResp)
	}

	var applyReq ApplyLibrarySetupRequest
	assertRoundTrip("ApplyLibrarySetupRequest", ApplyLibrarySetupRequest{
		LibraryID: "lib-1",
		TypeID:    "live-tv",
		Values:    []LibrarySetupFieldInput{{Name: "region", Value: "us"}},
	}, &applyReq)
	if applyReq.LibraryID != "lib-1" || applyReq.TypeID != "live-tv" {
		t.Fatalf("ApplyLibrarySetupRequest round-trip mismatch: %+v", applyReq)
	}

	var applyResp ApplyLibrarySetupResponse
	assertRoundTrip("ApplyLibrarySetupResponse", ApplyLibrarySetupResponse{
		Applied: true,
		Summary: "configured",
	}, &applyResp)
	if !applyResp.Applied || applyResp.Summary != "configured" {
		t.Fatalf("ApplyLibrarySetupResponse round-trip mismatch: %+v", applyResp)
	}

	var lineupReq LiveLineupRequest
	assertRoundTrip("LiveLineupRequest", LiveLineupRequest{LibraryID: "lib-live"}, &lineupReq)
	if lineupReq.LibraryID != "lib-live" {
		t.Fatalf("LiveLineupRequest round-trip mismatch: %+v", lineupReq)
	}

	var lineupResp LiveLineupResponse
	assertRoundTrip("LiveLineupResponse", LiveLineupResponse{
		Sources: []sdk.LiveSource{{Key: "ch-1", Number: "1", Title: "News", Locator: "feed-1"}},
	}, &lineupResp)
	if len(lineupResp.Sources) != 1 || lineupResp.Sources[0].Key != "ch-1" {
		t.Fatalf("LiveLineupResponse round-trip mismatch: %+v", lineupResp)
	}

	now := time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)
	var schedReq LiveScheduleRequest
	assertRoundTrip("LiveScheduleRequest", LiveScheduleRequest{
		LibraryID: "lib-live",
		From:      now,
		To:        now.Add(2 * time.Hour),
	}, &schedReq)
	if !schedReq.From.Equal(now) || !schedReq.To.Equal(now.Add(2*time.Hour)) {
		t.Fatalf("LiveScheduleRequest round-trip mismatch: %+v", schedReq)
	}

	var schedResp LiveScheduleResponse
	assertRoundTrip("LiveScheduleResponse", LiveScheduleResponse{
		Slots: []sdk.ScheduleSlot{{SourceKey: "ch-1", Start: now, End: now.Add(time.Hour), Title: "Evening"}},
	}, &schedResp)
	if len(schedResp.Slots) != 1 || schedResp.Slots[0].Title != "Evening" {
		t.Fatalf("LiveScheduleResponse round-trip mismatch: %+v", schedResp)
	}

	var resolveReq LiveResolveRequest
	assertRoundTrip("LiveResolveRequest", LiveResolveRequest{
		LibraryID: "lib-live",
		Locator:   "feed-1",
	}, &resolveReq)
	if resolveReq.Locator != "feed-1" {
		t.Fatalf("LiveResolveRequest round-trip mismatch: %+v", resolveReq)
	}

	var resolveResp LiveResolveResponse
	assertRoundTrip("LiveResolveResponse", LiveResolveResponse{
		URL:     "https://origin.example.com/stream.m3u8",
		Headers: []LiveOriginHeader{{Name: "Authorization", Value: "Bearer secret"}},
	}, &resolveResp)
	if resolveResp.URL != "https://origin.example.com/stream.m3u8" || len(resolveResp.Headers) != 1 {
		t.Fatalf("LiveResolveResponse round-trip mismatch: %+v", resolveResp)
	}
}
