package qbittorrent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// fakeQBT is an httptest-backed qBittorrent Web API for client tests: it issues
// a session cookie on login and refuses unauthenticated data requests with 403,
// exercising the login + re-login paths.
type fakeQBT struct {
	username        string
	password        string
	categories      string // raw JSON body for /torrents/categories
	completed       string // raw JSON body for /torrents/info?filter=completed
	files           string // raw JSON body for /torrents/files
	defaultSavePath string // raw text body for /app/defaultSavePath
	loginHits       int
	requireAuth     bool
}

func (f *fakeQBT) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v2/auth/login", func(w http.ResponseWriter, r *http.Request) {
		f.loginHits++
		_ = r.ParseForm()
		if r.FormValue("username") != f.username || r.FormValue("password") != f.password {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("Fails."))
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "SID", Value: "session-token", Path: "/"})
		_, _ = w.Write([]byte("Ok."))
	})
	authed := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if f.requireAuth {
				if cookie, err := r.Cookie("SID"); err != nil || cookie.Value != "session-token" {
					w.WriteHeader(http.StatusForbidden)
					return
				}
			}
			_, _ = w.Write([]byte(body))
		}
	}
	mux.HandleFunc("/api/v2/torrents/categories", authed(f.categories))
	mux.HandleFunc("/api/v2/torrents/info", authed(f.completed))
	mux.HandleFunc("/api/v2/torrents/files", authed(f.files))
	mux.HandleFunc("/api/v2/app/defaultSavePath", authed(f.defaultSavePath))
	return mux
}

func newTestClient(t *testing.T, fake *fakeQBT) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(fake.handler())
	t.Cleanup(srv.Close)
	client, err := NewClient(Credentials{BaseURL: srv.URL, Username: fake.username, Password: fake.password})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	// Use the httptest server's client (its cookie jar/transport) but keep the
	// hardened default jar by swapping only when needed; here we attach a jar so
	// the session cookie round-trips.
	client.SetHTTPClient(&http.Client{Jar: mustJar(t)})
	return client, srv
}

func mustJar(t *testing.T) http.CookieJar {
	t.Helper()
	jar := newCookieJar()
	if jar == nil {
		t.Fatal("cookie jar unavailable")
	}
	return jar
}

func TestClientLoginSetsSession(t *testing.T) {
	fake := &fakeQBT{username: "admin", password: "secret", requireAuth: true, categories: `{}`}
	client, _ := newTestClient(t, fake)
	if err := client.Login(context.Background()); err != nil {
		t.Fatalf("Login: %v", err)
	}
	if fake.loginHits != 1 {
		t.Fatalf("expected 1 login, got %d", fake.loginHits)
	}
}

func TestClientLoginRejectsBadCredentials(t *testing.T) {
	fake := &fakeQBT{username: "admin", password: "secret", requireAuth: true}
	client, srv := newTestClient(t, fake)
	bad, err := NewClient(Credentials{BaseURL: srv.URL, Username: "admin", Password: "wrong"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	bad.SetHTTPClient(&http.Client{Jar: mustJar(t)})
	err = bad.Login(context.Background())
	if !errors.Is(err, ErrAuthRequired) {
		t.Fatalf("expected ErrAuthRequired, got %v", err)
	}
	_ = client
}

func TestClientCategories(t *testing.T) {
	fake := &fakeQBT{
		username: "admin", password: "secret", requireAuth: true,
		categories: `{"films":{"name":"films","savePath":"/downloads/films"},"audio":{"name":"","savePath":"/downloads/audio"}}`,
	}
	client, _ := newTestClient(t, fake)
	categories, err := client.Categories(context.Background())
	if err != nil {
		t.Fatalf("Categories: %v", err)
	}
	if len(categories) != 2 {
		t.Fatalf("expected 2 categories, got %d", len(categories))
	}
	names := map[string]string{}
	for _, c := range categories {
		names[c.Name] = c.SavePath
	}
	if names["films"] != "/downloads/films" {
		t.Errorf("films save path: got %q", names["films"])
	}
	// The blank-name value is keyed by the map key, not the value's Name field.
	if names["audio"] != "/downloads/audio" {
		t.Errorf("audio category not keyed by map name: %v", names)
	}
}

// TestClientDefaultSavePath: the global default save path comes back as plain
// text and is trimmed — it completes the category save paths as the endpoint's
// download roots captured at configuration time.
func TestClientDefaultSavePath(t *testing.T) {
	fake := &fakeQBT{
		username: "admin", password: "secret", requireAuth: true,
		defaultSavePath: "/downloads\n",
	}
	client, _ := newTestClient(t, fake)
	got, err := client.DefaultSavePath(context.Background())
	if err != nil {
		t.Fatalf("DefaultSavePath: %v", err)
	}
	if got != "/downloads" {
		t.Fatalf("default save path = %q, want /downloads", got)
	}
}

func TestClientCompletedTorrents(t *testing.T) {
	fake := &fakeQBT{
		username: "admin", password: "secret", requireAuth: true,
		completed: `[{"hash":"ABCDEF","name":"Release.Name.2024","category":"films","content_path":"/downloads/films/Release","save_path":"/downloads/films","progress":1,"state":"stalledUP"}]`,
	}
	client, _ := newTestClient(t, fake)
	torrents, err := client.CompletedTorrents(context.Background())
	if err != nil {
		t.Fatalf("CompletedTorrents: %v", err)
	}
	if len(torrents) != 1 || torrents[0].Hash != "ABCDEF" || torrents[0].Category != "films" {
		t.Fatalf("unexpected torrents: %+v", torrents)
	}
}

func TestClientReLoginsOnExpiredSession(t *testing.T) {
	// requireAuth with a fresh client whose jar starts empty: the first data
	// request is unauthenticated (403), the client re-logs in and retries.
	fake := &fakeQBT{
		username: "admin", password: "secret", requireAuth: true,
		categories: `{}`,
	}
	client, _ := newTestClient(t, fake)
	// Force loggedIn=true without a cookie so the first request hits 403 and
	// triggers the re-login path.
	client.loggedIn = true
	if _, err := client.Categories(context.Background()); err != nil {
		t.Fatalf("Categories after expiry: %v", err)
	}
	if fake.loginHits < 1 {
		t.Fatalf("expected a re-login, got %d login hits", fake.loginHits)
	}
}

func TestClientAnonymousSkipsLogin(t *testing.T) {
	fake := &fakeQBT{requireAuth: false, categories: `{}`}
	client, srv := newTestClient(t, fake)
	anon, err := NewClient(Credentials{BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	anon.SetHTTPClient(&http.Client{Jar: mustJar(t)})
	if _, err := anon.Categories(context.Background()); err != nil {
		t.Fatalf("anonymous Categories: %v", err)
	}
	if fake.loginHits != 0 {
		t.Fatalf("anonymous client should not log in, got %d", fake.loginHits)
	}
	_ = client
}

func TestNewClientRejectsBadURL(t *testing.T) {
	for _, url := range []string{"", "ftp://host", "://nohost", "http://"} {
		if _, err := NewClient(Credentials{BaseURL: url}); err == nil {
			t.Errorf("NewClient(%q) expected error", url)
		}
	}
}

// TestAuditFileAPIErrorStarvesUnrelatedTorrent: one torrent's file-list HTTP
// 500 is reported on that Item alone; the other torrent still lists (CORE-0760).
func TestAuditFileAPIErrorStarvesUnrelatedTorrent(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v2/auth/login", func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "SID", Value: "s", Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
		_, _ = w.Write([]byte("Ok."))
	})
	mux.HandleFunc("/api/v2/torrents/info", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"hash":"aaa","name":"a","progress":1,"content_path":"/dl/a"},{"hash":"bbb","name":"b","progress":1,"content_path":"/dl/b"}]`))
	})
	var fileRequests atomic.Int32
	mux.HandleFunc("/api/v2/torrents/files", func(w http.ResponseWriter, r *http.Request) {
		fileRequests.Add(1)
		if r.URL.Query().Get("hash") == "aaa" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`[{"name":"x.mkv","size":1},{"name":"y.mkv","size":2}]`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	client, err := NewClient(Credentials{BaseURL: srv.URL, Username: "u", Password: "p"})
	if err != nil {
		t.Fatal(err)
	}
	items, err := NewSource(client).CompletedItems(context.Background())
	if err != nil {
		t.Fatalf("CompletedItems: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("items = %d, want 2", len(items))
	}
	if n := fileRequests.Load(); n != 0 {
		t.Fatalf("CompletedItems issued %d file-list requests, want 0 (lazy)", n)
	}
	// The file list is deferred until ingest processes the item.
	for i := range items {
		files, loadErr := items[i].loadFiles(context.Background())
		items[i].Files, items[i].FileListErr = files, loadErr
	}
	if items[0].ID != "aaa" || items[0].FileListErr == nil || len(items[0].Files) != 0 {
		t.Fatalf("failing item = %+v, want FileListErr and no files", items[0])
	}
	if items[1].ID != "bbb" || items[1].FileListErr != nil || len(items[1].Files) != 2 {
		t.Fatalf("healthy item = %+v, want 2 files and no error", items[1])
	}
}

func TestQBitDialControlRefusesDisallowedClasses(t *testing.T) {
	for _, blocked := range []string{
		"169.254.169.254:80",
		"0.0.0.0:80",
		"[fe80::1]:80",
		"[fd00:ec2::254]:80",
		"[::7f00:1]:80",
		"[64:ff9b::127.0.0.1]:80",
		"224.0.0.1:80",
	} {
		if err := checkQBitDialAddress(blocked); err == nil {
			t.Errorf("checkQBitDialAddress(%q) = nil, want error", blocked)
		}
	}
	for _, allowed := range []string{"127.0.0.1:8080", "192.168.1.10:8080", "[::1]:8080", "[fd00::1]:8080"} {
		if err := checkQBitDialAddress(allowed); err != nil {
			t.Errorf("checkQBitDialAddress(%q) = %v, want nil", allowed, err)
		}
	}
}
