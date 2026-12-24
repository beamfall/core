package server

import (
	"context"
	"net/http"
	"path"
	"strings"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// guestLinkCookie repeats the address secret of the guest link a browser last
// opened. Scripts and styles cannot carry a header, so without it the relay
// could not tell the guest page's own files from a stranger's request. It
// admits nothing else: the page's calls name their link in a header, because
// they send no cookies and two tabs may hold two links.
const guestLinkCookie = "beamfall_guest_link"

// AdmitGuestLink reports whether a relayed request belongs to a guest link this
// server verified (CORE-5112), for the relay admission rule to let through. It
// covers the guest page, that page's files and the guest routes, nothing else.
// route is the request path without the base URL prefix. A path that is not
// already clean, or that needed escaping, is refused: the router may read it
// differently. A verified page address also sets the cookie for the page's files.
func (s *Server) AdmitGuestLink(w http.ResponseWriter, r *http.Request, route string) bool {
	if s.guestLinks.Store == nil || r.URL.RawPath != "" || path.Clean(r.URL.Path) != r.URL.Path || path.Clean(route) != route {
		return false
	}
	reading := r.Method == http.MethodGet || r.Method == http.MethodHead
	if token, ok := strings.CutPrefix(route, guestLinkPagePath); ok {
		if !reading || !s.guestLinkAdmits(r, token) {
			return false
		}
		r = r.WithContext(context.WithValue(r.Context(), baseURLKey{}, s.baseURL))
		setWebCredentialCookie(w, r, guestLinkCookie, token,
			s.guestLinks.Now().Add(store.GuestLinkMaxLifetime+store.GuestLinkFinishWindow))
		return true
	}
	switch {
	case strings.HasPrefix(route, "/api/guest/"):
		// A stopped link's guest still gets the answer that tells the player to
		// close; dropped, it would play on through what it has buffered.
		return s.guestCredentialIssued(r) || s.guestLinkAdmits(r, r.Header.Get(auth.GuestLinkHeader))
	case reading && guestPageFile(route):
		cookie, err := r.Cookie(guestLinkCookie)
		return err == nil && s.guestLinkAdmits(r, cookie.Value)
	default:
		return false
	}
}

// guestPageFile reports whether route is a built file of the web app, never one
// of its pages.
func guestPageFile(route string) bool {
	name, ok := strings.CutPrefix(route, "/web/")
	if ext := path.Ext(name); !ok || ext == "" || ext == ".html" {
		return false
	}
	return !strings.Contains(name, "/") || strings.HasPrefix(name, "assets/")
}

func (s *Server) guestLinkAdmits(r *http.Request, token string) bool {
	if !strings.HasPrefix(token, guestLinkTokenPrefix) || len(token) > 128 {
		return false
	}
	admits, err := s.guestLinks.Store.GuestLinkAdmits(r.Context(), store.GuestSecretHash(token), s.guestLinks.Now().UTC())
	return err == nil && admits
}

func (s *Server) guestCredentialIssued(r *http.Request) bool {
	secret := strings.TrimSpace(r.Header.Get(auth.GuestHeader))
	if !strings.HasPrefix(secret, store.GuestCredentialPrefix) || len(secret) > 128 {
		return false
	}
	issued, err := s.guestLinks.Store.GuestCredentialIssued(r.Context(), store.GuestSecretHash(secret))
	return err == nil && issued
}
