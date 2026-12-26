// Command circle-viewer exposes a single approved Viewer to a pinned guest.
// The server's normal Viewer API remains the authority for every media read.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/store"
	st "github.com/beamfall/core/internal/streamtoken"
)

type owner struct {
	endpoint, pin, guest, profile string

	tokens     *st.Service
	client     *http.Client
	pairMu     sync.Mutex
	code       string
	authMu     sync.Mutex
	session    string
	mu         sync.Mutex
	cookies    map[string]string
	streams    map[string]stream
	playbackMu sync.Mutex
}
type audioPart struct {
	Ordinal  int      `json:"ordinal"`
	Selector string   `json:"selector"`
	Start    *float64 `json:"startSeconds"`
	Duration *float64 `json:"durationSeconds"`
}
type stream struct {
	Parts    map[string]bool
	ID, Path string
	Until    time.Time
	Session  string
	Duration int
}
type share struct {
	Plugin string `json:"plugin"`
	Mode   string `json:"mode"`
}
type library struct {
	Stations bool            `json:"stations,omitempty"`
	Indexed  bool            `json:"indexed,omitempty"`
	Sections []browseSection `json:"sections,omitempty"`
	Mode     string          `json:"mode"`
	ID       string          `json:"id"`
	Title    string          `json:"title"`
	Plugin   string          `json:"pluginID"`
}
type item struct {
	BrowseTitleKey string `json:"browseTitleKey,omitempty"`
	PlaysAlone     bool   `json:"playsAlone,omitempty"`
	Container      *struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	} `json:"container,omitempty"`
	Sequence float64 `json:"sequence,omitempty"`
	Index    float64 `json:"index,omitempty"`

	HasSpecs      bool     `json:"hasSpecs,omitempty"`
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Library       string   `json:"libraryID"`
	Class         string   `json:"mediaClass"`
	Locked        bool     `json:"locked"`
	Year          int      `json:"year"`
	Byline        []string `json:"byline"`
	Summary       string   `json:"summary,omitempty"`
	Duration      int      `json:"durationSeconds,omitempty"`
	Certification string   `json:"certification,omitempty"`
	Score         *float64 `json:"audienceScore,omitempty"`
}

func check(e error) {
	if e != nil {
		log.Fatal(e)
	}
}
func random() string {
	b := make([]byte, 32)
	_, e := rand.Read(b)
	check(e)
	return hex.EncodeToString(b)
}

// Enrollment cookies may travel over plaintext only to a literal loopback address.
func validCoreOrigin(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || raw != u.Scheme+"://"+u.Host {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	ip, err := netip.ParseAddr(u.Hostname())
	return u.Scheme == "http" && err == nil && ip.IsLoopback()
}

func main() {
	endpoint := os.Getenv("CORE_URL")
	if !validCoreOrigin(endpoint) {
		log.Fatal("CORE_URL must be an HTTPS origin or loopback HTTP origin")
	}
	cert, e := tls.LoadX509KeyPair("owner.crt", "owner.key")
	check(e)
	peers := x509.NewCertPool()
	guestCert, e := os.ReadFile("guest.crt")
	check(e)
	guestPin, e := os.ReadFile("guest.pin")
	check(e)
	if !peers.AppendCertsFromPEM(guestCert) {
		log.Fatal("missing peer")
	}
	o := &owner{endpoint: endpoint, guest: os.Getenv("GUEST_PROFILE"), pin: strings.TrimSpace(string(guestPin)), client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, cookies: map[string]string{}, streams: map[string]stream{}}
	if o.guest == "" || len(o.pin) != 64 {
		log.Fatal("missing binding")
	}

	if b, e := os.ReadFile("state/viewer.json"); e == nil {
		var v enrollment
		check(json.Unmarshal(b, &v))
		o.profile = v.Profile
		o.cookies = v.Cookies
		if !o.checkViewer(context.Background(), true) {
			log.Print("waiting for valid Viewer session")
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		check(e)
	}
	o.tokens = st.NewService([]byte(random()), nil)
	o.tokens.SetCircleLeaseResolver(o)
	srv := http.Server{Addr: "127.0.0.1:8844", Handler: o, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 70 * time.Second, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: peers, Certificates: []tls.Certificate{cert}}}
	check(srv.ListenAndServeTLS("", ""))
}

var errDenied = errors.New("circle refused")

func (o *owner) call(ctx context.Context, path string, body any, span string) (*http.Response, error) {
	var data io.Reader
	method := "GET"
	if body != nil {
		b, e := json.Marshal(body)
		if e != nil {
			return nil, e
		}
		data = bytes.NewReader(b)
		method = "POST"
	}
	// Resolve media paths against the configured Core origin only. Reject
	// traversal and authority changes before attaching the Viewer credentials.
	base, e := url.Parse(o.endpoint + "/api/")
	if e != nil || base.Host == "" || base.User != nil || (base.Scheme != "http" && base.Scheme != "https") {
		return nil, errDenied
	}
	target, e := base.Parse(path)
	if e != nil || target.Scheme != base.Scheme || target.Host != base.Host || target.User != nil || !strings.HasPrefix(target.Path, "/api/") || strings.Contains(target.Path, "..") || target.RawPath != "" {
		return nil, errDenied
	}
	r, e := http.NewRequestWithContext(ctx, method, base.String(), data)
	if e == nil {
		r.URL.Path, r.URL.RawQuery = target.Path, target.RawQuery
	}
	if e != nil {
		return nil, e
	}
	r.Header.Set("X-Beamfall-Csrf", "1")
	r.Header.Set("Content-Type", "application/json")
	if span != "" {
		r.Header.Set("Range", span)
	}
	o.mu.Lock()
	if (path == "graphql" || path == "playback-info") && o.profile != "" {
		r.Header.Set("X-Beamfall-Profile", o.profile)
	}
	for k, v := range o.cookies {
		r.AddCookie(&http.Cookie{Name: k, Value: v, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	}
	o.mu.Unlock()
	return o.client.Do(r)
}
func (o *owner) json(ctx context.Context, path string, body, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	res, e := o.call(ctx, path, body, "")
	if e != nil {
		return e
	}
	defer res.Body.Close()
	if res.StatusCode == 401 {
		return errExpired
	}
	if path == "graphql" && res.StatusCode == http.StatusForbidden {
		var refusal struct{ Decision, ReasonCode string }
		if json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&refusal) == nil &&
			refusal.Decision == "client-too-old" && refusal.ReasonCode == "unknown-build" {
			return errCompatRequired
		}
	}
	if res.StatusCode/100 != 2 {
		return errDenied
	}
	return json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(out)
}
func (o *owner) query(ctx context.Context, q string, v any, out any) error {
	var result struct {
		Data   json.RawMessage
		Errors []json.RawMessage
	}
	if e := o.json(ctx, "graphql", map[string]any{"query": q, "variables": v}, &result); e != nil {
		return e
	}
	if len(result.Errors) > 0 {
		return errDenied
	}
	return json.Unmarshal(result.Data, out)
}

var errCompatRequired = errors.New("compatibility handshake required")
var errExpired = errors.New("session expired")

func (o *owner) active(ctx context.Context) bool {
	return o.checkViewer(ctx, false)
}

func (o *owner) checkViewer(ctx context.Context, submitContract bool) bool {
	o.authMu.Lock()
	defer o.authMu.Unlock()
	if o.profile == "" {
		return false
	}
	var r struct {
		CurrentSession struct {
			DeviceRole, ProfileID string
			Revealed              bool
		}
	}
	readSession := func() error {
		return o.query(ctx, "query CurrentSession { currentSession { deviceRole profileID revealed } }", map[string]string{}, &r)
	}
	e := readSession()
	if errors.Is(e, errExpired) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		res, err := o.call(ctx, "web/session/renew", map[string]string{}, "")
		if err != nil {
			return false
		}
		defer res.Body.Close()
		if res.StatusCode/100 != 2 {
			return false
		}
		o.mu.Lock()
		for _, c := range res.Cookies() {
			if c.Name == "beamfall_session" {
				o.cookies[c.Name] = c.Value
			}
		}
		o.mu.Unlock()
		e = readSession()
		submitContract = true
	}
	// Core can lose a submitted compatibility decision across a restart.
	// Retry only this read, never a mutation or an ordinary permission denial.
	if errors.Is(e, errCompatRequired) {
		if !o.compat(ctx) {
			return false
		}
		submitContract = false
		e = readSession()
	}
	if e != nil || r.CurrentSession.DeviceRole != "viewer" || r.CurrentSession.ProfileID != o.profile || r.CurrentSession.Revealed {
		return false
	}
	return !submitContract || o.compat(ctx)
}
func (o *owner) boundProfile() string { o.mu.Lock(); defer o.mu.Unlock(); return o.profile }
func (o *owner) current() string      { o.mu.Lock(); defer o.mu.Unlock(); return o.session }
func (o *owner) CircleLeaseActive(ctx context.Context, c, s, p, pin string, rev int, g int64) error {
	if c != "preview" || s == "" || s != o.current() || p != o.boundProfile() || pin != o.pin || rev != st.CurrentRevision || g != 1 || !o.active(ctx) {
		return errDenied
	}
	return nil
}
func (o *owner) binding(session, id string) st.CircleLeaseContext {
	scope := st.CircleScopeCatalogRead
	if id != "" {
		scope = st.CircleScopeMediaStream
	}
	return st.CircleLeaseContext{CircleID: "preview", CircleSessionID: session, ShadowPrincipalID: o.boundProfile(), LeaseScope: scope, NegotiatedRevision: st.CurrentRevision, GuestServerSPKIPin: o.pin, MediaID: store.MediaID(id)}
}
func (o *owner) issue(ctx context.Context, session, id string) (string, error) {
	b := o.binding(session, id)
	grant := st.CircleGrant{CircleID: b.CircleID, CircleSessionID: session, ShadowPrincipalID: o.boundProfile(), LeaseScope: b.LeaseScope, NegotiatedRevision: b.NegotiatedRevision, GuestServerSPKIPin: o.pin, CredentialGeneration: 1, MediaID: b.MediaID}
	if id != "" {
		if mode := o.access(ctx, id); mode != "direct" && mode != "fallback" {
			return "", errDenied
		}
		grant.PlaybackDecision = "owner-authorized"
	}
	return o.tokens.IssueCircle(ctx, grant)
}
func (o *owner) frame(w http.ResponseWriter, r *http.Request) bool {
	data, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
	if e != nil {
		return false
	}
	f, e := st.DecodeFrame(data)
	if e != nil || f.Kind != st.KindRequest || f.Revision != st.CurrentRevision {
		return false
	}
	var p struct {
		CircleID, RemoteProfileID, MediaID string
		CircleWireRevision                 int
		Supported                          []int
	}
	if json.Unmarshal(f.Payload, &p) != nil {
		return false
	}
	ctx := r.Context()
	switch f.Operation {
	case st.OperationHello:
		if p.CircleWireRevision != st.CurrentRevision || len(p.Supported) != 2 || p.Supported[0] != st.CurrentRevision || p.Supported[1] != st.PreviousRevision || !o.active(ctx) {
			return false
		}
		o.mu.Lock()
		o.session = random()
		f.CircleSessionID = o.session
		o.streams = map[string]stream{}
		o.mu.Unlock()
	case st.OperationCatalogRead, st.OperationPlaybackAuthorize:
		if p.CircleID != "preview" || p.RemoteProfileID != o.guest || (f.Operation == st.OperationPlaybackAuthorize) != (p.MediaID != "") {
			return false
		}
		token, e := o.issue(ctx, f.CircleSessionID, p.MediaID)
		if e != nil {
			return false
		}
		reply := map[string]string{"lease": token}
		if p.MediaID != "" {
			reply["playbackDecision"] = "owner-authorized"
		}
		f.Payload, _ = json.Marshal(reply)
	default:
		return false
	}
	f.Kind = st.KindResponse
	w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(w).Encode(f) == nil
}
func (o *owner) libraries(ctx context.Context) (map[string]library, error) {
	return o.catalogLibraries(ctx, false)
}
func (o *owner) catalogLibraries(ctx context.Context, directory bool) (map[string]library, error) {
	var m struct {
		Libraries  []library
		Navigation []struct{ View, LibraryID, LayoutID string }
		Layouts    []struct {
			ID, Role string
			Sections []json.RawMessage
		}
	}
	if e := o.json(ctx, "manifest", nil, &m); e != nil {
		return nil, e
	}
	libs := map[string]library{}
	var policy struct {
		Peer      string
		Libraries map[string]share
	}
	b, e := os.ReadFile("libraries.json")
	if e != nil || json.Unmarshal(b, &policy) != nil || policy.Peer != o.pin {
		return nil, errDenied
	}
	var stations map[string]bool
	loadStations := func() {
		stations = map[string]bool{}
		var data struct {
			Plugins []struct {
				ID           string
				Capabilities []string
			}
		}
		if o.query(ctx, "query ViewerPlugins { plugins { id capabilities } }", nil, &data) == nil {
			for _, plugin := range data.Plugins {
				for _, c := range plugin.Capabilities {
					if c == "audio-station" {
						stations[plugin.ID] = true
					}
				}
			}
		}
	}
	for _, l := range m.Libraries {
		rule := policy.Libraries[l.ID]
		if l.Plugin != "" && rule.Plugin == l.Plugin && (rule.Mode == "browse" || rule.Mode == "direct" || rule.Mode == "fallback") {
			l.Mode = rule.Mode
			l.Sections = nil
			l.Indexed = directory
			l.Stations = false
			if directory && rule.Mode != "browse" {
				if stations == nil {
					loadStations()
				}
				l.Stations = stations[l.Plugin]
			}
			if directory {
				for _, n := range m.Navigation {
					if n.View != "layout" || n.LibraryID != l.ID || n.LayoutID != "layout-"+l.Plugin || n.LayoutID == "layout-home" {
						continue
					}
					for _, layout := range m.Layouts {
						if layout.ID == n.LayoutID && layout.Role == "" {
							l.Sections = projectSections(layout.Sections)
							break
						}
					}
					break
				}
			}
			libs[l.ID] = l
		}
	}
	return libs, nil
}

var safeID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,180}$")

func (o *owner) access(ctx context.Context, id string) string {
	if !safeID.MatchString(id) {
		return ""
	}
	libs, e := o.libraries(ctx)
	if e != nil {
		return ""
	}
	var data struct{ Media item }
	if o.query(ctx, "query Media($id:String!){media(id:$id){id libraryID locked mediaClass}}", map[string]string{"id": id}, &data) != nil {
		return ""
	}
	if data.Media.ID != id || data.Media.Locked {
		return ""
	}
	return libs[data.Media.Library].Mode
}
func (o *owner) catalog(w http.ResponseWriter, r *http.Request) bool {
	ctx := r.Context()
	libs, e := o.catalogLibraries(ctx, r.URL.Query().Get("library") == "__directory__")
	if e != nil {
		return false
	}
	q := r.URL.Query()
	offset, _ := strconv.Atoi(q.Get("offset"))
	if offset < 0 || offset > 1000000 || len(q.Get("q")) > 300 {
		return false
	}
	if q.Has("index") {
		return o.catalogIndex(w, r, libs[q.Get("library")], offset)
	}
	ids := []string{}
	for id := range libs {
		if q.Get("library") == "" || q.Get("library") == id {
			ids = append(ids, id)
		}
	}
	items := []item{}
	more := false
	if len(ids) > 0 {
		var data struct{ SourceItems []item }
		if o.query(ctx, "query SourceItems($ids:[String!],$q:String,$offset:Int){sourceItems(kind:\"all-items\",libraryIDs:$ids,query:$q,offset:$offset,limit:37){"+catalogFields+"}}", map[string]any{"ids": ids, "q": q.Get("q"), "offset": offset}, &data) != nil {
			return false
		}
		more = len(data.SourceItems) > 36
		if more {
			data.SourceItems = data.SourceItems[:36]
		}
		for _, it := range data.SourceItems {
			if _, ok := libs[it.Library]; ok && !it.Locked && safeID.MatchString(it.ID) && (q.Get("library") == "" || q.Get("library") == it.Library) {
				it.HasSpecs = it.Class == "video" || it.Class == "audio"
				items = append(items, it)
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(w).Encode(map[string]any{"libraries": libs, "items": items, "more": more}) == nil
}
func (o *owner) play(w http.ResponseWriter, r *http.Request, id string) bool {
	mode := o.access(r.Context(), id)
	if mode != "fallback" && mode != "direct" {
		return false
	}
	var caps map[string]any
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&caps) != nil {
		return false
	}
	o.playbackMu.Lock()
	defer o.playbackMu.Unlock()
	var data struct {
		Parts    []audioPart
		Streams  []struct{ Kind, URL string }
		Timeline struct {
			DurationSeconds int
			ResumableAudio  bool
		}
		MediaClass string
	}
	if o.json(r.Context(), "playback-info", map[string]any{"mediaID": id, "capabilityProfile": caps}, &data) != nil {
		return false
	}
	for _, s := range data.Streams {
		u, e := url.Parse(s.URL)
		if e != nil || u.IsAbs() || u.Host != "" || u.RawQuery != "" || strings.Contains(u.Path, "..") {
			continue
		}
		kind, name := "direct", "file"
		path := strings.TrimPrefix(u.Path, "/api/")
		if strings.HasPrefix(path, "media/hls/") {
			kind = "hls"
			i := strings.LastIndexByte(path, '/')
			name = path[i+1:]
			path = path[:i+1]
		} else if !strings.HasPrefix(path, "media/direct/") {
			continue
		}
		var parts map[string]bool
		multipart := data.MediaClass == "audio" && len(data.Parts) > 1
		if multipart && kind == "direct" && s.Kind == "direct-play" && data.Parts[0].Start != nil && data.Parts[0].Duration != nil {
			parts = make(map[string]bool, len(data.Parts))
			end := 0.0
			for index, p := range data.Parts {
				if p.Ordinal != index || p.Start == nil || p.Duration == nil || *p.Duration <= 0 || math.Abs(*p.Start-end) > 0.000001 || !segment.MatchString(p.Selector) || strings.Contains(p.Selector, "/") || parts[p.Selector] {
					return false
				}
				parts[p.Selector] = true
				end = *p.Start + *p.Duration
			}
			data.Timeline.DurationSeconds = int(math.Round(end))
		}
		key := random()
		result := map[string]any{"kind": kind, "directPath": s.URL, "stopKey": key}
		if parts != nil {
			result["parts"] = data.Parts
		} else if multipart {
			// Core supplies only the primary file when not all parts direct-play.
			result["primaryOnly"] = true
		}
		duration := data.Timeline.DurationSeconds
		if data.MediaClass == "audio" {
			result["resumableAudio"] = data.Timeline.ResumableAudio
		}
		if duration > 0 {
			result["durationSeconds"] = duration
		}
		if mode == "fallback" {
			result["url"] = "/circles/stream/" + id + "/" + key + "/" + name
		} else {
			path = "" // A direct-only handle cannot be used for relay.
		}
		o.mu.Lock()
		for k, v := range o.streams {
			if time.Now().After(v.Until) {
				delete(o.streams, k)
			}
		}
		o.streams[key] = stream{ID: id, Path: path, Until: time.Now().Add(8 * time.Hour), Session: r.Header.Get("X-Circle-Session"), Duration: duration, Parts: parts}
		o.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		return json.NewEncoder(w).Encode(result) == nil
	}
	return false
}

// Core owns one playback session per Viewer session and media ID. Only the
// last open handle for that title can release the underlying transcode.
func (o *owner) stop(ctx context.Context, session, id, key string) bool {
	o.playbackMu.Lock()
	defer o.playbackMu.Unlock()
	o.mu.Lock()
	s, ok := o.streams[key]
	if !ok || s.Session != session || s.ID != id || time.Now().After(s.Until) {
		o.mu.Unlock()
		return false
	}
	delete(o.streams, key)
	for _, other := range o.streams {
		if other.ID == id && other.Session == session && time.Now().Before(other.Until) {
			o.mu.Unlock()
			return true
		}
	}
	o.mu.Unlock()
	var result json.RawMessage
	return o.query(ctx, "mutation EndPlayback($mediaId: ID!) { endPlayback(mediaId: $mediaId) }", map[string]string{"mediaId": id}, &result) == nil
}

// An HLS master references rendition subdirectories. Only join complete
// nonempty components below this stream's signed directory.
var segment = regexp.MustCompile(`^[A-Za-z0-9_-]+([./][A-Za-z0-9_-]+)*$`)

func (o *owner) serveBytes(w http.ResponseWriter, r *http.Request, id, path string) bool {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	if id != "" {
		session := r.Header.Get("X-Circle-Session")
		if _, e := o.tokens.VerifyCircle(ctx, r.Header.Get("X-Circle-Lease"), o.binding(session, id)); e != nil || o.access(ctx, id) != "fallback" {
			return false
		}
		go func() {
			t := time.NewTicker(st.CircleLeaseRenewalLead)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					if _, e := o.issue(ctx, session, id); e != nil || o.access(ctx, id) != "fallback" {
						cancel()
						return
					}
				}
			}
		}()
	}
	res, e := o.call(ctx, path, nil, r.Header.Get("Range"))
	if e != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != 200 && res.StatusCode != 206 && res.StatusCode != 416 {
		return false
	}
	for _, h := range []string{"Content-Type", "Content-Length", "Accept-Ranges", "Content-Range"} {
		if v := res.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, res.Body)
	return true
}
func (o *owner) route(w http.ResponseWriter, r *http.Request) bool {
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 {
		return false
	}
	pin := sha256.Sum256(r.TLS.PeerCertificates[0].RawSubjectPublicKeyInfo)
	if hex.EncodeToString(pin[:]) != o.pin || r.Header.Get("X-Circle-Profile") != o.guest || r.Header.Get("X-Circle-Revision") != strconv.Itoa(st.CurrentRevision) {
		return false
	}
	ctx := r.Context()
	if r.Method == "POST" && r.URL.Path == "/circles/pair" {
		return o.pair(w, r)
	}
	if r.Method == "POST" && r.URL.Path == "/circles/frame" {
		return o.frame(w, r)
	}
	session := r.Header.Get("X-Circle-Session")
	path := strings.TrimPrefix(r.URL.Path, "/circles/")
	op, id, _ := strings.Cut(path, "/")
	if op != "stream" {
		subject := ""
		// Stopping needs the session lease plus the specific playback handle.
		// A withdrawn library must not require a fresh play authorization.
		if op == "play" || op == "progress" {
			subject = id
		}
		if _, e := o.tokens.VerifyCircle(ctx, r.Header.Get("X-Circle-Lease"), o.binding(session, subject)); e != nil {
			return false
		}
	}
	if r.Method == "POST" && op == "play" {
		return o.play(w, r, id)
	}
	if r.Method == "POST" && op == "progress" {
		var event checkpoint
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 512)).Decode(&event) != nil || !o.progress(ctx, session, id, event) {
			return false
		}
		w.WriteHeader(http.StatusNoContent)
		return true
	}
	if r.Method == "POST" && op == "stop" {
		var body struct{ Key string }
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 256)).Decode(&body) != nil || !o.stop(ctx, session, id, body.Key) {
			return false
		}
		w.WriteHeader(http.StatusNoContent)
		return true
	}
	if r.Method != "GET" {
		return false
	}
	switch op {
	case "catalog":
		return o.catalog(w, r)
	case "specs":
		return o.specs(w, r, id)
	case "art":
		return o.access(ctx, id) != "" && o.serveBytes(w, r, "", "media/artwork/"+id+"/poster")
	case "stream":
		subject, rest, _ := strings.Cut(id, "/")
		key, name, _ := strings.Cut(rest, "/")
		o.mu.Lock()
		s, ok := o.streams[key]
		o.mu.Unlock()
		if r.URL.RawPath != "" || !ok || s.Path == "" || s.Session != session || subject != s.ID || time.Now().After(s.Until) || !segment.MatchString(name) {
			return false
		}
		if len(s.Parts) > 0 {
			selector, found := strings.CutPrefix(name, "file/parts/")
			if !found || !s.Parts[selector] {
				return false
			}
			s.Path += "/parts/" + selector
		} else if strings.HasSuffix(s.Path, "/") {
			s.Path += name
		} else if name != "file" {
			return false
		}
		return o.serveBytes(w, r, s.ID, s.Path)
	}
	return false
}
func (o *owner) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !o.route(w, r) {
		http.Error(w, "Circle unavailable", http.StatusForbidden)
	}
}

type checkpoint struct {
	Key              string
	PositionSeconds  int
	Finished, Paused bool
	EventTimeMS      int64
}

// A catalog lease never grants write access. Recheck current policy even
// for a previously issued playback handle. Duration comes from the owner.
func (o *owner) progress(ctx context.Context, session, id string, event checkpoint) bool {
	o.playbackMu.Lock()
	defer o.playbackMu.Unlock()
	o.mu.Lock()
	s, ok := o.streams[event.Key]
	o.mu.Unlock()
	now := time.Now()
	if !ok || s.ID != id || s.Session != session || !now.Before(s.Until) || s.Duration <= 0 || event.PositionSeconds < 0 || event.PositionSeconds > s.Duration || event.EventTimeMS <= 0 || event.EventTimeMS > now.Add(time.Minute).UnixMilli() {
		return false
	}
	mode := o.access(ctx, id)
	if mode != "direct" && mode != "fallback" {
		return false
	}
	var result struct{ ReportPlayback struct{ MediaID string } }
	return o.query(ctx, "mutation ReportPlayback($mediaID: ID!, $positionSeconds: Int!, $durationSeconds: Int!, $finished: Boolean!, $eventTimeMS: Int!, $paused: Boolean) { reportPlayback(mediaID: $mediaID, positionSeconds: $positionSeconds, durationSeconds: $durationSeconds, finished: $finished, eventTimeMS: $eventTimeMS, paused: $paused) { mediaID } }", map[string]any{"mediaID": id, "positionSeconds": event.PositionSeconds, "durationSeconds": s.Duration, "finished": event.Finished, "eventTimeMS": event.EventTimeMS, "paused": event.Paused}, &result) == nil && result.ReportPlayback.MediaID == id
}

// Read stored inventory, never negotiate a stream or disclose file names,
// local track IDs, paths, or playback capabilities.
type sourceVersion struct {
	Resolution  string `json:"resolution,omitempty"`
	VideoCodec  string `json:"videoCodec,omitempty"`
	HDR         string `json:"hdr,omitempty"`
	AudioTracks []struct {
		Codec    string `json:"codec"`
		Channels int    `json:"channels"`
		Default  bool   `json:"default"`
	} `json:"audioTracks"`
}

func (o *owner) specs(w http.ResponseWriter, r *http.Request, id string) bool {
	ctx := r.Context()
	if o.access(ctx, id) == "" {
		return false
	}
	var data struct {
		MediaTracks struct{ Versions []sourceVersion }
	}
	if o.query(ctx, "query MediaTracks($mediaID: String!) { mediaTracks(mediaID: $mediaID) { versions { resolution videoCodec hdr audioTracks { codec channels default } } } }", map[string]string{"mediaID": id}, &data) != nil {
		return false
	}
	w.Header().Set("Content-Type", "application/json")
	return json.NewEncoder(w).Encode(map[string]any{"id": id, "versions": data.MediaTracks.Versions}) == nil
}
