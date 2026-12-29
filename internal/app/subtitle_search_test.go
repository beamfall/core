package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/mediahttp"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	"github.com/beamfall/core/internal/subtitlesearch"
)

type noSubtitleKey struct{}

func (noSubtitleKey) Secret(string) (string, error) { return "", fs.ErrNotExist }

func TestSubtitleSearchIsOffUnlessAProviderIsConfigured(t *testing.T) {
	t.Parallel()
	if got := newSubtitleSearcher(nil, noSubtitleKey{}); got != nil {
		t.Fatalf("searcher with no providers = %v, want nil", got)
	}
}

func TestSubtitleSearchWithoutKeyNeverDials(t *testing.T) {
	t.Parallel()
	searcher := newSubtitleSearcher([]string{subtitlesearch.OpenSubtitlesID}, noSubtitleKey{})
	if searcher == nil {
		t.Fatal("configured provider produced no searcher")
	}
	status := searcher.Status(context.Background())
	if len(status) != 1 || status[0].ID != "opensubtitles" || status[0].Ready {
		t.Fatalf("status = %+v", status)
	}
	if _, err := searcher.Search(context.Background(), mediahttp.SubtitleSearchQuery{Title: "x"}); !errors.Is(err, mediahttp.ErrSubtitleSearchNoKey) {
		t.Fatalf("search err = %v, want ErrSubtitleSearchNoKey", err)
	}
	if _, err := searcher.Download(context.Background(), "elsewhere", "1"); !errors.Is(err, mediahttp.ErrSubtitleSearchUnknownProvider) {
		t.Fatalf("download err = %v, want ErrSubtitleSearchUnknownProvider", err)
	}
}

func TestSubtitleSearchPolicyNamesOnlyProviderOrigins(t *testing.T) {
	t.Parallel()
	policy := subtitleSearchPolicy{origins: map[string][]string{"opensubtitles": {subtitlesearch.OpenSubtitlesAPIOrigin}}}
	if _, ok, _ := policy.OutboundPolicy(context.Background(), "other"); ok {
		t.Fatal("policy granted an unconfigured provider")
	}
	got, ok, err := policy.OutboundPolicy(context.Background(), "opensubtitles")
	if err != nil || !ok || len(got.Approved) != 1 || got.Approved[0] != subtitlesearch.OpenSubtitlesAPIOrigin {
		t.Fatalf("policy = %+v ok=%v err=%v", got, ok, err)
	}
	if ua := subtitleSearchUserAgent(); !strings.HasPrefix(ua, "Beamfall ") {
		t.Fatalf("user agent = %q", ua)
	}
}

// TestSubtitleSearchIgnoresBundledCredentials: a release-injected key under
// the OpenSubtitles ref never reaches the searcher (owner decision 2026-11-21).
func TestSubtitleSearchIgnoresBundledCredentials(t *testing.T) {
	t.Parallel()
	files := secretFiles{dir: t.TempDir()}
	bundled := withBundledCredentials(files, subtitlesearch.OpenSubtitlesKeyRef+"=bundled-test-value")
	if got, err := bundled.Secret(subtitlesearch.OpenSubtitlesKeyRef); err != nil || got == "" {
		t.Fatalf("precondition: bundled source = %q, %v", got, err)
	}
	// wireSubtitleSearch accepts only secretFiles, so production passes the
	// operator's files; the searcher built from them must not see the key.
	searcher := newSubtitleSearcher([]string{subtitlesearch.OpenSubtitlesID}, files)
	if status := searcher.Status(context.Background()); len(status) != 1 || status[0].Ready {
		t.Fatalf("status with only a bundled key = %+v, want not ready", status)
	}
}

type testSubtitleProvider struct {
	id     string
	origin string
	egress subtitlesearch.Egress
	keyRef func(string) (string, error)
}

func (p testSubtitleProvider) ID() string { return p.id }

func (p testSubtitleProvider) Ready(context.Context) bool {
	k, err := p.keyRef("custom-sub-key")
	return err == nil && k != ""
}

func (p testSubtitleProvider) Search(context.Context, subtitlesearch.Query) ([]subtitlesearch.Result, error) {
	return []subtitlesearch.Result{{Provider: p.id, FileID: "f-1", Language: "en", Release: "Custom"}}, nil
}

func (p testSubtitleProvider) Download(ctx context.Context, fileID string) ([]byte, error) {
	if p.egress != nil {
		// Verify private/unapproved origins are blocked by the hardened proxy egress.
		if _, err := p.egress.Do(ctx, p.id, subtitlesearch.Request{Method: "GET", URL: "http://127.0.0.1/sub"}); err == nil {
			return nil, errors.New("expected loopback egress to be denied")
		}
	}
	return []byte("WEBVTT\n\n00:01.000 --> 00:02.000\n" + fileID + "\n"), nil
}

func TestSubtitleSearchCustomProviderRegistration(t *testing.T) {
	t.Parallel()
	extra := []subtitlesearch.ProviderRegistration{{
		ID:      "custom-subs",
		Origins: []string{"https://subs.example"},
		New: func(egress subtitlesearch.Egress, secrets func(string) (string, error), _ string) subtitlesearch.Provider {
			return testSubtitleProvider{id: "custom-subs", origin: "https://subs.example", egress: egress, keyRef: secrets}
		},
	}}
	searcher := newSubtitleSearcherWithProviders([]string{"custom-subs"}, mapSecretSource{"custom-sub-key": "token-123"}, extra)
	if searcher == nil {
		t.Fatal("expected custom subtitle searcher")
	}
	status := searcher.Status(context.Background())
	if len(status) != 1 || status[0].ID != "custom-subs" || !status[0].Ready {
		t.Fatalf("status = %+v, want custom-subs ready", status)
	}
	results, err := searcher.Search(context.Background(), mediahttp.SubtitleSearchQuery{Title: "Item"})
	if err != nil || len(results) != 1 || results[0].Provider != "custom-subs" {
		t.Fatalf("Search = (%+v, %v)", results, err)
	}
	body, err := searcher.Download(context.Background(), "custom-subs", "f-1")
	if err != nil || !strings.Contains(string(body), "WEBVTT") {
		t.Fatalf("Download = (%q, %v)", body, err)
	}
}

type mapSecretSource map[string]string

func (m mapSecretSource) Secret(ref string) (string, error) {
	v, ok := m[ref]
	if !ok {
		return "", fs.ErrNotExist
	}
	return v, nil
}

func TestWireLiveSubtitleSearchEmptyMapsToDisabled404AndHotEnables(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	if err := st.EnrollDevice(ctx, store.Device{
		ID: "dev-live-sub", Name: "Live Sub", Role: store.DeviceRoleManager,
		SecretHash: store.HashDeviceSecret("live-sub-secret"),
	}, store.Session{
		ID: "sess-live-sub", DeviceID: "dev-live-sub", ProfileID: "profile-default",
		ExpiresAt: store.SeedSessionExpiry,
	}); err != nil {
		t.Fatal(err)
	}
	lib, err := st.CreateLibrary(ctx, "Live Sub Lib", false, "demo", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: lib.ID, Class: store.MediaClassVideo, Path: "/lib/live.mkv", Title: "Live",
		ContentFingerprint: "fp-live-sub", SizeBytes: 256, Container: "mkv", Codec: "h264",
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := mediahttp.NewHandler(st, auth.NewService(st), nil, nil, nil)
	svc := wireLiveSubtitleSearch(handler, nil, noSubtitleKey{}, nil, "wasm-", nil)

	makeReq := func(method, path string, body any) *http.Request {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Beamfall-Session", "sess-live-sub")
		req.Header.Set("X-Beamfall-Device", "dev-live-sub")
		req.Header.Set("X-Beamfall-Device-Secret", "live-sub-secret")
		return req
	}

	// Empty live service reports disabled and answers 404 (not 502).
	statusRec := httptest.NewRecorder()
	handler.SubtitleSearchStatus(statusRec, makeReq(http.MethodGet, "/api/media/subtitle-search", nil))
	var statusBody map[string]any
	if err := json.Unmarshal(statusRec.Body.Bytes(), &statusBody); err != nil || statusBody["enabled"] != false {
		t.Fatalf("empty status = %s (%v), want enabled=false", statusRec.Body, err)
	}
	searchRec := httptest.NewRecorder()
	handler.SearchSubtitles(searchRec, makeReq(http.MethodPost, "/api/media/subtitle-search", map[string]any{"mediaId": media.ID}))
	if searchRec.Code != http.StatusNotFound || !strings.Contains(searchRec.Body.String(), "not enabled") {
		t.Fatalf("empty SearchSubtitles = %d %q, want 404 not enabled", searchRec.Code, searchRec.Body.String())
	}
	dlRec := httptest.NewRecorder()
	handler.DownloadSubtitle(dlRec, makeReq(http.MethodPost, "/api/media/subtitle-download", map[string]any{
		"mediaId": media.ID, "provider": "wasm-sub", "fileId": "f1", "language": "en",
	}))
	if dlRec.Code != http.StatusNotFound {
		t.Fatalf("empty DownloadSubtitle = %d %q, want 404", dlRec.Code, dlRec.Body.String())
	}

	// Hot-register a dynamic provider -> 200.
	reg := subtitlesearch.ProviderRegistration{
		ID:      "wasm-sub",
		Origins: []string{"https://subs.example"},
		New: func(egress subtitlesearch.Egress, _ func(string) (string, error), _ string) subtitlesearch.Provider {
			return testSubtitleProvider{
				id:     "wasm-sub",
				origin: "https://subs.example",
				egress: egress,
				keyRef: func(string) (string, error) { return "k", nil },
			}
		},
	}
	if err := svc.SetDynamicProviders("wasm-", []subtitlesearch.ProviderRegistration{reg}); err != nil {
		t.Fatal(err)
	}
	searchOn := httptest.NewRecorder()
	handler.SearchSubtitles(searchOn, makeReq(http.MethodPost, "/api/media/subtitle-search", map[string]any{"mediaId": media.ID}))
	if searchOn.Code != http.StatusOK {
		t.Fatalf("hot-enabled SearchSubtitles = %d %q, want 200", searchOn.Code, searchOn.Body.String())
	}

	// Clearing dynamic providers returns 404 disabled again.
	if err := svc.SetDynamicProviders("wasm-", nil); err != nil {
		t.Fatal(err)
	}
	searchOff := httptest.NewRecorder()
	handler.SearchSubtitles(searchOff, makeReq(http.MethodPost, "/api/media/subtitle-search", map[string]any{"mediaId": media.ID}))
	if searchOff.Code != http.StatusNotFound {
		t.Fatalf("hot-disabled SearchSubtitles = %d %q, want 404", searchOff.Code, searchOff.Body.String())
	}
}
