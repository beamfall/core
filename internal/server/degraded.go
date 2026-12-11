package server

import "net/http"

// DegradedHandler serves a process whose store booted with its database
// latched corrupt (CORE-0483). GET /health answers from readiness, so a probe
// sees 503 with reason database_corrupt; every other request gets 503 with a
// generic message. The path and restore command stay in the server log
// because this surface is public. The process stays up, so a restart policy
// does not loop while the operator restores.
func DegradedHandler(readiness ReadinessProvider) http.Handler {
	s := &Server{readiness: readiness}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			s.health(w, r)
			return
		}
		writeError(w, r, http.StatusServiceUnavailable, "the server database is corrupt; restore it from a backup (see the server log)")
	})
}
