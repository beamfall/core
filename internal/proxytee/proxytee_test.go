package proxytee

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/livesource"
	"github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	"github.com/beamfall/core/internal/streamtoken"
)

type concurrentOrigin struct {
	mu       sync.Mutex
	calls    int
	entered  chan struct{}
	release  chan struct{}
	peerBody []byte
	live     bool
}

type fixedOrigin struct{ response scrape.OriginResponse }

func (o fixedOrigin) OpenOriginRange(context.Context, string, string) (scrape.OriginResponse, error) {
	return o.response, nil
}

func TestProxySandboxesPublisherContent(t *testing.T) {
	h := newHarness(t)
	token := h.proxyToken(t)
	for _, tc := range []struct{ contentType, want string }{
		{"text/html; charset=utf-8", "application/octet-stream"},
		{"application/javascript", "application/octet-stream"},
		{"", "application/octet-stream"},
		{"audio/mpeg", "audio/mpeg"},
		{"video/mp4", "video/mp4"},
		{"image/svg+xml", "image/svg+xml"},
		{"application/octet-stream", "application/octet-stream"},
	} {
		h.svc.origin = fixedOrigin{scrape.OriginResponse{
			Body: io.NopCloser(strings.NewReader("<script>alert(1)</script>")), ContentType: tc.contentType,
			StatusCode: http.StatusPartialContent, ContentRange: "bytes 0-24/25",
		}}
		req := httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+token, nil)
		req.Header.Set("Range", "bytes=0-24")
		rec := httptest.NewRecorder()
		h.svc.ServeProxy(rec, req)
		if rec.Code != http.StatusPartialContent || rec.Header().Get("Content-Type") != tc.want ||
			rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
			rec.Header().Get("Content-Security-Policy") != "sandbox; default-src 'none'" ||
			rec.Header().Get("Content-Disposition") != "inline" {
			t.Errorf("proxying %q: status %d, headers %v", tc.contentType, rec.Code, rec.Header())
		}
	}
}

type failedArchiveReader struct{}

func (failedArchiveReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestProxyDiscardsFailedAndOversizedArchiveCopies(t *testing.T) {
	h := newHarness(t)
	token := h.proxyToken(t)
	h.svc.archiveByteLimit = 4
	for _, tc := range []struct {
		name, wantBody, contentType string
		body                        io.Reader
	}{
		{"overflow", "12345", "audio/mpeg", strings.NewReader("12345")},
		{"upstream read error", "123", "audio/mpeg", io.MultiReader(strings.NewReader("123"), failedArchiveReader{})},
		{"MIME refusal", "1234", "text/html", strings.NewReader("1234")},
		{"exact limit", "1234", "audio/mpeg", strings.NewReader("1234")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			size := int64(5)
			if tc.name == "exact limit" || tc.name == "MIME refusal" {
				size = 4
			}
			h.svc.origin = fixedOrigin{scrape.OriginResponse{
				Body: io.NopCloser(tc.body), StatusCode: http.StatusOK, TotalSize: size, ContentType: tc.contentType,
			}}
			rec := httptest.NewRecorder()
			h.svc.ServeProxy(rec, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+token, nil))
			if rec.Code != http.StatusOK || rec.Body.String() != tc.wantBody {
				t.Fatalf("proxy response = %d %q", rec.Code, rec.Body.String())
			}
			if _, err := os.Stat(h.archivePath + ".partial"); !os.IsNotExist(err) {
				t.Fatalf("partial exists after copy: %v", err)
			}
			if _, err := os.Stat(h.archivePath); tc.name == "exact limit" && err != nil ||
				tc.name != "exact limit" && !os.IsNotExist(err) {
				t.Fatalf("unexpected archive state: %v", err)
			}
		})
	}
}

type disconnectingResponse struct {
	*httptest.ResponseRecorder
	writes int
}

func (w *disconnectingResponse) Write(p []byte) (int, error) {
	w.writes++
	if w.writes > 1 {
		return 0, io.ErrClosedPipe
	}
	return w.ResponseRecorder.Write(p)
}

func TestProxyKeepsUnderCapPartialAfterClientDisconnect(t *testing.T) {
	h := newHarness(t)
	h.svc.archiveByteLimit = 8
	h.svc.origin = fixedOrigin{scrape.OriginResponse{
		Body:       io.NopCloser(io.MultiReader(strings.NewReader("123"), strings.NewReader("456"))),
		StatusCode: http.StatusOK, TotalSize: 6, ContentType: "audio/mpeg",
	}}
	rec := &disconnectingResponse{ResponseRecorder: httptest.NewRecorder()}
	req := httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+h.proxyToken(t), nil)
	h.svc.ServeProxy(rec, req)
	if rec.writes != 2 || rec.Body.String() != "123" {
		t.Fatal("fixture did not disconnect after the first write")
	}
	if data, err := os.ReadFile(h.archivePath + ".partial"); err != nil || string(data) != "123" {
		t.Fatalf("retained partial = %q, %v", data, err)
	}
	if _, err := os.Stat(h.archivePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("disconnected copy was promoted or stat failed: %v", err)
	}
	if provisional, err := h.store.MediaFileProvisional(t.Context(), h.mediaID); err != nil || !provisional {
		t.Fatalf("provisional = %v, %v", provisional, err)
	}
}

func (o *concurrentOrigin) OpenOriginRange(context.Context, string, string) (scrape.OriginResponse, error) {
	o.mu.Lock()
	o.calls++
	call := o.calls
	o.mu.Unlock()
	body := enclosureBody
	contentType := "video/mp4"
	if o.live {
		body = liveProxyTSPacket("LIVE-TUNE-RATE-CANARY")
		contentType = "video/mp2t"
	}
	if call == 1 {
		close(o.entered)
		<-o.release
	} else {
		body = o.peerBody
		if len(body) == 0 {
			body = []byte("CONCURRENT-PEER-MUST-NOT-TOUCH-ARCHIVE")
		}
	}
	return scrape.OriginResponse{
		Body: io.NopCloser(strings.NewReader(string(body))), StatusCode: http.StatusOK, TotalSize: int64(len(body)),
		ContentType: contentType,
	}, nil
}

func liveProxyTSPacket(canary string) []byte {
	packet := bytes.Repeat([]byte{0xff}, 188)
	copy(packet[:4], []byte{0x47, 0x01, 0x00, 0x10})
	copy(packet[4:], []byte(canary))
	return packet
}

// enclosureBody is the fixture origin enclosure the tests tee through.
var enclosureBody = []byte("BEAMFALL-PODCAST-ENCLOSURE-BYTES-0123456789-the-quick-brown-fox")

// originServer is a local httptest origin enclosure with HTTP Range support —
// the fixture stand-in for a podcast feed's enclosure URL.
type originServer struct {
	server *httptest.Server
}

func newOriginServer(t *testing.T) *originServer {
	t.Helper()
	o := &originServer{}
	o.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		// http.ServeContent gives real Range support (206 + Content-Range) for
		// free, exactly like a CDN enclosure.
		http.ServeContent(w, r, "enclosure.mp3", time.Unix(0, 0), strings.NewReader(string(enclosureBody)))
	}))
	t.Cleanup(o.server.Close)
	return o
}

// harness wires a real store (dev-seeded), auth, token service, and a proxy-tee
// pointed at a loopback-permitted scrape engine (the real ADR-0012 SSRF gate,
// with the test-only loopback exception so httptest is reachable). It returns
// the service, a valid Stream Token for the provisional Media, the Media ID,
// and the archive path the completed copy is promoted into.
type harness struct {
	svc         *Service
	store       *store.Store
	tokens      *streamtoken.Service
	mediaID     store.MediaID
	originURL   string
	archiveRoot string
	archivePath string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	st := storetest.Open(t)
	authService := auth.NewService(st)
	now := time.Unix(100, 0).UTC()
	tokens := streamtoken.NewService([]byte("test-token-key"), func() time.Time { return now })
	// The real scrape engine IS the SSRF guard; WithInsecureLoopback
	// is the documented test-only exception so an httptest origin is reachable.
	engine := scrape.New(scrape.WithInsecureLoopback())
	archiveRoot := t.TempDir()
	svc, err := New(st, authService, tokens, engine, archiveRoot)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	origin := newOriginServer(t)
	archivePath := filepath.Join(archiveRoot, "archive", "episode.mp3")
	mediaID, err := svc.Register(context.Background(), Registration{
		LibraryID:   "library-local",
		GUID:        "guid-episode-42",
		Title:       "Episode 42",
		OriginURL:   origin.server.URL + "/enclosure.mp3",
		ArchivePath: archivePath,
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	return &harness{svc: svc, store: st, tokens: tokens, mediaID: mediaID, originURL: origin.server.URL, archiveRoot: archiveRoot, archivePath: archivePath}
}

func TestRegisterRejectsArchiveTraversalOutsideRoot(t *testing.T) {
	h := newHarness(t)
	outside := filepath.Join(h.archiveRoot, "..", "proxytee-escape.mp3")
	_, err := h.svc.Register(context.Background(), Registration{
		LibraryID: "library-local", GUID: "guid-traversal", Title: "Traversal",
		OriginURL: h.originURL + "/enclosure.mp3", ArchivePath: outside,
	})
	if err == nil || !strings.Contains(err.Error(), "configured archive root") {
		t.Fatalf("Register outside root error = %v", err)
	}
}

func TestProxyTeeReplacesFinalPartialSymlinkWithoutFollowing(t *testing.T) {
	h := newHarness(t)
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("sentinel"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, h.archivePath+".partial"); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.svc.ServeProxy(rec, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+h.proxyToken(t), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	got, err := os.ReadFile(victim) // #nosec G304 -- victim is created in this test's private t.TempDir.
	if err != nil || string(got) != "sentinel" {
		t.Fatalf("symlink victim changed to %q, %v", got, err)
	}
	archived, err := os.ReadFile(h.archivePath) // #nosec G304 -- archive path is beneath this test's private root.
	if err != nil || !bytes.Equal(archived, enclosureBody) {
		t.Fatalf("archive = %q, %v", archived, err)
	}
}

func TestRegisterRejectsAncestorSymlinkEscape(t *testing.T) {
	h := newHarness(t)
	outside := t.TempDir()
	link := filepath.Join(h.archiveRoot, "linked-outside")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	_, err := h.svc.Register(context.Background(), Registration{
		LibraryID: "library-local", GUID: "guid-ancestor-symlink", Title: "Symlink",
		OriginURL: h.originURL + "/enclosure.mp3", ArchivePath: filepath.Join(link, "escape.mp3"),
	})
	if err == nil {
		t.Fatal("Register accepted archive path through an ancestor symlink outside the root")
	}
	if _, statErr := os.Stat(filepath.Join(outside, "escape.mp3")); !os.IsNotExist(statErr) {
		t.Fatalf("outside archive created: %v", statErr)
	}
}

func TestNewRejectsSymlinkArchiveRoot(t *testing.T) {
	parent := t.TempDir()
	if err := os.Mkdir(filepath.Join(parent, "target"), 0o700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(parent, "archive-link")
	if err := os.Symlink("target", root); err != nil {
		t.Fatal(err)
	}
	if _, err := New(nil, nil, nil, nil, root); err == nil || !strings.Contains(err.Error(), "non-symlink") {
		t.Fatalf("New symlink archive root error = %v", err)
	}
}

func TestRegisterFailsClosedAfterArchiveRootReplacement(t *testing.T) {
	h := newHarness(t)
	displaced := h.archiveRoot + ".displaced"
	if err := os.Rename(h.archiveRoot, displaced); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(h.archiveRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.svc.ServeProxy(rec, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+h.proxyToken(t), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("playback status after root replacement = %d, want 200", rec.Code)
	}
	for _, path := range []string{
		h.archivePath,
		h.archivePath + ".partial",
		filepath.Join(displaced, "archive", "episode.mp3"),
		filepath.Join(displaced, "archive", "episode.mp3.partial"),
	} {
		if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
			t.Fatalf("archive root replacement wrote %q: %v", path, statErr)
		}
	}

	_, err := h.svc.Register(context.Background(), Registration{
		LibraryID: "library-local", GUID: "guid-root-replaced", Title: "Replacement",
		OriginURL: h.originURL + "/enclosure.mp3", ArchivePath: filepath.Join(h.archiveRoot, "escape.mp3"),
	})
	if !errors.Is(err, errArchiveRootChanged) {
		t.Fatalf("Register after root replacement error = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(h.archiveRoot, "escape.mp3")); !os.IsNotExist(statErr) {
		t.Fatalf("replacement tree was written: %v", statErr)
	}
}

func TestPromotionRejectsPostHashSymlinkSubstitution(t *testing.T) {
	h := newHarness(t)
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("sentinel"), 0o600); err != nil {
		t.Fatal(err)
	}
	parked := filepath.Join(h.archiveRoot, "parked-hashed-file")
	h.svc.beforeCAS = func() {
		if err := os.Rename(h.archivePath, parked); err != nil {
			t.Errorf("park hashed archive: %v", err)
			return
		}
		if err := os.Symlink(victim, h.archivePath); err != nil {
			t.Errorf("substitute final symlink: %v", err)
		}
	}

	rec := httptest.NewRecorder()
	h.svc.ServeProxy(rec, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+h.proxyToken(t), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	got, err := os.ReadFile(victim) // #nosec G304 -- victim is created in this test's private t.TempDir.
	if err != nil || string(got) != "sentinel" {
		t.Fatalf("symlink victim changed to %q, %v", got, err)
	}
	if _, err := os.Lstat(h.archivePath); !os.IsNotExist(err) {
		t.Fatalf("substituted final path survived: %v", err)
	}
	if provisional, err := h.store.MediaFileProvisional(context.Background(), h.mediaID); err != nil || !provisional {
		t.Fatalf("provisional = %v (err %v), want unchanged", provisional, err)
	}
}

func TestPromotionCompensatesPostCASSymlinkSubstitution(t *testing.T) {
	h := newHarness(t)
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("sentinel"), 0o600); err != nil {
		t.Fatal(err)
	}
	parked := filepath.Join(h.archiveRoot, "parked-post-cas-file")
	h.svc.afterCAS = func() {
		if err := os.Rename(h.archivePath, parked); err != nil {
			t.Errorf("park promoted archive: %v", err)
			return
		}
		if err := os.Symlink(victim, h.archivePath); err != nil {
			t.Errorf("substitute post-CAS final symlink: %v", err)
		}
	}

	rec := httptest.NewRecorder()
	h.svc.ServeProxy(rec, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+h.proxyToken(t), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	got, err := os.ReadFile(victim) // #nosec G304 -- victim is created in this test's private t.TempDir.
	if err != nil || string(got) != "sentinel" {
		t.Fatalf("symlink victim changed to %q, %v", got, err)
	}
	if _, err := os.Lstat(h.archivePath); !os.IsNotExist(err) {
		t.Fatalf("post-CAS substituted final path survived: %v", err)
	}
	if provisional, err := h.store.MediaFileProvisional(context.Background(), h.mediaID); err != nil || !provisional {
		t.Fatalf("provisional = %v (err %v), want compensated", provisional, err)
	}
}

func TestPromotionCompensatesBeforeCASArchiveRootReplacement(t *testing.T) {
	testPromotionCompensatesArchiveRootReplacement(t, func(service *Service, replace func()) {
		service.beforeCAS = replace
	})
}

func TestPromotionCompensatesAfterCASArchiveRootReplacement(t *testing.T) {
	testPromotionCompensatesArchiveRootReplacement(t, func(service *Service, replace func()) {
		service.afterCAS = replace
	})
}

func TestPromotionDiscardsHeldRootBytesWhenCASIsCanceledAfterRootReplacement(t *testing.T) {
	h := newHarness(t)
	displaced := h.archiveRoot + ".displaced"
	ctx, cancel := context.WithCancel(context.Background())
	h.svc.beforeCAS = func() {
		if err := os.Rename(h.archiveRoot, displaced); err != nil {
			t.Fatalf("displace archive root: %v", err)
		}
		if err := os.Mkdir(h.archiveRoot, 0o700); err != nil {
			t.Fatalf("replace archive root: %v", err)
		}
		cancel()
	}

	req := httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+h.proxyToken(t), nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	h.svc.ServeProxy(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if provisional, err := h.store.MediaFileProvisional(context.Background(), h.mediaID); err != nil || !provisional {
		t.Fatalf("provisional = %v (err %v), want unchanged", provisional, err)
	}
	assertTreeHasNoFiles(t, h.archiveRoot)
	assertTreeHasNoFiles(t, displaced)
}

func testPromotionCompensatesArchiveRootReplacement(t *testing.T, install func(*Service, func())) {
	t.Helper()
	h := newHarness(t)
	displaced := h.archiveRoot + ".displaced"
	install(h.svc, func() {
		if err := os.Rename(h.archiveRoot, displaced); err != nil {
			t.Fatalf("displace archive root: %v", err)
		}
		if err := os.Mkdir(h.archiveRoot, 0o700); err != nil {
			t.Fatalf("replace archive root: %v", err)
		}
	})

	rec := httptest.NewRecorder()
	h.svc.ServeProxy(rec, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+h.proxyToken(t), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if provisional, err := h.store.MediaFileProvisional(context.Background(), h.mediaID); err != nil || !provisional {
		t.Fatalf("provisional = %v (err %v), want compensated", provisional, err)
	}
	file, err := h.store.PrimaryMediaFile(context.Background(), h.mediaID, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	if file.Path != h.archivePath+".partial" {
		t.Fatalf("compensated DB path = %q, want lexical partial %q", file.Path, h.archivePath+".partial")
	}
	assertTreeHasNoFiles(t, h.archiveRoot)
	assertTreeHasNoFiles(t, displaced)
}

func assertTreeHasNoFiles(t *testing.T, root string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != root && !entry.IsDir() {
			t.Errorf("unexpected archive residue %q", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk archive tree %q: %v", root, err)
	}
}

func (h *harness) proxyToken(t *testing.T) string {
	return h.proxyTokenForSession(t, "session-default")
}

func (h *harness) proxyTokenForSession(t *testing.T, sessionID store.SessionID) string {
	t.Helper()
	authService := auth.NewService(h.store)
	authService.SetCertificationScales(map[string][]string{"filmtv": {"low", "high"}})
	scope, err := authService.Scope(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("Scope: %v", err)
	}
	token, err := h.tokens.Issue(context.Background(), streamtoken.Grant{
		Target:    streamtoken.TargetMediaProxy,
		MediaID:   h.mediaID,
		DeviceID:  scope.DeviceID,
		SessionID: scope.SessionID,
		ProfileID: scope.ProfileID,
		ExpiresAt: time.Unix(100, 0).UTC().Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	return token
}

func TestProxyBytesUsePlaybackCertificationGate(t *testing.T) {
	h := newHarness(t)
	h.svc.auth.SetCertificationScales(map[string][]string{"filmtv": {"low", "high"}})
	library, err := h.store.CreateLibrary(context.Background(), "Certified", false, "filmtv", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	h.mediaID, err = h.svc.Register(context.Background(), Registration{
		LibraryID: library.ID, GUID: "guid-certified", Title: "Unrated",
		OriginURL: h.originURL + "/enclosure.mp3", ArchivePath: filepath.Join(h.archiveRoot, "unrated.mp3"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.SetProfileCertificationCeiling(context.Background(), "profile-default", store.ProfileCertificationCeiling{
		PluginID: "filmtv", Ceiling: "low", AllowUnrated: false,
	}); err != nil {
		t.Fatal(err)
	}
	token := h.proxyToken(t)
	rec := httptest.NewRecorder()

	h.svc.ServeProxy(rec, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+token, nil))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for unrated Media above playback ceiling", rec.Code)
	}
}

// TestProxyTeeStreamsToClientAndArchivesInPlace is the POD-2 acceptance test:
// (a) bytes reach the client AND land on disk; (b) on completion the Media is
// fingerprinted + promoted in place (same MediaID, provisional cleared);
// (c) the Stream Token fronts the proxy, never the origin URL.
func TestProxyTeeStreamsToClientAndArchivesInPlace(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// Pre-state: the Media is provisional (a streamed-on-play copy, not yet kept).
	if prov, err := h.store.MediaFileProvisional(ctx, h.mediaID); err != nil || !prov {
		t.Fatalf("pre-state provisional = %v (err %v), want true", prov, err)
	}

	token := h.proxyToken(t)
	req := httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+token, nil)
	rec := httptest.NewRecorder()
	h.svc.ServeProxy(rec, req)

	// (a) bytes reach the client.
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != string(enclosureBody) {
		t.Fatalf("client body = %q, want the full enclosure", rec.Body.String())
	}
	// (c) the Stream Token fronts the proxy — the origin URL never appears in the
	// request path the client used, nor anywhere in the response the client got.
	if strings.Contains(req.URL.Path, "http") || strings.Contains(rec.Body.String(), h.originURL) {
		t.Fatalf("origin URL leaked to the client surface")
	}

	// (b) on completion the Media is promoted in place: same MediaID, provisional
	// cleared, and the file moved to the archive path and fingerprinted.
	if prov, err := h.store.MediaFileProvisional(ctx, h.mediaID); err != nil || prov {
		t.Fatalf("post-state provisional = %v (err %v), want false (promoted)", prov, err)
	}
	file, err := h.store.PrimaryMediaFile(ctx, h.mediaID, store.LibraryFilter{AllowedIDs: []store.LibraryID{"library-local"}})
	if err != nil {
		t.Fatalf("PrimaryMediaFile after promotion: %v", err)
	}
	if file.Path != h.archivePath {
		t.Fatalf("promoted file path = %q, want archive path %q", file.Path, h.archivePath)
	}
	wantFP, err := store.SampleMediaFileContentChecked(ctx, h.archivePath, nil)
	if err != nil {
		t.Fatalf("hash archive file: %v", err)
	}
	if file.ContentFingerprint != wantFP {
		t.Fatalf("fingerprint = %q, want the teed-file content hash %q", file.ContentFingerprint, wantFP)
	}

	// The bytes that landed on disk equal the bytes the client got.
	onDisk, err := os.ReadFile(h.archivePath)
	if err != nil {
		t.Fatalf("read archived file: %v", err)
	}
	if string(onDisk) != string(enclosureBody) {
		t.Fatalf("on-disk bytes != enclosure")
	}
	// The in-progress partial is gone (renamed into place).
	if _, err := os.Stat(h.archivePath + ".partial"); !os.IsNotExist(err) {
		t.Fatalf("partial still present after promotion: %v", err)
	}

	// A scan that only sees a copy of the archive must resolve the same Media.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const libraryID = "library-local"
	if err := h.store.SetLibraryRoots(ctx, libraryID, []string{root}); err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(root, "copy.mp3")
	if err := os.WriteFile(copyPath, onDisk, 0o600); err != nil { // #nosec G703 -- fixed name inside this test's private directory.
		t.Fatal(err)
	}
	settled := time.Now().Add(-time.Minute)
	if err := os.Chtimes(copyPath, settled, settled); err != nil {
		t.Fatal(err)
	}
	if _, err := scan.Scan(ctx, h.store, nil, nil, nil, nil, nil, scan.Request{LibraryID: libraryID, Root: root}); err != nil {
		t.Fatal(err)
	}
	// The archive is still on disk, so the copy is recorded as a copy of the
	// same Media and the row keeps the archive path (CORE-2775).
	files, err := h.store.MediaFilesForLibrary(ctx, libraryID)
	if err != nil || len(files) != 1 || files[0].Path != h.archivePath || files[0].MediaID != h.mediaID || files[0].ContentFingerprint != wantFP {
		t.Fatalf("files after scanning the copy = %+v, err = %v, want one row for %q on %q", files, err, h.mediaID, h.archivePath)
	}
	// Once the archive goes, the copy is all that is left and the row moves
	// onto it, still backing the same Media.
	if err := os.Remove(h.archivePath); err != nil {
		t.Fatal(err)
	}
	if _, err := scan.Scan(ctx, h.store, nil, nil, nil, nil, nil, scan.Request{LibraryID: libraryID, Root: root}); err != nil {
		t.Fatal(err)
	}
	files, err = h.store.MediaFilesForLibrary(ctx, libraryID)
	if err != nil || len(files) != 1 || files[0].Path != copyPath || files[0].MediaID != h.mediaID || files[0].ContentFingerprint != wantFP {
		t.Fatalf("files after the archive went = %+v, err = %v, want one row for %q on %q", files, err, h.mediaID, copyPath)
	}
}

func TestPromotionKeepsExistingContent(t *testing.T) {
	for _, tc := range []struct {
		name                                                  string
		sampled, concurrent, atArchive, legacyAlso, collision bool
	}{
		{name: "sha256"},
		{name: "sample1", sampled: true},
		{name: "sample1 collision at archive destination", sampled: true, atArchive: true, collision: true},
		{name: "sample1 admitted just before CAS", sampled: true, concurrent: true},
		{name: "sample1 takes ownership of archive path", sampled: true, concurrent: true, atArchive: true},
		{name: "archive path claimed alongside legacy match", sampled: true, concurrent: true, atArchive: true, legacyAlso: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			ctx := t.Context()
			if err := h.store.SetLibraryRoots(ctx, "library-local", []string{h.archiveRoot}); err != nil {
				t.Fatal(err)
			}
			body := enclosureBody
			catalogedBytes := body
			if tc.collision {
				body = make([]byte, 2<<20)
				catalogedBytes = bytes.Clone(body)
				catalogedBytes[64<<10] = 1 // Between the first two sample chunks.
				h.svc.origin = &concurrentOrigin{calls: 1, peerBody: body}
			}
			path := filepath.Join(h.archiveRoot, "existing.mp3")
			if tc.atArchive {
				path = h.archivePath
			}
			if !tc.atArchive || !tc.concurrent {
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, catalogedBytes, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var existing store.Media
			var fingerprint string
			admit := func() {
				var err error
				if tc.sampled {
					fingerprint, err = store.SampleMediaFileContentChecked(ctx, path, nil)
				} else {
					fingerprint, err = store.HashMediaFileContent(path)
				}
				if err != nil {
					t.Fatal(err)
				}
				existing, _, err = h.store.ImportMediaFile(ctx, store.ImportMediaFile{
					LibraryID: "library-local", Title: "Existing", Path: path, Class: store.MediaClassAudio,
					Container: "mp3", Codec: "mp3", ContentFingerprint: fingerprint,
				})
				if err != nil {
					t.Fatal(err)
				}
				if tc.legacyAlso {
					legacyPath := filepath.Join(h.archiveRoot, "legacy.mp3")
					if err := os.WriteFile(legacyPath, enclosureBody, 0o600); err != nil {
						t.Fatal(err)
					}
					full, err := store.HashMediaFileContent(legacyPath)
					if err != nil {
						t.Fatal(err)
					}
					_, _, err = h.store.ImportMediaFile(ctx, store.ImportMediaFile{
						LibraryID: "library-local", Title: "Legacy", Path: legacyPath, Class: store.MediaClassAudio,
						Container: "mp3", Codec: "mp3", ContentFingerprint: full,
					})
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			if tc.concurrent {
				h.svc.beforeCAS = admit
			} else {
				admit()
				h.svc.beforeCAS = func() { t.Error("duplicate reached archive publication") }
			}
			req := httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+h.proxyToken(t), nil)
			rec := httptest.NewRecorder()
			h.svc.ServeProxy(rec, req)
			if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), body) {
				t.Fatalf("proxy response = %d, %d bytes", rec.Code, rec.Body.Len())
			}
			if tc.atArchive {
				got, err := os.ReadFile(h.archivePath)
				if err != nil || !bytes.Equal(got, catalogedBytes) {
					t.Fatalf("cataloged archive changed (size %d), err = %v", len(got), err)
				}
			} else if _, err := os.Stat(h.archivePath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("duplicate archive exists or stat failed: %v", err)
			}
			if prov, err := h.store.MediaFileProvisional(ctx, h.mediaID); err != nil || !prov {
				t.Fatalf("stream provisional = %t, err = %v", prov, err)
			}
			if existing.ID == "" {
				t.Fatal("duplicate admission did not run")
			}
			file, err := h.store.PrimaryMediaFile(ctx, existing.ID, store.LibraryFilter{AllLibraries: true})
			if err != nil || file.Path != path || file.ContentFingerprint != fingerprint {
				t.Fatalf("existing file = %+v, err = %v", file, err)
			}
		})
	}
}

// TestAbandonedPartialIsNotPromoted is the POD-2 acceptance point (d): an
// abandoned mid-stream partial is NOT auto-promoted. A client range request
// (a seek) is a sub-resource fetch, never the full body, so it must leave the
// Media provisional and never fingerprint/promote a partial.
func TestAbandonedPartialIsNotPromoted(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	token := h.proxyToken(t)
	req := httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+token, nil)
	req.Header.Set("Range", "bytes=0-9") // a seek/partial fetch, not the whole body
	rec := httptest.NewRecorder()
	h.svc.ServeProxy(rec, req)

	// The client still gets its ranged bytes (playback/seek works)...
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("status = %d, want 206 for a range request: %s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != string(enclosureBody[0:10]) {
		t.Fatalf("ranged client body = %q, want first 10 bytes", rec.Body.String())
	}

	// ...but the Media is NOT promoted: a partial never becomes a permanent
	// archive, and the file is never fingerprinted.
	if prov, err := h.store.MediaFileProvisional(ctx, h.mediaID); err != nil || !prov {
		t.Fatalf("provisional = %v (err %v), want true — a partial must NOT promote", prov, err)
	}
	file, err := h.store.PrimaryMediaFile(ctx, h.mediaID, store.LibraryFilter{AllowedIDs: []store.LibraryID{"library-local"}})
	if err != nil {
		t.Fatalf("PrimaryMediaFile: %v", err)
	}
	if want := "provisional:" + string(h.mediaID); file.ContentFingerprint != want {
		t.Fatalf("partial fingerprint = %q, want %q", file.ContentFingerprint, want)
	}
	if _, err := os.Stat(h.archivePath); !os.IsNotExist(err) {
		t.Fatalf("archive file exists after a partial: a partial must not be moved into place")
	}
}

func TestRangedRequestsNeverWritePartial(t *testing.T) {
	h := newHarness(t)
	token := h.proxyToken(t)

	for _, byteRange := range []string{"bytes=10-19", "bytes=0-9"} {
		req := httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+token, nil)
		req.Header.Set("Range", byteRange)
		rec := httptest.NewRecorder()
		h.svc.ServeProxy(rec, req)
		if rec.Code != http.StatusPartialContent {
			t.Fatalf("range %q status = %d, want 206", byteRange, rec.Code)
		}
	}

	if _, err := os.Stat(h.archivePath + ".partial"); !os.IsNotExist(err) {
		t.Fatalf("range request created archive partial: %v", err)
	}
}

// CORE-3046: one viewer's full GET promotes the copy and drops the
// registration; another viewer's unexpired token must keep seeking, now from
// the archive rather than a 404.
func TestPromotedArchiveServesOutstandingTokens(t *testing.T) {
	h := newHarness(t)
	first, second := h.proxyToken(t), h.proxyToken(t)

	full := httptest.NewRecorder()
	h.svc.ServeProxy(full, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+first, nil))
	if full.Code != http.StatusOK || h.svc.Registered(h.mediaID) {
		t.Fatalf("full GET status = %d, registered = %v; want 200 and a promoted copy", full.Code, h.svc.Registered(h.mediaID))
	}
	if _, err := os.Stat(h.archivePath); err != nil {
		t.Fatalf("archive copy missing after promotion: %v", err)
	}

	seek := httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+second, nil)
	seek.Header.Set("Range", "bytes=10-19")
	rec := httptest.NewRecorder()
	h.svc.ServeProxy(rec, seek)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("seek after promotion status = %d, want 206: %s", rec.Code, rec.Body.String())
	}
	if got, want := rec.Body.String(), string(enclosureBody[10:20]); got != want {
		t.Fatalf("seek body = %q, want %q", got, want)
	}
	if got := rec.Header().Get("Content-Security-Policy"); !strings.Contains(got, "sandbox") {
		t.Fatalf("archive response CSP = %q, want the proxy sandbox", got)
	}
}

func TestConcurrentFullRequestsHaveOneArchiveOwner(t *testing.T) {
	h := newHarness(t)
	peerBody := []byte(strings.Repeat("peer-multichunk-", 8192))
	origin := &concurrentOrigin{entered: make(chan struct{}), release: make(chan struct{}), peerBody: peerBody}
	h.svc.origin = origin
	token := h.proxyToken(t)
	ownerDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		h.svc.ServeProxy(rec, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+token, nil))
		ownerDone <- rec
	}()
	<-origin.entered

	peer := httptest.NewRecorder()
	h.svc.ServeProxy(peer, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+token, nil))
	close(origin.release)
	owner := <-ownerDone
	if owner.Code != http.StatusOK || peer.Code != http.StatusOK {
		t.Fatalf("owner/peer status = %d/%d", owner.Code, peer.Code)
	}
	if !bytes.Equal(peer.Body.Bytes(), peerBody) {
		t.Fatalf("peer body length = %d, want complete %d-byte multi-chunk response", peer.Body.Len(), len(peerBody))
	}
	archived, err := os.ReadFile(h.archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(archived) != string(enclosureBody) {
		t.Fatalf("archive was corrupted by peer: %q", archived)
	}
}

func TestRegisterWaiterReturnsAfterSuccessfulPromotion(t *testing.T) {
	h := newHarness(t)
	origin := &concurrentOrigin{entered: make(chan struct{}), release: make(chan struct{})}
	h.svc.origin = origin
	token := h.proxyToken(t)
	ownerDone := make(chan struct{})
	go func() {
		defer close(ownerDone)
		h.svc.ServeProxy(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+token, nil))
	}()
	<-origin.entered

	registerDone := make(chan error, 1)
	go func() {
		_, err := h.svc.Register(context.Background(), Registration{
			LibraryID: "library-local", GUID: "guid-episode-42", Title: "Episode 42",
			OriginURL: "https://example.invalid/replacement", ArchivePath: filepath.Join(h.archiveRoot, "replacement.mp3"),
		})
		registerDone <- err
	}()
	select {
	case err := <-registerDone:
		t.Fatalf("Register returned before promotion owner released: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(origin.release)
	<-ownerDone
	select {
	case err := <-registerDone:
		if !errors.Is(err, store.ErrProvisionalRegistrationConflict) {
			t.Fatalf("Register error = %v, want promotion conflict", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Register waiter spun after successful promotion closed its slot")
	}
}

func TestRegisterWaitForOwnerHonorsContext(t *testing.T) {
	h := newHarness(t)
	st, acquired := h.svc.acquirePromotion(h.mediaID)
	if !acquired {
		t.Fatal("could not acquire promotion owner")
	}
	defer h.svc.releasePromotion(h.mediaID, st.generation, false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := h.svc.Register(ctx, Registration{
		LibraryID: "library-local", GUID: "guid-episode-42", Title: "Episode 42",
		OriginURL: "https://example.invalid/replacement", ArchivePath: filepath.Join(h.archiveRoot, "replacement.mp3"),
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Register error = %v, want context.Canceled", err)
	}
}

func TestRegisterDuringStreamReturnsBusyBeforeOwnerCompletes(t *testing.T) {
	h := newHarness(t)
	origin := &concurrentOrigin{entered: make(chan struct{}), release: make(chan struct{})}
	h.svc.origin = origin
	token := h.proxyToken(t)
	ownerDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		h.svc.ServeProxy(rec, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+token, nil))
		ownerDone <- rec
	}()
	<-origin.entered
	released := false
	defer func() {
		if !released {
			close(origin.release)
		}
	}()

	registerDone := make(chan error, 1)
	go func() {
		_, err := h.svc.Register(context.Background(), Registration{
			LibraryID: "library-local", GUID: "guid-episode-42", Title: "Episode 42",
			OriginURL: "https://example.invalid/replacement", ArchivePath: filepath.Join(h.archiveRoot, "replacement.mp3"),
		})
		registerDone <- err
	}()
	select {
	case err := <-registerDone:
		var busy *RegistrationBusyError
		if !errors.As(err, &busy) {
			t.Fatalf("Register error = %v, want RegistrationBusyError", err)
		}
		if busy.MediaID != h.mediaID {
			t.Fatalf("busy MediaID = %q, want %q", busy.MediaID, h.mediaID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Register waited for the entire stream")
	}
	select {
	case <-ownerDone:
		t.Fatal("promotion owner completed before its origin was released")
	default:
	}

	close(origin.release)
	released = true
	owner := <-ownerDone
	if owner.Code != http.StatusOK {
		t.Fatalf("owner status = %d, want 200", owner.Code)
	}
	archived, err := os.ReadFile(h.archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(archived, enclosureBody) {
		t.Fatalf("archive = %q, want original stream bytes", archived)
	}
}

func TestRegisterStoreWriteDoesNotHoldServiceMutex(t *testing.T) {
	h := newHarness(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	registerProvisional := h.svc.registerProvisional
	h.svc.registerProvisional = func(ctx context.Context, provisional store.ProvisionalMedia) (store.MediaID, string, error) {
		close(entered)
		<-release
		return registerProvisional(ctx, provisional)
	}
	registerDone := make(chan error, 1)
	go func() {
		_, err := h.svc.Register(context.Background(), Registration{
			LibraryID: "library-local", GUID: "guid-unlocked-store-write", Title: "Unlocked",
			OriginURL: h.originURL + "/enclosure.mp3", ArchivePath: filepath.Join(h.archiveRoot, "unlocked.mp3"),
		})
		registerDone <- err
	}()
	<-entered

	lookupDone := make(chan bool, 1)
	go func() {
		_, ok := h.svc.lookup(h.mediaID)
		lookupDone <- ok
	}()
	select {
	case ok := <-lookupDone:
		if !ok {
			t.Fatal("existing registration disappeared during store write")
		}
	case <-time.After(time.Second):
		t.Fatal("lookup blocked behind registration store write")
	}
	close(release)
	released = true
	if err := <-registerDone; err != nil {
		t.Fatal(err)
	}
}

func TestRegisterCompensatesCanceledPublication(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	registerProvisional := h.svc.registerProvisional
	h.svc.registerProvisional = func(ctx context.Context, provisional store.ProvisionalMedia) (store.MediaID, string, error) {
		mediaID, previousPath, err := registerProvisional(ctx, provisional)
		cancel()
		return mediaID, previousPath, err
	}
	reg := Registration{
		LibraryID: "library-local", GUID: "guid-canceled-publication", Title: "Canceled",
		OriginURL: h.originURL + "/enclosure.mp3", ArchivePath: filepath.Join(h.archiveRoot, "canceled.mp3"),
	}
	if _, err := h.svc.Register(ctx, reg); !errors.Is(err, context.Canceled) {
		t.Fatalf("Register error = %v, want context.Canceled", err)
	}
	mediaID, previousPath, err := h.store.RegisterProvisionalMedia(context.Background(), store.ProvisionalMedia{
		LibraryID: reg.LibraryID, GUID: reg.GUID, Title: reg.Title, TeePath: reg.ArchivePath + ".partial",
	})
	if err != nil || previousPath != "" {
		t.Fatalf("registration after compensation mediaID=%q previousPath=%q err=%v", mediaID, previousPath, err)
	}
}

func TestRegisterRereadsReplacementSlotAfterPromotionWake(t *testing.T) {
	h := newHarness(t)
	origin := &concurrentOrigin{entered: make(chan struct{}), release: make(chan struct{})}
	h.svc.origin = origin
	replacement := &streamSlot{
		current: &stream{generation: 2}, owner: true, changed: make(chan struct{}),
	}
	h.svc.afterCAS = func() {
		h.svc.mu.Lock()
		old := h.svc.slots[h.mediaID]
		old.owner = false
		close(old.changed)
		h.svc.slots[h.mediaID] = replacement
		h.svc.mu.Unlock()
	}
	defer h.svc.releasePromotion(h.mediaID, replacement.current.generation, true)
	token := h.proxyToken(t)
	released := false
	defer func() {
		if !released {
			close(origin.release)
		}
	}()
	ownerDone := make(chan struct{})
	go func() {
		defer close(ownerDone)
		h.svc.ServeProxy(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+token, nil))
	}()
	<-origin.entered

	registerDone := make(chan error, 1)
	go func() {
		_, err := h.svc.Register(context.Background(), Registration{
			LibraryID: "library-local", GUID: "guid-episode-42", Title: "Episode 42",
			OriginURL: "https://example.invalid/replacement", ArchivePath: filepath.Join(h.archiveRoot, "replacement.mp3"),
		})
		registerDone <- err
	}()
	select {
	case err := <-registerDone:
		t.Fatalf("Register returned before promotion wake: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(origin.release)
	released = true
	<-ownerDone
	select {
	case err := <-registerDone:
		var busy *RegistrationBusyError
		if !errors.As(err, &busy) {
			t.Fatalf("Register error = %v, want replacement-slot busy error", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Register did not observe the replacement slot")
	}
}

func TestPromoteRestoresPartialWhenStoreUpdateFails(t *testing.T) {
	h := newHarness(t)
	st, ok := h.svc.lookup(h.mediaID)
	if !ok {
		t.Fatal("registered stream missing")
	}
	if err := os.MkdirAll(filepath.Dir(st.teePath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.teePath, enclosureBody, 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	partialInfo, err := os.Stat(st.teePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.promote(ctx, h.mediaID, st, partialInfo); err == nil {
		t.Fatal("promote succeeded with canceled store context")
	}
	if _, err := os.Stat(st.teePath); err != nil {
		t.Fatalf("partial not restored after store failure: %v", err)
	}
	if _, err := os.Stat(st.archivePath); !os.IsNotExist(err) {
		t.Fatalf("archive exists after store failure: %v", err)
	}
	if provisional, err := h.store.MediaFileProvisional(context.Background(), h.mediaID); err != nil || !provisional {
		t.Fatalf("provisional = %v (err %v), want unchanged", provisional, err)
	}
}

func TestCloseErrorDoesNotPromote(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	realClose := closeTeeFile
	closeTeeFile = func(f *os.File) error {
		_ = realClose(f)
		return errors.New("forced close error")
	}
	t.Cleanup(func() { closeTeeFile = realClose })

	token := h.proxyToken(t)
	req := httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+token, nil)
	rec := httptest.NewRecorder()
	h.svc.ServeProxy(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if prov, err := h.store.MediaFileProvisional(ctx, h.mediaID); err != nil || !prov {
		t.Fatalf("provisional = %v (err %v), want true after tee close error", prov, err)
	}
	if _, err := os.Stat(h.archivePath); !os.IsNotExist(err) {
		t.Fatalf("archive file exists after tee close error: %v", err)
	}
	if _, err := os.Stat(h.archivePath + ".partial"); !os.IsNotExist(err) {
		t.Fatalf("partial exists after tee close error: %v", err)
	}
}

func TestPromotionRejectsTeeGrowthAfterClose(t *testing.T) {
	h := newHarness(t)
	realClose := closeTeeFile
	grew := false
	closeTeeFile = func(f *os.File) error {
		if err := realClose(f); err != nil {
			return err
		}
		if err := os.Truncate(f.Name(), int64(len(enclosureBody)+1)); err != nil {
			t.Fatal(err)
		}
		grew = true
		return nil
	}
	t.Cleanup(func() { closeTeeFile = realClose })

	req := httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+h.proxyToken(t), nil)
	rec := httptest.NewRecorder()
	h.svc.ServeProxy(rec, req)
	if !grew || rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), enclosureBody) {
		t.Fatalf("grew = %t, status = %d, body = %q", grew, rec.Code, rec.Body.Bytes())
	}
	if prov, err := h.store.MediaFileProvisional(t.Context(), h.mediaID); err != nil || !prov {
		t.Fatalf("provisional = %t, err = %v; want unchanged", prov, err)
	}
	if _, err := os.Stat(h.archivePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("archive exists or stat failed: %v", err)
	}
	if info, err := os.Stat(h.archivePath + ".partial"); err != nil || info.Size() != int64(len(enclosureBody)+1) {
		t.Fatalf("changed partial = %v, err = %v", info, err)
	}
}

// TestProxyRejectsTokenForWrongTarget confirms the proxy refuses a token minted
// for a different byte target (defence-in-depth: a direct-play token cannot be
// replayed against the proxy endpoint).
func TestProxyRejectsTokenForWrongTarget(t *testing.T) {
	h := newHarness(t)
	authService := auth.NewService(h.store)
	scope, err := authService.Scope(context.Background(), "session-default")
	if err != nil {
		t.Fatal(err)
	}
	token, err := h.tokens.Issue(context.Background(), streamtoken.Grant{
		Target:    streamtoken.TargetMediaDirect, // wrong target
		MediaID:   h.mediaID,
		DeviceID:  scope.DeviceID,
		SessionID: scope.SessionID,
		ProfileID: scope.ProfileID,
		ExpiresAt: time.Unix(100, 0).UTC().Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+token, nil)
	rec := httptest.NewRecorder()
	h.svc.ServeProxy(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 for a wrong-target token", rec.Code)
	}
}

// TestRegisterRefusesPrivateOrigin confirms the SSRF guard is live: an origin
// that resolves to a non-public address is refused at fetch time (the proxy
// fetches server-side through the ADR-0012 §9 hardened engine). A malicious
// feed cannot make the server hit internal addresses.
func TestRegisterRefusesPrivateOrigin(t *testing.T) {
	st := storetest.Open(t)
	authService := auth.NewService(st)
	now := time.Unix(100, 0).UTC()
	tokens := streamtoken.NewService([]byte("test-token-key"), func() time.Time { return now })
	// NO WithInsecureLoopback: the production SSRF posture refuses literal IPs /
	// private ranges outright.
	engine := scrape.New()
	archiveRoot := t.TempDir()
	svc, err := New(st, authService, tokens, engine, archiveRoot)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	mediaID, err := svc.Register(context.Background(), Registration{
		LibraryID:   "library-local",
		GUID:        "guid-ssrf",
		Title:       "Malicious",
		OriginURL:   "http://169.254.169.254/latest/meta-data/", // cloud metadata
		ArchivePath: filepath.Join(archiveRoot, "x.mp3"),
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	scope, err := authService.Scope(context.Background(), "session-default")
	if err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Issue(context.Background(), streamtoken.Grant{
		Target: streamtoken.TargetMediaProxy, MediaID: mediaID,
		DeviceID: scope.DeviceID, SessionID: scope.SessionID, ProfileID: scope.ProfileID,
		ExpiresAt: now.Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+token, nil)
	rec := httptest.NewRecorder()
	svc.ServeProxy(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 — the SSRF gate must refuse a private origin", rec.Code)
	}
}

type liveProxyHarness struct {
	svc       *Service
	store     *store.Store
	tokens    *streamtoken.Service
	libraryID store.LibraryID
	mediaID   store.MediaID
	token     string
}

func newLiveProxyHarness(t *testing.T, opener OriginOpener, maxStreams int) *liveProxyHarness {
	t.Helper()
	ctx := t.Context()
	st := storetest.Open(t)
	library, err := st.CreateLibrary(ctx, "Live Proxy", false, "live-proxy-plugin", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReplaceLiveLineup(ctx, library.ID, []livesource.Source{{
		Key: "one", Title: "One", Locator: "fixture/one", MaxTunes: maxStreams,
	}}, nil, livesource.RollingWindow(time.Now().UTC())); err != nil {
		t.Fatal(err)
	}
	sources, err := st.LiveSources(ctx, store.LibraryFilter{AllLibraries: true}, library.ID)
	if err != nil || len(sources) != 1 {
		t.Fatalf("sources = %+v, %v", sources, err)
	}
	authService := auth.NewService(st)
	now := time.Unix(100, 0).UTC()
	tokens := streamtoken.NewService([]byte("test-token-key"), func() time.Time { return now })
	svc, err := New(st, authService, tokens, opener, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	mediaID := sources[0].MediaID
	if _, _, err := svc.RegisterLive(ctx, LiveRegistration{
		LibraryID: library.ID, MediaID: mediaID, OriginURL: "https://origin.example.test/live", MaxStreams: maxStreams,
	}); err != nil {
		t.Fatal(err)
	}
	scope, err := authService.Scope(ctx, "session-default")
	if err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Issue(ctx, streamtoken.Grant{
		Target: streamtoken.TargetMediaProxy, MediaID: mediaID,
		DeviceID: scope.DeviceID, SessionID: scope.SessionID, ProfileID: scope.ProfileID,
		ExpiresAt: now.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	return &liveProxyHarness{svc: svc, store: st, tokens: tokens, libraryID: library.ID, mediaID: mediaID, token: token}
}

func TestLiveReadV1TuneRateLimit(t *testing.T) {
	origin := &concurrentOrigin{entered: make(chan struct{}), release: make(chan struct{}), live: true}
	h := newLiveProxyHarness(t, origin, 1)
	if _, err := h.store.ReplaceLiveLineup(t.Context(), h.libraryID, []livesource.Source{
		{Key: "one", Title: "One", Locator: "fixture/one", MaxTunes: 1},
		{Key: "two", Title: "Two", Locator: "fixture/two", MaxTunes: 1},
	}, nil, livesource.RollingWindow(time.Now().UTC())); err != nil {
		t.Fatal(err)
	}
	sources, err := h.store.LiveSources(t.Context(), store.LibraryFilter{AllLibraries: true}, h.libraryID)
	if err != nil || len(sources) != 2 {
		t.Fatalf("sources = %+v, %v", sources, err)
	}
	secondMedia := sources[0].MediaID
	if secondMedia == h.mediaID {
		secondMedia = sources[1].MediaID
	}
	if _, _, err := h.svc.RegisterLive(t.Context(), LiveRegistration{
		LibraryID: h.libraryID, MediaID: secondMedia, OriginURL: "https://origin.example.test/two", MaxStreams: 1,
	}); err != nil {
		t.Fatal(err)
	}
	scope, err := auth.NewService(h.store).Scope(t.Context(), "session-default")
	if err != nil {
		t.Fatal(err)
	}
	secondToken, err := h.tokens.Issue(t.Context(), streamtoken.Grant{
		Target: streamtoken.TargetMediaProxy, MediaID: secondMedia,
		DeviceID: scope.DeviceID, SessionID: scope.SessionID, ProfileID: scope.ProfileID,
		ExpiresAt: time.Unix(100, 0).UTC().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		h.svc.ServeProxy(rec, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+h.token, nil))
		firstDone <- rec
	}()
	<-origin.entered
	second := httptest.NewRecorder()
	h.svc.ServeProxy(second, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+secondToken, nil))
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("second tune = %d, want 429", second.Code)
	}
	origin.mu.Lock()
	calls := origin.calls
	origin.mu.Unlock()
	if calls != 1 {
		t.Fatalf("origin opens = %d, want 1", calls)
	}
	close(origin.release)
	if first := <-firstDone; first.Code != http.StatusOK {
		t.Fatalf("first tune = %d", first.Code)
	}
}

type cancellationOrigin struct {
	entered chan struct{}
	mu      sync.Mutex
	calls   int
}

func (o *cancellationOrigin) OpenOriginRange(ctx context.Context, _, _ string) (scrape.OriginResponse, error) {
	o.mu.Lock()
	o.calls++
	o.mu.Unlock()
	close(o.entered)
	<-ctx.Done()
	return scrape.OriginResponse{}, ctx.Err()
}

func TestLiveReadV1CancellationReachesOrigin(t *testing.T) {
	origin := &cancellationOrigin{entered: make(chan struct{})}
	h := newLiveProxyHarness(t, origin, 0)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		h.svc.ServeProxy(rec, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+h.token, nil).WithContext(ctx))
		done <- rec
	}()
	<-origin.entered
	cancel()
	if rec := <-done; rec.Code != http.StatusBadGateway {
		t.Fatalf("cancelled proxy = %d, want 502", rec.Code)
	}
}

type countingOrigin struct {
	mu    sync.Mutex
	calls int
}

func (o *countingOrigin) OpenOriginRange(context.Context, string, string) (scrape.OriginResponse, error) {
	o.mu.Lock()
	o.calls++
	o.mu.Unlock()
	return scrape.OriginResponse{
		Body:       io.NopCloser(bytes.NewReader([]byte{0x00, 0x01, 0x02, 0x03})),
		StatusCode: http.StatusOK, ContentType: "application/octet-stream",
	}, nil
}

func TestLiveReadV1SessionRevocationStopsOriginOpen(t *testing.T) {
	origin := &countingOrigin{}
	h := newLiveProxyHarness(t, origin, 0)
	if err := h.store.RevokeDevice(t.Context(), "device-tv"); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.svc.ServeProxy(rec, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+h.token, nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked proxy = %d, want 401", rec.Code)
	}
	origin.mu.Lock()
	calls := origin.calls
	origin.mu.Unlock()
	if calls != 0 {
		t.Fatalf("revoked token opened origin %d times", calls)
	}
}

func TestLiveReadV1SSRFRefusesPrivateOrigin(t *testing.T) {
	h := newLiveProxyHarness(t, scrape.New(), 0)
	if _, _, err := h.svc.RegisterLive(t.Context(), LiveRegistration{
		LibraryID: h.libraryID, MediaID: h.mediaID, OriginURL: "http://169.254.169.254/latest/meta-data/",
	}); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.svc.ServeProxy(rec, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+h.token, nil))
	if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), "169.254") {
		t.Fatalf("private origin response = %d %q", rec.Code, rec.Body.String())
	}
}

func TestLiveRegistrationBoundsHeaders(t *testing.T) {
	h := newLiveProxyHarness(t, &countingOrigin{}, 0)
	tooMany := make(http.Header)
	for i := range maxLiveOriginHeaders + 1 {
		tooMany.Set(fmt.Sprintf("X-Live-%d", i), "value")
	}
	for name, headers := range map[string]http.Header{
		"too many":       tooMany,
		"too large":      {"X-Live": {strings.Repeat("x", maxLiveOriginHeaderBytes+1)}},
		"reserved range": {"Range": {"bytes=0-1"}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := h.svc.RegisterLive(t.Context(), LiveRegistration{
				LibraryID: h.libraryID, MediaID: h.mediaID, OriginURL: "https://origin.example.test/live", OriginHeaders: headers,
			}); err == nil {
				t.Fatal("RegisterLive accepted out-of-bounds headers")
			}
		})
	}
}

func TestLiveRegistrationLeaseCannotRetireNewGeneration(t *testing.T) {
	h := newLiveProxyHarness(t, &countingOrigin{}, 0)
	stale := h.svc.LiveRegistrationLease(h.mediaID, h.libraryID)
	if _, _, err := h.svc.RegisterLive(t.Context(), LiveRegistration{
		LibraryID: h.libraryID, MediaID: h.mediaID,
		OriginURL: "https://origin.example.test/replacement",
	}); err != nil {
		t.Fatal(err)
	}
	if h.svc.RetireLive(stale) || !h.svc.Registered(h.mediaID) {
		t.Fatal("stale lease retired a replacement registration")
	}
	current := h.svc.LiveRegistrationLease(h.mediaID, h.libraryID)
	if !h.svc.RetireLive(current) || h.svc.Registered(h.mediaID) {
		t.Fatal("current lease did not retire its own registration")
	}
}

func TestLiveRegistrationExpiryCleansUpAfterActiveTune(t *testing.T) {
	h := newLiveProxyHarness(t, &countingOrigin{}, 0)
	now := time.Unix(10_000, 0).UTC()
	h.svc.now = func() time.Time { return now }
	if _, _, err := h.svc.RegisterLive(t.Context(), LiveRegistration{
		LibraryID: h.libraryID, MediaID: h.mediaID,
		OriginURL: "https://origin.example.test/expiring", ExpiresAt: now.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	active, live, admitted := h.svc.acquireLiveStream(h.mediaID)
	if !live || !admitted {
		t.Fatal("live registration was not admitted")
	}
	now = now.Add(2 * time.Minute)
	if !h.svc.Registered(h.mediaID) {
		t.Fatal("active tune was evicted before completion")
	}
	h.svc.releaseLiveStream(active)
	if h.svc.Registered(h.mediaID) {
		t.Fatal("expired registration retained secrets after tune completion")
	}
}

func TestLiveRegistrationTimerEvictsUnusedSecretsGenerationSafely(t *testing.T) {
	h := newLiveProxyHarness(t, &countingOrigin{}, 0)
	now := time.Unix(15_000, 0).UTC()
	h.svc.now = func() time.Time { return now }
	var callbacks []func()
	h.svc.afterFunc = func(_ time.Duration, callback func()) *time.Timer {
		callbacks = append(callbacks, callback)
		return time.AfterFunc(time.Hour, func() {})
	}
	for _, origin := range []string{"first", "replacement"} {
		if _, _, err := h.svc.RegisterLive(t.Context(), LiveRegistration{
			LibraryID: h.libraryID, MediaID: h.mediaID,
			OriginURL: "https://origin.example.test/" + origin, ExpiresAt: now.Add(time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if len(callbacks) != 2 {
		t.Fatalf("expiry callbacks = %d, want 2", len(callbacks))
	}
	callbacks[0]()
	if !h.svc.Registered(h.mediaID) {
		t.Fatal("stale expiry callback deleted replacement generation")
	}
	callbacks[1]()
	h.svc.mu.Lock()
	_, retained := h.svc.slots[h.mediaID]
	h.svc.mu.Unlock()
	if retained {
		t.Fatal("unused registration retained secrets after scheduled expiry")
	}
}

func TestLiveRegistrationCloseClearsSecrets(t *testing.T) {
	h := newLiveProxyHarness(t, &countingOrigin{}, 0)
	if err := h.svc.Close(); err != nil {
		t.Fatal(err)
	}
	if h.svc.Registered(h.mediaID) {
		t.Fatal("closed service retained live registration")
	}
}

func TestLiveRegistrationCapacityEvictsIdleOldest(t *testing.T) {
	h := newLiveProxyHarness(t, &countingOrigin{}, 0)
	now := time.Unix(20_000, 0).UTC()
	h.svc.mu.Lock()
	h.svc.slots = make(map[store.MediaID]*streamSlot, maxLiveRegistrations)
	for i := range maxLiveRegistrations {
		mediaID := store.MediaID(fmt.Sprintf("live-capacity-%04d", i))
		h.svc.slots[mediaID] = &streamSlot{
			current: &stream{mediaID: mediaID, live: true, libraryID: h.libraryID, generation: 1, expiresAt: now.Add(time.Duration(i+1) * time.Second)},
			changed: make(chan struct{}),
		}
	}
	admitted := h.svc.makeLiveCapacityLocked()
	_, oldestRetained := h.svc.slots["live-capacity-0000"]
	remaining := len(h.svc.slots)
	h.svc.mu.Unlock()
	if !admitted || oldestRetained || remaining != maxLiveRegistrations-1 {
		t.Fatalf("capacity eviction admitted=%v oldest=%v remaining=%d", admitted, oldestRetained, remaining)
	}
}

func liveOriginCanary(t *testing.T) string {
	t.Helper()
	return "origin-" + strings.NewReplacer("/", "-", " ", "-").Replace(t.Name())
}

func TestLiveReadV1CanonicalizesOriginResponseHeaders(t *testing.T) {
	originCanary := "https://provider.invalid/path?opaque=" + liveOriginCanary(t)
	h := newLiveProxyHarness(t, fixedOrigin{scrape.OriginResponse{
		Body: io.NopCloser(bytes.NewReader([]byte{0x00, 0x01, 0x02, 0x03})), StatusCode: http.StatusPartialContent,
		ContentType:  `application/octet-stream; origin="` + originCanary + `"`,
		ContentRange: "bytes 000-003/004",
		AcceptRanges: "BYTES",
	}}, 0)
	rec := httptest.NewRecorder()
	h.svc.ServeProxy(rec, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+h.token, nil))
	if rec.Code != http.StatusPartialContent || !bytes.Equal(rec.Body.Bytes(), []byte{0x00, 0x01, 0x02, 0x03}) ||
		rec.Header().Get("Content-Type") != "application/octet-stream" ||
		rec.Header().Get("Content-Range") != "bytes 0-3/4" ||
		rec.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("canonical live response = %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}
	if strings.Contains(fmt.Sprint(rec.Header()), originCanary) {
		t.Fatalf("origin metadata reached client: %v", rec.Header())
	}

	h.svc.origin = fixedOrigin{scrape.OriginResponse{
		Body: io.NopCloser(bytes.NewReader([]byte{0x00, 0x01, 0x02, 0x03})), StatusCode: http.StatusPartialContent,
		ContentType: "application/octet-stream", ContentRange: "bytes 0-3/4; origin=" + originCanary,
	}}
	rec = httptest.NewRecorder()
	h.svc.ServeProxy(rec, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+h.token, nil))
	if rec.Code != http.StatusBadGateway || strings.Contains(fmt.Sprint(rec.Header()), originCanary) || strings.Contains(rec.Body.String(), originCanary) {
		t.Fatalf("reflected range response = %d %q %v", rec.Code, rec.Body.String(), rec.Header())
	}
}

func TestLiveReadV1RejectsClientVisibleOriginPlaylist(t *testing.T) {
	originCanary := "https://provider.invalid/segment.ts?opaque=" + liveOriginCanary(t)
	for _, contentType := range []string{
		"application/mpegurl", "application/vnd.apple.mpegurl", "application/x-mpegurl",
		"audio/mpegurl", "audio/vnd.apple.mpegurl", "audio/x-mpegurl",
		"video/mpegurl", "video/vnd.apple.mpegurl", "video/x-mpegurl",
		"audio/m3u", "audio/x-m3u", "audio/scpls", "audio/x-scpls",
		"application/smil", "application/smil+xml", "video/smil",
		"application/vnd.ms-asf", "video/x-ms-asf",
	} {
		t.Run(contentType, func(t *testing.T) {
			h := newLiveProxyHarness(t, fixedOrigin{scrape.OriginResponse{
				Body: io.NopCloser(strings.NewReader("#EXTM3U\n" + originCanary)), StatusCode: http.StatusOK,
				ContentType: contentType,
			}}, 0)
			rec := httptest.NewRecorder()
			h.svc.ServeProxy(rec, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+h.token, nil))
			if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), originCanary) {
				t.Fatalf("playlist proxy = %d %q", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestLiveReadV1RejectsPlaylistBodyWithMediaMIME(t *testing.T) {
	originCanary := "https://provider.invalid/segment.ts?opaque=" + liveOriginCanary(t)
	textCanary := liveOriginCanary(t)
	for name, body := range map[string]string{
		"extended m3u":          "\ufeff  #EXTM3U\n" + originCanary,
		"pls":                   " [playlist]\nFile1=" + originCanary,
		"bare URL":              "  " + originCanary + "\n",
		"relative m3u":          "segment-one.ts\nsegment-two.ts\n",
		"one-line relative m3u": "segment.ts?opaque=" + textCanary,
		"xml asx":               `<?xml version="1.0"?><ASX><Entry><Ref href="` + originCanary + `"/></Entry></ASX>`,
		"xml smil":              `<SMIL><body><video src="` + originCanary + `"/></body></SMIL>`,
	} {
		t.Run(name, func(t *testing.T) {
			h := newLiveProxyHarness(t, fixedOrigin{scrape.OriginResponse{
				Body: io.NopCloser(strings.NewReader(body)), StatusCode: http.StatusOK,
				ContentType: "audio/mpeg",
			}}, 0)
			rec := httptest.NewRecorder()
			h.svc.ServeProxy(rec, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+h.token, nil))
			if rec.Code != http.StatusBadGateway || strings.Contains(rec.Body.String(), originCanary) || strings.Contains(rec.Body.String(), textCanary) {
				t.Fatalf("disguised playlist proxy = %d %q", rec.Code, rec.Body.String())
			}
		})
	}
}

type decisiveBinaryBody struct{ reads int }

func (b *decisiveBinaryBody) Read(p []byte) (int, error) {
	b.reads++
	if b.reads == 1 {
		p[0] = 0xff
		return 1, nil
	}
	return 0, errors.New("sniff read past decisive binary byte")
}

func (*decisiveBinaryBody) Close() error { return nil }

func TestLiveReadV1SniffDoesNotReadAheadAfterDecisiveBinary(t *testing.T) {
	body := &decisiveBinaryBody{}
	buffered, ok := liveProxyMediaBody(body)
	if !ok || body.reads != 1 {
		t.Fatalf("binary sniff accepted=%v reads=%d, want true/1", ok, body.reads)
	}
	if err := buffered.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLiveReadV1SniffPreservesShortBinaryBody(t *testing.T) {
	want := []byte{'G', 0x00}
	buffered, ok := liveProxyMediaBody(io.NopCloser(strings.NewReader(string(want))))
	if !ok {
		t.Fatal("short binary body was refused")
	}
	got, err := io.ReadAll(buffered)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("short binary body = %v, %v", got, err)
	}
}

// ensure the scrape engine satisfies OriginOpener (compile-time contract).
var _ OriginOpener = (*scrape.Engine)(nil)
var _ OriginHeadersOpener = (*scrape.Engine)(nil)

// TestRetireKeepsArchiveOwnedByAnotherRow: a promotion that kept an existing
// archive (another catalog row owns the file) must not lose it when the
// unpromoted stream is retired.
func TestRetireKeepsArchiveOwnedByAnotherRow(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	if err := h.store.SetLibraryRoots(ctx, "library-local", []string{h.archiveRoot}); err != nil {
		t.Fatal(err)
	}
	h.svc.beforeCAS = func() {
		if err := os.MkdirAll(filepath.Dir(h.archivePath), 0o700); err != nil {
			t.Error(err)
			return
		}
		if err := os.WriteFile(h.archivePath, enclosureBody, 0o600); err != nil {
			t.Error(err)
			return
		}
		fingerprint, err := store.SampleMediaFileContentChecked(ctx, h.archivePath, nil)
		if err != nil {
			t.Error(err)
			return
		}
		if _, _, err := h.store.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: "library-local", Title: "Owner", Path: h.archivePath, Class: store.MediaClassAudio,
			Container: "mp3", Codec: "mp3", ContentFingerprint: fingerprint,
		}); err != nil {
			t.Error(err)
		}
	}
	rec := httptest.NewRecorder()
	h.svc.ServeProxy(rec, httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+h.proxyToken(t), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("proxy = %d", rec.Code)
	}
	if !h.svc.Registered(h.mediaID) {
		t.Skip("promotion did not keep the slot; scenario not reached")
	}
	h.svc.Retire(h.mediaID)
	if h.svc.Registered(h.mediaID) {
		t.Fatal("slot survived Retire")
	}
	got, err := os.ReadFile(h.archivePath)
	if err != nil || !bytes.Equal(got, enclosureBody) {
		t.Fatalf("another row's archive was removed or changed: %v", err)
	}
}

// TestProxyRejectsInvalidatedCompatDecision proves ServeProxy re-checks the
// compat decision through the shared Stream Token verification.
func TestProxyRejectsInvalidatedCompatDecision(t *testing.T) {
	h := newHarness(t)
	resolver := &invalidatableResolver{id: "decision-1", ok: true}
	h.tokens.SetCompatDecisionResolver(resolver)
	token := h.proxyToken(t)
	resolver.ok, resolver.id = false, ""
	req := httptest.NewRequest(http.MethodGet, "/api/media/proxy/"+token, nil)
	rec := httptest.NewRecorder()
	h.svc.ServeProxy(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 for an invalidated compat decision", rec.Code)
	}
}

type invalidatableResolver struct {
	id string
	ok bool
}

func (r *invalidatableResolver) Resolve(context.Context, string, streamtoken.DecisionWant) (string, bool, error) {
	return r.id, r.ok, nil
}
