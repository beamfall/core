package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

func (f *guestFixture) admits(method, route string, prepare func(*http.Request)) (bool, *httptest.ResponseRecorder) {
	f.t.Helper()
	r := httptest.NewRequest(method, route, nil)
	if prepare != nil {
		prepare(r)
	}
	rec := httptest.NewRecorder()
	return f.srv.AdmitGuestLink(rec, throughRelay(r), r.URL.Path), rec
}

func (f *guestFixture) wantAdmitted(want bool, method, route string, prepare func(*http.Request)) {
	f.t.Helper()
	got, rec := f.admits(method, route, prepare)
	if got != want {
		f.t.Errorf("%s %s admitted = %t, want %t", method, route, got, want)
	}
	if !want && (rec.Body.Len() > 0 || len(rec.Header()) > 0) {
		f.t.Errorf("%s %s: a refused request got %v %q", method, route, rec.Header(), rec.Body)
	}
}

func withLinkCookie(address string) func(*http.Request) {
	return func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: guestLinkCookie, Value: address}) // #nosec G124 -- cookie is a test request fixture
	}
}

func TestRelayAdmitsAVerifiedGuestLink(t *testing.T) {
	f := newGuestFixture(t)
	_, address := f.shareWhole()
	page := guestLinkPagePath + address

	ok, rec := f.admits(http.MethodGet, page, nil)
	if !ok {
		t.Fatal("an active link was refused")
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != guestLinkCookie || cookies[0].Value != address {
		t.Fatalf("cookies = %v", cookies)
	}
	if c := cookies[0]; !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie is not confined: %v", c)
	}

	browser := withLinkCookie(address)
	for _, route := range []string{"/web/assets/index-abc.js", "/web/favicon.png", "/api/guest/view"} {
		f.wantAdmitted(true, http.MethodGet, route, browser)
		f.wantAdmitted(false, http.MethodGet, route, nil)
		f.wantAdmitted(false, http.MethodGet, route, withLinkCookie("g"+strings.Repeat("0", 64)))
	}
	f.wantAdmitted(true, http.MethodPost, "/api/guest/open", browser)
	f.wantAdmitted(false, http.MethodPost, "/api/guest/open", nil)

	for _, route := range []string{
		"/", "/web/", "/web/index.html", "/web/console/guest-links", "/web/assets/../index.html",
		"/web/other/file.js", "/api/guest-links", "/api/guest/../guest-links", "/graphql", "/health", guestLinkPagePath,
	} {
		f.wantAdmitted(false, http.MethodGet, route, browser)
	}
	f.wantAdmitted(false, http.MethodPost, page, browser)
	f.wantAdmitted(false, http.MethodPost, "/web/assets/index-abc.js", browser)
}

func TestRelayDropsUnverifiedGuestLinks(t *testing.T) {
	f := newGuestFixture(t)
	id, stopped := f.shareWhole()
	token := f.open(stopped)
	f.want(f.do(http.MethodPost, "/api/guest-links/stop", `{"id":"`+id+`"}`, authorizeManager), http.StatusOK, "stop")
	_, expired := f.share(`"entityID":"` + string(f.entity) + `","expiresInHours":1`)
	f.advance(61 * time.Minute)

	for name, address := range map[string]string{
		"stopped": stopped, "expired": expired, "unknown": "g" + strings.Repeat("0", 64),
		"empty": "", "long": "g" + strings.Repeat("0", 4096), "nested": expired + "/x",
	} {
		t.Run(name, func(t *testing.T) {
			f.t = t
			f.wantAdmitted(false, http.MethodGet, guestLinkPagePath+address, nil)
			f.wantAdmitted(false, http.MethodGet, "/web/assets/index-abc.js", withLinkCookie(address))
			f.wantAdmitted(false, http.MethodPost, "/api/guest/open", withLinkCookie(address))
		})
	}
	f.t = t

	// The guest of a stopped link still gets the refusal that closes the player.
	guest := func(secret string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set(auth.GuestHeader, secret) }
	}
	f.wantAdmitted(true, http.MethodGet, "/api/guest/view", guest(token))
	f.want(f.guest(http.MethodGet, "/api/guest/view", "", token), http.StatusUnauthorized, "view of a stopped link")
	f.wantAdmitted(false, http.MethodGet, "/web/assets/index-abc.js", guest(token))
	f.wantAdmitted(false, http.MethodGet, "/api/guest/view", guest(store.GuestCredentialPrefix+strings.Repeat("0", 64)))
}

func TestRelayAdmitsAGuestFinishingAfterExpiry(t *testing.T) {
	f := newGuestFixture(t)
	_, address := f.share(`"entityID":"` + string(f.entity) + `","expiresInHours":1`)
	token := f.open(address)
	f.advance(59 * time.Minute)
	f.stream(token, f.first)
	f.advance(2 * time.Minute)
	f.wantAdmitted(true, http.MethodGet, guestLinkPagePath+address, nil)
	f.wantAdmitted(true, http.MethodGet, "/web/assets/index-abc.js", withLinkCookie(address))
	f.advance(store.GuestLinkFinishWindow)
	f.wantAdmitted(false, http.MethodGet, guestLinkPagePath+address, nil)
}
