package server

import (
	"net/http"
	"net/url"
	"strings"
)

func (s *Server) sourceOffer(w http.ResponseWriter, r *http.Request) {
	s.capsMu.RLock()
	offer := s.sourceOfferURL
	s.capsMu.RUnlock()
	target, err := url.Parse(strings.TrimSpace(offer))
	if err != nil || target.Scheme != "https" || target.Host == "" || target.User != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, target.String(), http.StatusTemporaryRedirect)
}
