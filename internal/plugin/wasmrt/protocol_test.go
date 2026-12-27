package wasmrt

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/plugin"
	sdk "github.com/beamfall/plugin-sdk"
	"github.com/beamfall/plugin-sdk/wasmguest/abiv1"
)

func TestCapabilityForOperationNewOps(t *testing.T) {
	tests := []struct {
		op      string
		abiv1Op string
		wantCap string
	}{
		{op: OpWriteSidecar, abiv1Op: abiv1.OpWriteSidecar, wantCap: "write-metadata"},
		{op: OpValidateLibrarySetup, abiv1Op: abiv1.OpValidateLibrarySetup, wantCap: "library-setup"},
		{op: OpApplyLibrarySetup, abiv1Op: abiv1.OpApplyLibrarySetup, wantCap: "library-setup"},
		{op: OpLiveLineup, abiv1Op: abiv1.OpLiveLineup, wantCap: "live-source"},
		{op: OpLiveSchedule, abiv1Op: abiv1.OpLiveSchedule, wantCap: "live-source"},
		{op: OpLiveResolve, abiv1Op: abiv1.OpLiveResolve, wantCap: "live-source"},
		{op: OpScrobbleSubmit, abiv1Op: abiv1.OpScrobbleSubmit, wantCap: "scrobble"},
		{op: OpImportItems, abiv1Op: abiv1.OpImportItems, wantCap: "importer"},
	}
	for _, tc := range tests {
		if tc.op != tc.abiv1Op {
			t.Fatalf("op %q != abiv1 op %q", tc.op, tc.abiv1Op)
		}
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

func assertABIV1RoundTrip[HostT, GuestT any](t *testing.T, name, canonicalJSON string) {
	t.Helper()
	var hostVal HostT
	if err := json.Unmarshal([]byte(canonicalJSON), &hostVal); err != nil {
		t.Fatalf("%s host unmarshal: %v", name, err)
	}
	hostBytes, err := json.Marshal(hostVal)
	if err != nil {
		t.Fatalf("%s host marshal: %v", name, err)
	}
	var guestVal GuestT
	if err := json.Unmarshal(hostBytes, &guestVal); err != nil {
		t.Fatalf("%s guest unmarshal: %v", name, err)
	}
	guestBytes, err := json.Marshal(guestVal)
	if err != nil {
		t.Fatalf("%s guest marshal: %v", name, err)
	}
	var wantAny, gotAny any
	if err := json.Unmarshal([]byte(canonicalJSON), &wantAny); err != nil {
		t.Fatalf("%s want unmarshal: %v", name, err)
	}
	if err := json.Unmarshal(guestBytes, &gotAny); err != nil {
		t.Fatalf("%s got unmarshal: %v", name, err)
	}
	if !reflect.DeepEqual(gotAny, wantAny) {
		t.Fatalf("%s wire mismatch:\n got: %s\nwant: %s", name, string(guestBytes), canonicalJSON)
	}
}

func TestProtocolNewOpsMatchABIV1(t *testing.T) {
	assertABIV1RoundTrip[WriteSidecarRequest, abiv1.WriteSidecarRequest](t, "WriteSidecarRequest", `{
		"mediaID": "m-1",
		"mediaClass": "video",
		"format": "nfo",
		"title": "Example",
		"year": 2025,
		"summary": "A film",
		"fields": {"studio": "Acme"},
		"externalIDs": {"imdb": "tt1234567"},
		"existingContent": "<movie/>",
		"locale": "en"
	}`)
	assertABIV1RoundTrip[WriteSidecarResponse, abiv1.WriteSidecarResponse](t, "WriteSidecarResponse", `{
		"filename": "movie.nfo",
		"contentType": "application/xml",
		"format": "nfo",
		"body": "<movie><title>Example</title></movie>"
	}`)
	assertABIV1RoundTrip[ValidateLibrarySetupRequest, abiv1.ValidateLibrarySetupRequest](t, "ValidateLibrarySetupRequest", `{
		"typeID": "live-tv",
		"input": {
			"folders": ["/media/live"],
			"values": [{"name": "headers", "headers": [{"name": "Authorization", "value": "Bearer tok"}]}]
		}
	}`)
	assertABIV1RoundTrip[ValidateLibrarySetupResponse, abiv1.ValidateLibrarySetupResponse](t, "ValidateLibrarySetupResponse", `{
		"refusals": [{"field": "headers", "index": 0, "code": "rejected"}]
	}`)
	assertABIV1RoundTrip[ApplyLibrarySetupRequest, abiv1.ApplyLibrarySetupRequest](t, "ApplyLibrarySetupRequest", `{
		"libraryID": "lib-1",
		"typeID": "live-tv",
		"input": {"values": [{"name": "region", "value": "us"}]}
	}`)
	assertABIV1RoundTrip[ApplyLibrarySetupResponse, abiv1.ApplyLibrarySetupResponse](t, "ApplyLibrarySetupResponse", `{
		"refused": [{"field": "region", "index": -1, "code": "invalid"}]
	}`)
	assertABIV1RoundTrip[LiveLineupRequest, abiv1.LiveLineupRequest](t, "LiveLineupRequest", `{"libraryID": "lib-live"}`)
	assertABIV1RoundTrip[LiveLineupResponse, abiv1.LiveLineupResponse](t, "LiveLineupResponse", `{
		"sources": [{"key": "ch-1", "number": "1", "title": "News", "locator": "feed-1", "maxTunes": 2}]
	}`)
	assertABIV1RoundTrip[LiveScheduleRequest, abiv1.LiveScheduleRequest](t, "LiveScheduleRequest", `{
		"libraryID": "lib-live",
		"window": {"from": "2026-12-23T18:00:00Z", "to": "2026-12-23T20:00:00Z"}
	}`)
	assertABIV1RoundTrip[LiveScheduleResponse, abiv1.LiveScheduleResponse](t, "LiveScheduleResponse", `{
		"slots": [{"sourceKey": "ch-1", "start": "2026-12-23T18:00:00Z", "end": "2026-12-23T19:00:00Z", "title": "Evening"}]
	}`)
	assertABIV1RoundTrip[LiveResolveRequest, abiv1.LiveResolveRequest](t, "LiveResolveRequest", `{
		"libraryID": "lib-live",
		"locator": "feed-1"
	}`)
	assertABIV1RoundTrip[LiveResolveResponse, abiv1.LiveResolveResponse](t, "LiveResolveResponse", `{
		"origin": {
			"url": "https://origin.example.test/stream.m3u8",
			"headers": [{"name": "Authorization", "value": "Bearer tok"}]
		}
	}`)
	assertABIV1RoundTrip[ScrobbleSubmitRequest, abiv1.ScrobbleSubmitRequest](t, "ScrobbleSubmitRequest", `{
		"service": "trakt",
		"event": {
			"profileID": "p-1",
			"mediaID": "m-42",
			"libraryID": "lib-1",
			"title": "Example Film",
			"year": 2025,
			"externalIDs": [{"scheme": "imdb", "value": "tt1234567"}],
			"music": {},
			"watchedAt": "2026-12-23T18:00:00Z"
		},
		"identity": {"scheme": "trakt", "value": "user-1"}
	}`)
	assertABIV1RoundTrip[ScrobbleSubmitResponse, abiv1.ScrobbleSubmitResponse](t, "ScrobbleSubmitResponse", `{
		"accepted": true,
		"message": "recorded"
	}`)
	assertABIV1RoundTrip[ImportItemsRequest, abiv1.ImportItemsRequest](t, "ImportItemsRequest", `{
		"importerID": "export-v1",
		"categories": ["watch-state", "ratings"],
		"cursor": "page-2"
	}`)
	assertABIV1RoundTrip[ImportItemsResponse, abiv1.ImportItemsResponse](t, "ImportItemsResponse", `{
		"items": [{"category": "watch-state", "title": "Imported Show", "year": 2024, "watched": true, "externalIDs": {"tmdb": "999"}}],
		"nextCursor": "page-3",
		"warnings": ["partial row"]
	}`)
}

func TestHostNewOpsCapabilityDenialAndValidation(t *testing.T) {
	ctx := t.Context()
	h, err := NewHost(ctx, HostOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close(context.Background()) }()

	// Load a valid module with zero capabilities so every new op fails with ErrCapabilityDenied.
	wasm := compileSamplePluginWASM(t)
	const id sdk.ID = "no-caps"
	if err := h.LoadModule(ctx, id, plugin.BFPManifest{
		PluginID:   string(id),
		Runtime:    plugin.BFPRuntimeWasmWASIV1,
		ABIVersion: plugin.BFPABIVersion,
	}, wasm); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		call func() error
	}{
		{"WriteSidecar", func() error {
			_, err := h.WriteSidecar(ctx, id, WriteSidecarRequest{MediaID: "m-1", Format: "nfo"})
			return err
		}},
		{"ValidateLibrarySetup", func() error {
			_, err := h.ValidateLibrarySetup(ctx, id, ValidateLibrarySetupRequest{TypeID: "live"})
			return err
		}},
		{"ApplyLibrarySetup", func() error {
			_, err := h.ApplyLibrarySetup(ctx, id, ApplyLibrarySetupRequest{LibraryID: "lib-1", TypeID: "live"})
			return err
		}},
		{"LiveLineup", func() error {
			_, err := h.LiveLineup(ctx, id, LiveLineupRequest{LibraryID: "lib-1"})
			return err
		}},
		{"LiveSchedule", func() error {
			_, err := h.LiveSchedule(ctx, id, LiveScheduleRequest{
				LibraryID: "lib-1",
				Window:    ScheduleWindow{From: now, To: now.Add(time.Hour)},
			})
			return err
		}},
		{"LiveResolve", func() error {
			_, err := h.LiveResolve(ctx, id, LiveResolveRequest{LibraryID: "lib-1", Locator: "ch-1"})
			return err
		}},
		{"ScrobbleSubmit", func() error {
			_, err := h.ScrobbleSubmit(ctx, id, ScrobbleSubmitRequest{Service: "trakt"})
			return err
		}},
		{"ImportItems", func() error {
			_, err := h.ImportItems(ctx, id, ImportItemsRequest{ImporterID: "imp-1"})
			return err
		}},
	}
	for _, tc := range cases {
		if err := tc.call(); !errors.Is(err, ErrCapabilityDenied) {
			t.Fatalf("%s error = %v, want ErrCapabilityDenied", tc.name, err)
		}
	}

	// Input validation checks fail before invoking the module.
	if _, err := h.WriteSidecar(ctx, id, WriteSidecarRequest{ExistingContent: string(make([]byte, MaxSidecarBytes+1))}); err == nil {
		t.Fatal("oversized ExistingContent accepted")
	}
	if _, err := h.ValidateLibrarySetup(ctx, id, ValidateLibrarySetupRequest{}); err == nil {
		t.Fatal("empty typeID accepted")
	}
	if _, err := h.ApplyLibrarySetup(ctx, id, ApplyLibrarySetupRequest{TypeID: "live"}); err == nil {
		t.Fatal("empty libraryID accepted")
	}
	if _, err := h.LiveSchedule(ctx, id, LiveScheduleRequest{Window: ScheduleWindow{From: now, To: now.Add(-time.Minute)}}); err == nil {
		t.Fatal("inverted schedule window accepted")
	}
	if _, err := h.LiveResolve(ctx, id, LiveResolveRequest{Locator: "bad\r\nlocator"}); err == nil {
		t.Fatal("control char locator accepted")
	}
	if _, err := h.ImportItems(ctx, id, ImportItemsRequest{}); err == nil {
		t.Fatal("empty importerID accepted")
	}

	// Sanitizer unit checks.
	refusals := sanitizeLibrarySetupRefusals([]LibrarySetupRefusal{
		{Field: "url", Index: -5, Code: "invalid"},
		{Field: "", Code: "bad"},
		{Field: "hdr\r\n", Code: "bad"},
		{Field: "headers", Index: 2, Code: "rejected"},
	})
	if len(refusals) != 2 || refusals[0].Index != -1 || refusals[1].Index != 2 {
		t.Fatalf("sanitizeLibrarySetupRefusals = %+v", refusals)
	}
}

type stubOutboundChecker struct {
	allowOrigin string
}

func (c stubOutboundChecker) CheckOutbound(_ context.Context, _, rawURL string) error {
	if c.allowOrigin != "" && len(rawURL) >= len(c.allowOrigin) && rawURL[:len(c.allowOrigin)] == c.allowOrigin {
		return nil
	}
	return errors.New("outbound denied")
}

func (c stubOutboundChecker) RequestOutbound(context.Context, string, WASMOutboundRequest) (WASMOutboundResponse, error) {
	return WASMOutboundResponse{}, errors.New("not implemented")
}

func TestSanitizeMetadataArtworkURL(t *testing.T) {
	ctx := context.Background()
	h, err := NewHost(ctx, HostOptions{
		OutboundHTTP: stubOutboundChecker{allowOrigin: "https://cdn.example.test/"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close(context.Background()) })

	h.modules["meta-with-net"] = loadedModule{caps: map[string]bool{"metadata": true, "outbound": true}}
	h.modules["meta-no-net"] = loadedModule{caps: map[string]bool{"metadata": true}}

	if got := h.sanitizeMetadataArtworkURL(ctx, "meta-with-net", "https://cdn.example.test/poster.jpg"); got != "https://cdn.example.test/poster.jpg" {
		t.Fatalf("approved https artwork URL stripped: %q", got)
	}
	for _, bad := range []string{
		"https://evil.example.test/poster.jpg",
		"http://cdn.example.test/poster.jpg",
		"https://user@cdn.example.test/poster.jpg",
		"https://" + "user" + ":" + "pass@cdn.example.test/poster.jpg",
		"javascript:alert(1)",
		"file:///etc/passwd",
		"/relative/poster.jpg",
	} {
		if got := h.sanitizeMetadataArtworkURL(ctx, "meta-with-net", bad); got != "" {
			t.Fatalf("expected %q rejected, got %q", bad, got)
		}
	}
	if got := h.sanitizeMetadataArtworkURL(ctx, "meta-no-net", "https://cdn.example.test/poster.jpg"); got != "" {
		t.Fatalf("expected plugin without outbound cap rejected, got %q", got)
	}
}

func TestWriteSidecarAcceptsInputBetween1MiBAnd2MiB(t *testing.T) {
	ctx := context.Background()
	wasmBytes := compileSamplePluginWASM(t)
	h, err := NewHost(ctx, HostOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close(context.Background()) })

	manifest := plugin.BFPManifest{
		PluginID:     "sidecar-test",
		Runtime:      plugin.BFPRuntimeWasmWASIV1,
		ABIVersion:   plugin.BFPABIVersion,
		Capabilities: []string{"write-metadata"},
	}
	if err := h.LoadModule(ctx, "sidecar-test", manifest, wasmBytes); err != nil {
		t.Fatal(err)
	}

	payload15MiB := strings.Repeat("a", (3 << 19)) // 1.5 MiB (> default 1 MiB MaxInputBytes, < 2 MiB MaxSidecarBytes)
	_, err = h.WriteSidecar(ctx, "sidecar-test", WriteSidecarRequest{
		MediaID:         "m-1",
		Format:          "nfo",
		ExistingContent: payload15MiB,
	})
	if err != nil && (!strings.Contains(err.Error(), "unsupported operation") || strings.Contains(err.Error(), ErrInputLimitExceeded.Error())) {
		t.Fatalf("WriteSidecar 1.5 MiB failed host input limit instead of reaching guest: %v", err)
	}

	tooLarge := strings.Repeat("a", MaxSidecarBytes+1)
	if _, err := h.WriteSidecar(ctx, "sidecar-test", WriteSidecarRequest{
		MediaID:         "m-1",
		Format:          "nfo",
		ExistingContent: tooLarge,
	}); err == nil {
		t.Fatal("expected WriteSidecar > MaxSidecarBytes to fail")
	}
}

func TestWriteSidecarAcceptsWorstCaseEscapedXMLWithinMaxSidecarBytes(t *testing.T) {
	ctx := context.Background()
	wasmBytes := compileSamplePluginWASM(t)
	h, err := NewHost(ctx, HostOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close(context.Background()) })

	manifest := plugin.BFPManifest{
		PluginID:     "sidecar-xml-plugin",
		Runtime:      plugin.BFPRuntimeWasmWASIV1,
		ABIVersion:   plugin.BFPABIVersion,
		Capabilities: []string{"write-metadata"},
	}
	if err := h.LoadModule(ctx, "sidecar-xml-plugin", manifest, wasmBytes); err != nil {
		t.Fatal(err)
	}

	// 400,000 "<a/>" elements = 1.6 MB raw (< MaxSidecarBytes), >5 MB JSON-escaped.
	xmlBody := strings.Repeat("<a/>", 400_000)
	if len(xmlBody) >= MaxSidecarBytes {
		t.Fatalf("test fixture size %d >= MaxSidecarBytes %d", len(xmlBody), MaxSidecarBytes)
	}
	_, err = h.WriteSidecar(ctx, "sidecar-xml-plugin", WriteSidecarRequest{
		MediaID:         "m-xml",
		Format:          "nfo",
		ExistingContent: xmlBody,
	})
	if err != nil && (!strings.Contains(err.Error(), "unsupported operation") || strings.Contains(err.Error(), ErrInputLimitExceeded.Error())) {
		t.Fatalf("WriteSidecar escaped XML failed host input limit instead of reaching guest: %v", err)
	}
}

func TestMetadataFetchResponseUnmarshalMixedFields(t *testing.T) {
	const in = `{
		"externalID": "x1",
		"title": "T",
		"year": 1999,
		"tags": ["a", "b"],
		"externalIDs": {"example": "tt1"},
		"fields": [
			{"name": "released", "type": "date", "date": "2020-05-06T07:08:09Z"},
			{"name": "bad", "type": "date", "date": "not-a-date", "text": "dropped"},
			{"name": "badnum", "type": "date", "date": 12345},
			{"name": "nulldate", "type": "date", "date": null, "text": "2021-01-02"},
			{"name": "nodate", "type": "date", "text": "fallback"},
			{"name": "rating", "type": "number", "number": 7.5},
			{"name": "flag", "type": "flag", "flag": true}
		]
	}`

	var got MetadataFetchResponse
	if err := json.Unmarshal([]byte(in), &got); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if got.ExternalID != "x1" || got.Title != "T" || got.Year != 1999 ||
		len(got.Tags) != 2 || got.ExternalIDs["example"] != "tt1" {
		t.Fatalf("non-field members wrong: %+v", got)
	}

	var names []string
	for _, f := range got.Fields {
		names = append(names, f.Name)
	}
	want := []string{"released", "nulldate", "nodate", "rating", "flag"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("fields = %v, want %v", names, want)
	}

	wantTime := time.Date(2020, 5, 6, 7, 8, 9, 0, time.UTC)
	if d := got.Fields[0].Date; d == nil || !d.Equal(wantTime) {
		t.Fatalf("released date = %v, want %v", d, wantTime)
	}
	if got.Fields[1].Date != nil || got.Fields[1].Text != "2021-01-02" {
		t.Fatalf("null date should use Text fallback: %+v", got.Fields[1])
	}
	if got.Fields[2].Date != nil || got.Fields[2].Text != "fallback" {
		t.Fatalf("absent date should use Text fallback: %+v", got.Fields[2])
	}
	if got.Fields[3].Number != 7.5 || !got.Fields[4].Flag {
		t.Fatalf("number or flag lost: %+v", got.Fields)
	}
}

func TestMetadataFetchResponseUnmarshalOtherTypeErrorsStrict(t *testing.T) {
	for _, in := range []string{
		`{"year": "nineteen"}`,
		`{"fields": [{"name": "n", "type": "number", "number": "x"}]}`,
		`{"fields": [{"name": 5, "type": "text"}]}`,
		`{"tags": "notalist"}`,
	} {
		var got MetadataFetchResponse
		if err := json.Unmarshal([]byte(in), &got); err == nil {
			t.Errorf("expected error for %s", in)
		}
	}
}
