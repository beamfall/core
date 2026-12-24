package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/beam"
	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/mediahttp"
	"github.com/beamfall/core/internal/pairing"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/playback/sessiontest"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	"github.com/beamfall/core/internal/streamtoken"
)

const guestTestPassword = "correct horse"

// guestFixture is a server holding one Entity with two Media, one Media
// outside it, and a clock the test moves.
type guestFixture struct {
	t       *testing.T
	srv     *Server
	st      *store.Store
	now     atomic.Int64
	root    string
	entity  store.EntityID
	first   store.MediaID
	second  store.MediaID
	outside store.MediaID
}

func (f *guestFixture) clock() time.Time { return time.UnixMilli(f.now.Load()).UTC() }

// advance moves the clock and keeps the admin's session elevated.
func (f *guestFixture) advance(d time.Duration) {
	f.t.Helper()
	f.now.Add(d.Milliseconds())
	if err := f.st.SetSessionAdminUntil(context.Background(), "session-manager", f.clock().Add(time.Hour)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *guestFixture) addMedia(name string, size int) store.MediaID {
	f.t.Helper()
	path := filepath.Join(f.root, name+".mp4")
	if err := os.WriteFile(path, []byte(strings.Repeat("b", size)), 0o600); err != nil {
		f.t.Fatal(err)
	}
	media, _, err := f.st.ImportMediaFile(context.Background(), store.ImportMediaFile{
		LibraryID: "library-local", Path: path, Title: name, Container: "mp4", Codec: "h264",
		ContentFingerprint: "sha256:" + name, DurationSecondsHint: 100, OSHash: "oshash-" + name,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return media.ID
}

func (f *guestFixture) relate(media store.MediaID) {
	f.t.Helper()
	if err := f.st.UpsertEntityRelation(context.Background(), store.EntityRelation{FromEntityID: f.entity, Name: "contains", ToMediaID: media}); err != nil {
		f.t.Fatal(err)
	}
}

func newGuestFixture(t *testing.T) *guestFixture {
	t.Helper()
	ctx := context.Background()
	f := &guestFixture{t: t, st: storetest.Open(t), root: t.TempDir(), entity: "entity-guest-whole"}
	f.now.Store(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).UnixMilli())
	f.advance(0)
	if err := f.st.SetLibraryRoots(ctx, "library-local", []string{f.root}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.RegisterEntityKindPolicies(ctx, []store.EntityKindPolicy{{Kind: "container", Container: true}, {Kind: "category"}}); err != nil {
		t.Fatal(err)
	}
	f.first, f.second, f.outside = f.addMedia("part-1", 64), f.addMedia("part-2", 64), f.addMedia("outside", 64)
	for id, kind := range map[store.EntityID]string{f.entity: "container", "entity-guest-category": "category"} {
		if err := f.st.UpsertEntity(ctx, store.Entity{ID: id, LibraryID: "library-local", Kind: kind, Title: "Shared Whole"}); err != nil {
			t.Fatal(err)
		}
	}
	f.relate(f.first)
	f.relate(f.second)

	authService := auth.NewServiceWithClock(f.st, f.clock)
	manifests := manifest.NewService(f.st, f.clock, nil)
	tokens := streamtoken.NewService([]byte("test-token-key"), f.clock)
	tokens.SetRecorder(f.st)
	tokens.SetPlaybackGrantResolver(f.st)
	graphHandler := graph.NewHandler(manifests, authService, f.st, nil)
	f.srv = New(manifests, playback.NewService(f.st, tokens, f.clock), beam.NewService(f.st, authService, f.clock),
		pairing.NewService(f.st, f.clock), testServerGraphHandler{Handler: graphHandler},
		mediahttp.NewHandler(f.st, authService, tokens, artwork.NewService(f.st, nil, t.TempDir()), sessiontest.New(t, nil, t.TempDir(), nil)),
		authService, f.st)
	f.srv.SetEvents(f.st)
	f.srv.SetV1Store(f.st)
	f.srv.SetPartyGuestStore(f.st)
	f.srv.SetGuestLinks(GuestLinkConfig{Store: f.st, Now: f.clock})
	return f
}

// throughRelay makes a request look as it does through the relay: TLS, a relay
// marker, and one address for everybody.
func throughRelay(r *http.Request) *http.Request {
	r = r.WithContext(ContextWithRelayedRequest(r.Context()))
	r.TLS = &tls.ConnectionState{}
	return r
}

func (f *guestFixture) do(method, path, body string, authorize func(*http.Request)) *httptest.ResponseRecorder {
	f.t.Helper()
	var req *http.Request
	if method == http.MethodGet {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = newJSONRequest(method, path, strings.NewReader(body))
	}
	if authorize != nil {
		authorize(req)
	}
	rec := httptest.NewRecorder()
	f.srv.ServeHTTP(rec, throughRelay(req))
	return rec
}

func (f *guestFixture) guest(method, path, body, token string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.do(method, path, body, func(r *http.Request) { r.Header.Set(auth.GuestHeader, token) })
}

func (f *guestFixture) want(rec *httptest.ResponseRecorder, status int, step string) {
	f.t.Helper()
	if rec.Code != status {
		f.t.Fatalf("%s: status %d, want %d: %s", step, rec.Code, status, rec.Body.String())
	}
}

// share creates a link and returns its id and address secret.
func (f *guestFixture) share(fields string) (id, address string) {
	f.t.Helper()
	rec := f.do(http.MethodPost, "/api/guest-links", `{"password":"`+guestTestPassword+`",`+fields+`}`, authorizeManager)
	f.want(rec, http.StatusOK, "create link")
	var created struct {
		Link guestLinkView `json:"link"`
		Path string        `json:"path"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		f.t.Fatal(err)
	}
	address, ok := strings.CutPrefix(created.Path, guestLinkPagePath)
	if !ok || len(address) < 64 {
		f.t.Fatalf("link path = %q", created.Path)
	}
	return created.Link.ID, address
}

func (f *guestFixture) shareWhole() (id, address string) {
	f.t.Helper()
	return f.share(`"entityID":"` + string(f.entity) + `"`)
}

func (f *guestFixture) tryOpen(address, password string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.do(http.MethodPost, "/api/guest/open", `{"link":"`+address+`","password":"`+password+`"}`, nil)
}

func (f *guestFixture) open(address string) string {
	f.t.Helper()
	rec := f.tryOpen(address, guestTestPassword)
	f.want(rec, http.StatusOK, "open link")
	return decodeDevicePairing[map[string]string](f.t, rec)["token"]
}

func (f *guestFixture) play(token string, media store.MediaID) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.guest(http.MethodPost, "/api/guest/playback-info",
		`{"mediaID":"`+string(media)+`","capabilityProfile":{"client":"beamfall-test","containers":["mp4"],"directCodecs":["h264"]}}`, token)
}

// stream starts playback and returns the signed stream address.
func (f *guestFixture) stream(token string, media store.MediaID) string {
	f.t.Helper()
	rec := f.play(token, media)
	f.want(rec, http.StatusOK, "guest playback info")
	resp := decodeDevicePairing[playback.InfoResponse](f.t, rec)
	if len(resp.Streams) == 0 || resp.Next != nil {
		f.t.Fatalf("playback info = %+v", resp)
	}
	return resp.Streams[0].URL
}

// bytes requests a signed address with no credential at all, as a cast
// receiver does.
func (f *guestFixture) bytes(address string) int {
	f.t.Helper()
	return f.do(http.MethodGet, address, "", nil).Code
}

func (f *guestFixture) items(token string) []store.MediaID {
	f.t.Helper()
	rec := f.guest(http.MethodGet, "/api/guest/view", "", token)
	f.want(rec, http.StatusOK, "guest view")
	view := decodeDevicePairing[struct {
		Items []guestItemView `json:"items"`
	}](f.t, rec)
	ids := []store.MediaID{}
	for _, item := range view.Items {
		ids = append(ids, store.MediaID(item.MediaID))
	}
	return ids
}

func TestGuestLinkPlaysOnlyTheSharedItem(t *testing.T) {
	f := newGuestFixture(t)
	ctx := context.Background()
	before, err := f.st.ListDevices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, address := f.shareWhole()
	token := f.open(address)
	if got := f.items(token); !slices.Equal(got, []store.MediaID{f.first, f.second}) {
		t.Fatalf("shared items = %v", got)
	}

	stream := f.stream(token, f.first)
	if code := f.bytes(stream); code != http.StatusOK {
		t.Fatalf("shared stream = %d", code)
	}
	outside, unknown := f.play(token, f.outside), f.play(token, "media-that-does-not-exist")
	f.want(outside, http.StatusNotFound, "play another item")
	f.want(unknown, http.StatusNotFound, "play an unknown item")
	if errorText(t, outside) != errorText(t, unknown) {
		t.Fatalf("another item answers %q, an unknown one %q", errorText(t, outside), errorText(t, unknown))
	}
	f.want(f.guest(http.MethodGet, "/api/guest/artwork/"+string(f.outside), "", token), http.StatusNotFound, "another item's artwork")

	// Moving on closes the previous item's addresses.
	next := f.stream(token, f.second)
	if old, current := f.bytes(stream), f.bytes(next); old < 400 || current != http.StatusOK {
		t.Fatalf("after moving on: old stream %d, new stream %d", old, current)
	}

	added := f.addMedia("part-3", 64)
	f.want(f.play(token, added), http.StatusNotFound, "play Media not yet in the item")
	f.relate(added)
	if got := f.items(token); !slices.Contains(got, added) {
		t.Fatalf("items after adding one = %v", got)
	}
	if code := f.bytes(f.stream(token, added)); code != http.StatusOK {
		t.Fatalf("stream of Media added later = %d", code)
	}

	after, err := f.st.ListDevices(ctx)
	if err != nil || len(after) != len(before) {
		t.Fatalf("devices went from %d to %d (%v); a guest must enroll none", len(before), len(after), err)
	}
}

func errorText(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	body := decodeDevicePairing[map[string]any](t, rec)
	return fmt.Sprint(body["error"], body["message"])
}

func TestGuestLinkCreateRefusals(t *testing.T) {
	f := newGuestFixture(t)
	valid := `{"password":"` + guestTestPassword + `","mediaID":"` + string(f.first) + `"}`
	for name, authorize := range map[string]func(*http.Request){"viewer": authorizeViewer, "anonymous": nil} {
		if rec := f.do(http.MethodPost, "/api/guest-links", valid, authorize); rec.Code != http.StatusForbidden && rec.Code != http.StatusUnauthorized {
			t.Errorf("%s create = %d", name, rec.Code)
		}
		if rec := f.do(http.MethodGet, "/api/guest-links", "", authorize); rec.Code != http.StatusForbidden && rec.Code != http.StatusUnauthorized {
			t.Errorf("%s list = %d", name, rec.Code)
		}
		if rec := f.do(http.MethodPost, "/api/guest-links/stop", `{"id":"x"}`, authorize); rec.Code != http.StatusForbidden && rec.Code != http.StatusUnauthorized {
			t.Errorf("%s stop = %d", name, rec.Code)
		}
	}
	// A manager whose admin confirmation has lapsed is not an admin.
	if err := f.st.SetSessionAdminUntil(context.Background(), "session-manager", f.clock().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	f.want(f.do(http.MethodPost, "/api/guest-links", valid, authorizeManager), http.StatusForbidden, "lapsed admin")
	f.advance(0)

	target := `"mediaID":"` + string(f.first) + `"`
	for name, body := range map[string]string{
		"no password":       `{` + target + `}`,
		"short password":    `{"password":"1234567",` + target + `}`,
		"no item":           `{"password":"` + guestTestPassword + `"}`,
		"both items":        `{"password":"` + guestTestPassword + `","entityID":"` + string(f.entity) + `",` + target + `}`,
		"restricted item":   `{"password":"` + guestTestPassword + `","mediaID":"media-archive"}`,
		"not a container":   `{"password":"` + guestTestPassword + `","entityID":"entity-guest-category"}`,
		"too long":          `{"password":"` + guestTestPassword + `","expiresInHours":721,` + target + `}`,
		"zero hours":        `{"password":"` + guestTestPassword + `","expiresInHours":0,` + target + `}`,
		"overflowing hours": `{"password":"` + guestTestPassword + `","expiresInHours":9000000000000000000,` + target + `}`,
		"zero viewers":      `{"password":"` + guestTestPassword + `","maxViewers":0,` + target + `}`,
		"six viewers":       `{"password":"` + guestTestPassword + `","maxViewers":6,` + target + `}`,
	} {
		if rec := f.do(http.MethodPost, "/api/guest-links", body, authorizeManager); rec.Code != http.StatusBadRequest && rec.Code != http.StatusNotFound {
			t.Errorf("%s: status %d: %s", name, rec.Code, rec.Body.String())
		}
	}
	list := decodeDevicePairing[struct {
		Links []guestLinkView `json:"links"`
	}](t, f.do(http.MethodGet, "/api/guest-links", "", authorizeManager))
	if len(list.Links) != 0 {
		t.Fatalf("refused links were stored: %+v", list.Links)
	}
}

func TestGuestLinkWrongPasswordAndThrottling(t *testing.T) {
	f := newGuestFixture(t)
	_, address := f.shareWhole()
	id, stopped := f.share(`"mediaID":"` + string(f.first) + `"`)
	f.want(f.do(http.MethodPost, "/api/guest-links/stop", `{"id":"`+id+`"}`, authorizeManager), http.StatusOK, "stop")

	wrong := f.tryOpen(address, "wrong password")
	f.want(wrong, http.StatusUnauthorized, "wrong password")
	for name, link := range map[string]string{"unknown": "g" + strings.Repeat("0", 64), "stopped": stopped, "empty": ""} {
		rec := f.tryOpen(link, guestTestPassword)
		f.want(rec, http.StatusUnauthorized, name+" link")
		if errorText(t, rec) != errorText(t, wrong) {
			t.Fatalf("%s link answers %q, a wrong password %q", name, errorText(t, rec), errorText(t, wrong))
		}
	}

	// Each guess comes from its own address; the link still locks.
	locked := false
	for i := range guestOpenBackoff.FreeAttempts + 1 {
		rec := f.do(http.MethodPost, "/api/guest/open", `{"link":"`+address+`","password":"guess number `+fmt.Sprint(i)+`"}`,
			func(r *http.Request) { r.RemoteAddr = fmt.Sprintf("198.51.100.%d:4000", i+1) })
		if locked = rec.Code == http.StatusTooManyRequests; locked {
			break
		}
		f.want(rec, http.StatusUnauthorized, "guess")
	}
	if !locked {
		t.Fatal("repeated wrong passwords never locked the link")
	}
	rec := f.tryOpen(address, guestTestPassword)
	f.want(rec, http.StatusTooManyRequests, "right password while locked")
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("a locked link does not say when to retry")
	}
	f.advance(guestOpenBackoff.MaxDelay + time.Second)
	f.open(address)
}

func TestGuestLinkLocksAlikeWhetherLiveOrNot(t *testing.T) {
	f := newGuestFixture(t)
	_, live := f.shareWhole()
	id, stopped := f.share(`"mediaID":"` + string(f.first) + `"`)
	f.want(f.do(http.MethodPost, "/api/guest-links/stop", `{"id":"`+id+`"}`, authorizeManager), http.StatusOK, "stop")
	for i := range guestOpenBackoff.FreeAttempts + 3 {
		want := f.tryOpen(live, "wrong password")
		for name, address := range map[string]string{"stopped": stopped, "unknown": "g" + strings.Repeat("0", 64)} {
			got := f.tryOpen(address, "wrong password")
			if got.Code != want.Code || got.Header().Get("Retry-After") != want.Header().Get("Retry-After") {
				t.Fatalf("attempt %d: %s link = %d, live link = %d", i+1, name, got.Code, want.Code)
			}
		}
	}
	// However long the guessing goes on, the shared lane never shows through.
	for range guestUnknownBackoff.FreeAttempts + 5 {
		f.want(f.tryOpen(stopped, "wrong password"), http.StatusTooManyRequests, "locked stopped link")
	}
	// A flood of made-up addresses looks like a wrong password too.
	for i := range guestUnknownBackoff.FreeAttempts + 5 {
		f.want(f.tryOpen(fmt.Sprintf("g%064d", i+1), guestTestPassword), http.StatusUnauthorized, "made-up address")
	}
	// Once the shared lane is locked, more of them store no attempt.
	hash := store.GuestSecretHash("g" + strings.Repeat("9", 64))
	f.want(f.tryOpen("g"+strings.Repeat("9", 64), guestTestPassword), http.StatusUnauthorized, "made-up address in a flood")
	once := store.AuthBackoff{Window: time.Hour, FreeAttempts: 1, BaseDelay: time.Hour, MaxDelay: time.Hour}
	if _, locked, err := f.st.ReserveAuthAttempt(t.Context(), guestOpenAttemptAction, []string{"guest-link:" + hash}, f.clock(), once); err != nil || !locked.IsZero() {
		t.Fatalf("a flooded made-up address stored an attempt: locked until %v, err %v", locked, err)
	}
}

func TestGuestLinkPageAddressIsNotLogged(t *testing.T) {
	const secret = "g0123456789abcdef"
	for _, path := range []string{guestLinkPagePath + secret, "/base//web/guest/" + secret + "/x"} {
		if got := redactTokenPath(&url.URL{Path: path}); strings.Contains(got, secret) {
			t.Errorf("logged path = %q", got)
		}
	}
	if isTokenRoutePath(&url.URL{Path: guestLinkPagePath + secret}) {
		t.Error("the guest page counts as a signed media address")
	}
}

func TestStoppingAGuestLinkEndsTheFinishingWindow(t *testing.T) {
	f := newGuestFixture(t)
	id, address := f.share(`"entityID":"` + string(f.entity) + `","expiresInHours":1`)
	token := f.open(address)
	f.advance(59 * time.Minute)
	stream := f.stream(token, f.first)
	f.advance(2 * time.Minute)
	if code := f.bytes(stream); code != http.StatusOK {
		t.Fatalf("stream while finishing = %d", code)
	}
	f.want(f.do(http.MethodPost, "/api/guest-links/stop", `{"id":"`+id+`"}`, authorizeManager), http.StatusOK, "stop")
	if code := f.bytes(stream); code < 400 {
		t.Fatalf("stream after stop = %d", code)
	}
	f.want(f.play(token, f.first), http.StatusUnauthorized, "play after stop")
}

func TestGuestLinkViewerLimit(t *testing.T) {
	f := newGuestFixture(t)
	_, address := f.shareWhole()
	one, two := f.open(address), f.open(address)
	stream := f.stream(one, f.first)
	rec := f.play(two, f.first)
	f.want(rec, http.StatusConflict, "second viewer")
	if !strings.Contains(rec.Body.String(), store.ErrGuestLinkInUse.Error()) {
		t.Fatalf("second viewer sees %s", rec.Body.String())
	}
	// The receiver's bytes and the browser's heartbeat are one viewer.
	if code := f.bytes(stream); code != http.StatusOK {
		t.Fatalf("receiver = %d", code)
	}
	beat := `{"mediaID":"` + string(f.first) + `","watching":true}`
	f.want(f.guest(http.MethodPost, "/api/guest/heartbeat", beat, one), http.StatusNoContent, "heartbeat")

	// A viewer whose bytes keep flowing keeps the place.
	for range 4 {
		f.advance(time.Minute)
		if code := f.bytes(stream); code != http.StatusOK {
			t.Fatalf("continued stream = %d", code)
		}
	}
	f.want(f.play(two, f.first), http.StatusConflict, "second viewer during a long stream")

	f.advance(2 * time.Minute)
	f.stream(two, f.first)
	f.want(f.guest(http.MethodPost, "/api/guest/heartbeat", beat, one), http.StatusConflict, "replaced viewer")
	if code := f.bytes(stream); code < 400 {
		t.Fatalf("replaced viewer's stream = %d", code)
	}
	f.want(f.guest(http.MethodPost, "/api/guest/heartbeat", `{"mediaID":"`+string(f.first)+`","watching":false}`, two), http.StatusNoContent, "leave")
	f.stream(one, f.second)
}

func TestGuestLinkExpiry(t *testing.T) {
	f := newGuestFixture(t)
	_, address := f.share(`"entityID":"` + string(f.entity) + `","expiresInHours":1,"maxViewers":2`)
	watching, idle := f.open(address), f.open(address)
	f.advance(59 * time.Minute)
	f.stream(watching, f.first)
	f.advance(2 * time.Minute)

	f.want(f.tryOpen(address, guestTestPassword), http.StatusUnauthorized, "open after expiry")
	f.want(f.guest(http.MethodGet, "/api/guest/view", "", idle), http.StatusUnauthorized, "idle guest after expiry")
	f.want(f.play(idle, f.first), http.StatusUnauthorized, "idle guest starting after expiry")
	f.want(f.play(watching, f.second), http.StatusNotFound, "new item after expiry")
	if got := f.items(watching); !slices.Equal(got, []store.MediaID{f.first}) {
		t.Fatalf("items after expiry = %v", got)
	}
	// Seeking and resuming the same item still work.
	stream := f.stream(watching, f.first)
	for elapsed := 2 * time.Minute; elapsed < store.GuestLinkFinishWindow; elapsed += 5 * time.Minute {
		if code := f.bytes(stream); code != http.StatusOK {
			// Signed addresses are shorter-lived than the window, so renew.
			stream = f.stream(watching, f.first)
		}
		f.advance(5 * time.Minute)
	}
	if code := f.bytes(stream); code < 400 {
		t.Fatalf("stream %s after the finishing window = %d", store.GuestLinkFinishWindow, code)
	}
	f.want(f.play(watching, f.first), http.StatusUnauthorized, "play after the finishing window")
}

func TestGuestLinkIdleAfterExpiryEnds(t *testing.T) {
	f := newGuestFixture(t)
	_, address := f.share(`"entityID":"` + string(f.entity) + `","expiresInHours":1`)
	token := f.open(address)
	f.advance(59 * time.Minute)
	stream := f.stream(token, f.first)
	f.advance(12 * time.Minute)
	if code := f.bytes(stream); code < 400 {
		t.Fatalf("stream of a guest who left before expiry = %d", code)
	}
	f.want(f.play(token, f.first), http.StatusUnauthorized, "resume after leaving")
}

func TestStoppingAGuestLinkCutsAStreamInProgress(t *testing.T) {
	f := newGuestFixture(t)
	const size = 64 << 20
	film := f.addMedia("film", size)
	id, address := f.share(`"mediaID":"` + string(film) + `"`)
	token := f.open(address)
	stream := f.stream(token, film)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.srv.ServeHTTP(w, throughRelay(r)) }))
	defer server.Close()
	resp, err := http.Get(server.URL + stream)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream = %d", resp.StatusCode)
	}
	if _, err := io.ReadFull(resp.Body, make([]byte, 1<<16)); err != nil {
		t.Fatal(err)
	}
	f.want(f.do(http.MethodPost, "/api/guest-links/stop", `{"id":"`+id+`"}`, authorizeManager), http.StatusOK, "stop")
	// Leave the response blocked on a slow reader for longer than a recheck.
	time.Sleep(2500 * time.Millisecond)
	if n, err := io.Copy(io.Discard, resp.Body); err == nil {
		t.Fatalf("the stopped stream ran to its end (%d more bytes)", n)
	}
	if code := f.bytes(stream); code < 400 {
		t.Fatalf("new request on the stopped stream = %d", code)
	}
	f.want(f.guest(http.MethodGet, "/api/guest/view", "", token), http.StatusUnauthorized, "view after stop")
	f.want(f.play(token, film), http.StatusUnauthorized, "play after stop")
	f.want(f.tryOpen(address, guestTestPassword), http.StatusUnauthorized, "open after stop")
	f.want(f.do(http.MethodPost, "/api/guest-links/stop", `{"id":"`+id+`"}`, authorizeManager), http.StatusOK, "stop again")
}

func TestGuestLinkActivityHoldsNoSecret(t *testing.T) {
	f := newGuestFixture(t)
	id, address := f.shareWhole()
	f.want(f.tryOpen(address, "a wrong password"), http.StatusUnauthorized, "wrong password")
	token := f.open(address)
	stream := f.stream(token, f.first)
	f.stream(token, f.first)
	f.want(f.do(http.MethodPost, "/api/guest-links/stop", `{"id":"`+id+`"}`, authorizeManager), http.StatusOK, "stop")

	entries, err := f.st.ActivityEntries(context.Background(), store.ActivityQuery{
		Filter: store.LibraryFilter{AllowedIDs: []store.LibraryID{"library-local"}}, Limit: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, entry := range entries {
		counts[entry.Action]++
	}
	for _, action := range []string{store.ActivityGuestLinkCreate, store.ActivityGuestLinkRefuse, store.ActivityGuestLinkOpen, store.ActivityGuestLinkPlay, store.ActivityGuestLinkStop} {
		if counts[action] != 1 {
			t.Errorf("activity %s logged %d times, want 1", action, counts[action])
		}
	}
	log, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	list := f.do(http.MethodGet, "/api/guest-links", "", authorizeManager)
	f.want(list, http.StatusOK, "list")
	for name, secret := range map[string]string{"password": guestTestPassword, "wrong password": "a wrong password", "address": address, "credential": token, "stream": stream} {
		if strings.Contains(string(log), secret) {
			t.Errorf("activity log holds the %s", name)
		}
		if strings.Contains(list.Body.String(), secret) {
			t.Errorf("link list holds the %s", name)
		}
	}
}

// TestGuestCredentialRefusedOffTheGuestRoutes presents a working guest
// credential, and the guest session id its stream addresses reveal, to every
// other mounted route in every credential position.
func TestGuestCredentialRefusedOffTheGuestRoutes(t *testing.T) {
	f := newGuestFixture(t)
	_, address := f.shareWhole()
	token := f.open(address)
	f.stream(token, f.first)
	guest, err := f.st.GuestSessionBySecret(context.Background(), store.GuestSecretHash(token), f.clock())
	if err != nil {
		t.Fatal(err)
	}
	send := func(route Route, authorize func(*http.Request)) *httptest.ResponseRecorder {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		req := newJSONRequest(route.Method, concreteRoutePath(route.Pattern), strings.NewReader(`{}`)).WithContext(ctx)
		if authorize != nil {
			authorize(req)
		}
		rec := httptest.NewRecorder()
		f.srv.ServeHTTP(rec, throughRelay(req))
		return rec
	}
	positions := map[string]func(*http.Request, string){
		"guest header": func(r *http.Request, v string) { r.Header.Set(auth.GuestHeader, v) },
		"bearer":       func(r *http.Request, v string) { r.Header.Set("Authorization", "Bearer "+v) },
		"party header": func(r *http.Request, v string) { r.Header.Set(PartyGuestHeader, v) },
		"session headers": func(r *http.Request, v string) {
			r.Header.Set("X-Beamfall-Session", v)
			r.Header.Set("X-Beamfall-Device", v)
			r.Header.Set("X-Beamfall-Device-Secret", v)
		},
		"cookies": func(r *http.Request, v string) {
			for _, name := range []string{auth.SessionCookie, auth.DeviceCookie, auth.DeviceSecretCookie} {
				r.AddCookie(&http.Cookie{Name: name, Value: v}) // #nosec G124 -- cookie is a test request fixture
			}
			r.Header.Set(auth.CSRFHeader, "1")
		},
	}
	swept := 0
	for _, route := range f.srv.Routes() {
		if strings.HasPrefix(route.Pattern, "/api/guest/") {
			continue
		}
		swept++
		anonymous := send(route, nil)
		for position, set := range positions {
			for name, value := range map[string]string{"credential": token, "session id": string(guest.ID)} {
				rec := send(route, func(r *http.Request) { set(r, value) })
				if rec.Code < 400 && rec.Code != anonymous.Code {
					t.Errorf("%s %s: guest %s as %s served %d where an anonymous request gets %d", route.Method, route.Pattern, name, position, rec.Code, anonymous.Code)
				}
			}
		}
	}
	if swept < 100 {
		t.Fatalf("sweep covered %d routes", swept)
	}
	// The Graph API answers 200 to anyone, so its refusal is in the body.
	for position, set := range positions {
		rec := f.do(http.MethodPost, "/api/graphql", `{"query":"{ libraries { id } }"}`, func(r *http.Request) { set(r, token) })
		if strings.Contains(rec.Body.String(), "library-local") {
			t.Errorf("graph served a guest credential as %s: %s", position, rec.Body.String())
		}
	}
	// The session id alone opens no guest route either.
	f.want(f.guest(http.MethodGet, "/api/guest/view", "", string(guest.ID)), http.StatusUnauthorized, "session id as credential")
	f.want(f.guest(http.MethodGet, "/api/guest/view", "", url.QueryEscape(address)), http.StatusUnauthorized, "address as credential")
}

func TestGuestLinkPathKeepsTheBasePath(t *testing.T) {
	f := newGuestFixture(t)
	f.srv.baseURL = &url.URL{Scheme: "https", Host: "media.example.com", Path: "/beamfall"}
	rec := f.do(http.MethodPost, "/beamfall/api/guest-links", `{"password":"`+guestTestPassword+`","mediaID":"`+string(f.first)+`"}`, authorizeManager)
	f.want(rec, http.StatusOK, "create link")
	var created struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.Path, "/beamfall"+guestLinkPagePath+guestLinkTokenPrefix) {
		t.Fatalf("path = %q", created.Path)
	}
}

func TestWatchingGuestStaysOnTheLiveDashboard(t *testing.T) {
	f := newGuestFixture(t)
	_, address := f.shareWhole()
	token := f.open(address)
	f.stream(token, f.first)
	active := func(want int, when string) {
		t.Helper()
		if n, err := f.st.ActiveSessionCount(t.Context(), f.clock()); err != nil || n != want {
			t.Fatalf("active sessions %s = %d, %v; want %d", when, n, err, want)
		}
	}
	beat := func(watching string) {
		t.Helper()
		f.want(f.guest(http.MethodPost, "/api/guest/heartbeat", `{"mediaID":"`+string(f.first)+`","watching":`+watching+`}`, token), http.StatusNoContent, "heartbeat")
	}
	for range 4 {
		f.advance(store.LiveSessionActivityWindow - time.Second)
		beat("true")
	}
	active(1, "while watching")
	live, err := f.st.ActiveSessions(t.Context(), f.clock(), store.LibraryFilter{Revealed: true})
	if err != nil || len(live) != 1 || live[0].ProfileName != "Guest link" || live[0].DeviceName != "Guest link" {
		t.Fatalf("live playback = %+v, %v; want one named as a guest link", live, err)
	}
	beat("false")
	active(0, "after closing the player")
}

func TestTrashingASharedItemEndsItsPlayback(t *testing.T) {
	filter := store.LibraryFilter{AllowedIDs: []store.LibraryID{"library-local"}}
	for name, tc := range map[string]struct {
		target func(f *guestFixture) string
		trash  func(f *guestFixture) error
	}{
		"the shared Entity": {
			target: func(f *guestFixture) string { return `"entityID":"` + string(f.entity) + `"` },
			trash:  func(f *guestFixture) error { return f.st.TrashEntity(t.Context(), f.entity, filter, f.clock()) },
		},
		"Media the shared Entity holds": {
			target: func(f *guestFixture) string { return `"entityID":"` + string(f.entity) + `"` },
			trash:  func(f *guestFixture) error { return f.st.TrashMedia(t.Context(), f.first, filter) },
		},
		"the shared Media": {
			target: func(f *guestFixture) string { return `"mediaID":"` + string(f.first) + `"` },
			trash:  func(f *guestFixture) error { return f.st.TrashMedia(t.Context(), f.first, filter) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newGuestFixture(t)
			_, address := f.share(tc.target(f))
			token := f.open(address)
			stream := f.stream(token, f.first)
			if code := f.bytes(stream); code != http.StatusOK {
				t.Fatalf("stream = %d", code)
			}
			if err := tc.trash(f); err != nil {
				t.Fatal(err)
			}
			if code := f.bytes(stream); code < 400 {
				t.Fatalf("stream after trash = %d", code)
			}
			beat := f.guest(http.MethodPost, "/api/guest/heartbeat", `{"mediaID":"`+string(f.first)+`","watching":true}`, token)
			f.want(beat, http.StatusNotFound, "heartbeat after trash")
			f.want(f.play(token, f.first), http.StatusNotFound, "play after trash")
		})
	}
}

func TestTrashingSharedMediaCutsAStreamInProgress(t *testing.T) {
	f := newGuestFixture(t)
	film := f.addMedia("film", 64<<20)
	_, address := f.share(`"mediaID":"` + string(film) + `"`)
	stream := f.stream(f.open(address), film)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.srv.ServeHTTP(w, throughRelay(r)) }))
	defer server.Close()
	resp, err := http.Get(server.URL + stream)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if _, err := io.ReadFull(resp.Body, make([]byte, 1<<16)); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("stream = %d, %v", resp.StatusCode, err)
	}
	if err := f.st.TrashMedia(t.Context(), film, store.LibraryFilter{AllowedIDs: []store.LibraryID{"library-local"}}); err != nil {
		t.Fatal(err)
	}
	// Leave the response blocked on a slow reader for longer than a recheck.
	time.Sleep(2500 * time.Millisecond)
	if n, err := io.Copy(io.Discard, resp.Body); err == nil {
		t.Fatalf("the trashed film streamed to its end (%d more bytes)", n)
	}
}

type stubTranscoder struct{}

func (stubTranscoder) StartHLS(_ context.Context, _, dir string, _ ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	return &ffmpeg.HLSProcess{}, os.WriteFile(filepath.Join(dir, "index.m3u8"), []byte("#EXTM3U\n"), 0o600)
}

func (stubTranscoder) StartHLSSegments(ctx context.Context, _, dir string, start, _ int, _ ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	for name, body := range map[string]string{"init.mp4": "init", fmt.Sprintf("seg%05d.m4s", start): "m4s"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			return nil, err
		}
	}
	return ffmpeg.StartHLSCommand(exec.CommandContext(ctx, "sleep", "60"))
}

// A guest chooses the capability profile, and each one gets a conversion of its
// own, so nothing but the guest's limit stops them taking every slot.
func TestGuestCannotTakeEveryConversionSlot(t *testing.T) {
	f := newGuestFixture(t)
	tokens := streamtoken.NewService([]byte("test-token-key"), f.clock)
	tokens.SetRecorder(f.st)
	tokens.SetPlaybackGrantResolver(f.st)
	sessions := sessiontest.New(t, stubTranscoder{}, t.TempDir(), nil)
	sessions.SetTranscodeCap(2)
	manifests := manifest.NewService(f.st, f.clock, nil)
	info := playback.NewService(f.st, tokens, f.clock)
	info.SetSessions(sessions)
	authService := f.srv.auth
	f.srv = New(manifests, info, beam.NewService(f.st, authService, f.clock), pairing.NewService(f.st, f.clock),
		testServerGraphHandler{Handler: graph.NewHandler(manifests, authService, f.st, nil)},
		mediahttp.NewHandler(f.st, authService, tokens, artwork.NewService(f.st, nil, t.TempDir()), sessions), authService, f.st)
	f.srv.SetEvents(f.st)
	f.srv.SetGuestLinks(GuestLinkConfig{Store: f.st, Now: f.clock, TerminateSession: sessions.TerminateSession, TerminatePlayback: sessions.TerminatePlayback})

	_, address := f.shareWhole()
	guest := f.open(address)
	// convert asks for a conversion as one more made-up device, at an earlier
	// position than the last, so it cannot join a running one.
	convert := func(media store.MediaID, variant int) {
		t.Helper()
		rec := f.guest(http.MethodPost, "/api/guest/playback-info", `{"mediaID":"`+string(media)+`","capabilityProfile":{"client":"beamfall-test","firmware":"`+
			fmt.Sprint(variant)+`","containers":["mp4"],"directCodecs":["hevc"]}}`, guest)
		f.want(rec, http.StatusOK, "guest playback info")
		for _, stream := range decodeDevicePairing[playback.InfoResponse](t, rec).Streams {
			if strings.Contains(stream.URL, "/api/media/hls/") && len(stream.Renditions) > 0 {
				f.bytes(strings.TrimSuffix(stream.URL, "master.m3u8") + stream.Renditions[0].ID + fmt.Sprintf("/seg%05d.m4s", 9-3*variant))
			}
		}
	}
	wantLoad := func(want int, when string) {
		t.Helper()
		if used, _ := sessions.TranscodeLoad(); used != want {
			t.Fatalf("conversions %s = %d, want %d", when, used, want)
		}
	}
	for variant := range 4 {
		convert(f.first, variant)
	}
	wantLoad(2, "after four requests")
	other := playback.SessionKey{SessionID: "session-other", MediaID: f.first}
	if !sessions.CanAdmitPriority(other, playback.PriorityNormal) {
		t.Fatal("a signed-in viewer cannot take a slot from a guest")
	}
	if sessions.CanAdmitPriority(other, playback.PriorityGuest) {
		t.Fatal("one guest can take a slot from another")
	}
	convert(f.second, 0)
	wantLoad(1, "after switching item")
	f.want(f.guest(http.MethodPost, "/api/guest/heartbeat", `{"mediaID":"`+string(f.second)+`","watching":false}`, guest), http.StatusNoContent, "leave")
	wantLoad(0, "after closing the player")
}

func TestGuestCannotFillTheActivityLog(t *testing.T) {
	f := newGuestFixture(t)
	_, address := f.shareWhole()
	waiting := f.open(address)
	extra := 20
	for range guestLogBackoff.FreeAttempts + extra {
		f.open(address)
	}
	f.want(f.guest(http.MethodGet, "/api/guest/view", "", waiting), http.StatusOK, "guest who has yet to press play")
	token := f.open(address)
	for i := range guestLogBackoff.FreeAttempts + extra {
		f.want(f.play(token, []store.MediaID{f.first, f.second}[i%2]), http.StatusOK, "play")
	}
	entries, err := f.st.ActivityEntries(t.Context(), store.ActivityQuery{Filter: store.LibraryFilter{AllowedIDs: []store.LibraryID{"library-local"}}, Limit: 1000})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, entry := range entries {
		counts[entry.Action]++
	}
	for _, action := range []string{store.ActivityGuestLinkOpen, store.ActivityGuestLinkPlay} {
		if counts[action] != guestLogBackoff.FreeAttempts {
			t.Errorf("activity %s logged %d times, want %d", action, counts[action], guestLogBackoff.FreeAttempts)
		}
	}
}

func TestGuestChecksRunOneAtATimePerAddress(t *testing.T) {
	var queue guestCheckQueue
	leave, ok := queue.enter(t.Context(), "one", time.Second)
	if !ok {
		t.Fatal("first check did not start")
	}
	if _, ok := queue.enter(t.Context(), "one", time.Millisecond); ok {
		t.Fatal("two checks run for one address")
	}
	leaveOther, ok := queue.enter(t.Context(), "two", time.Second)
	if !ok {
		t.Fatal("one address holds up another")
	}
	leaveOther()
	next := make(chan bool)
	go func() {
		leaveNext, ok := queue.enter(t.Context(), "one", 10*time.Second)
		if ok {
			leaveNext()
		}
		next <- ok
	}()
	leave()
	if !<-next {
		t.Fatal("a waiting check never got its turn")
	}
	if len(queue.turns) != 0 {
		t.Fatalf("%d addresses remembered after their checks ended", len(queue.turns))
	}
}

func TestSlowGuessingStaysAtTheLongestWait(t *testing.T) {
	f := newGuestFixture(t)
	_, address := f.shareWhole()
	guesses := 0
	for start := f.clock(); f.clock().Sub(start) < 12*time.Hour; f.advance(11 * time.Minute) {
		if f.tryOpen(address, "wrong password").Code == http.StatusUnauthorized {
			guesses++
		}
	}
	burst := 0
	for f.tryOpen(address, "wrong password").Code == http.StatusUnauthorized {
		if burst++; burst > 1 {
			t.Fatal("pausing between guesses made the link forget them")
		}
	}
	if guesses > 70 {
		t.Fatalf("%d guesses in 12 hours", guesses)
	}
}
