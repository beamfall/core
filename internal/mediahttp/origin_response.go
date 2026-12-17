package mediahttp

import (
	"io"
	"net/http"
	"time"
)

// ServeContent writes success headers before it reads the requested range.
// A satellite may have gone offline or the file may have changed since indexing.
// Hold just the status until the first verified bytes reach the response.
type originResponse struct {
	http.ResponseWriter
	pending int
}

func (w *originResponse) WriteHeader(status int) {
	if status == http.StatusOK || status == http.StatusPartialContent {
		w.pending = status
		return
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *originResponse) Write(data []byte) (int, error) {
	if w.pending != 0 {
		w.ResponseWriter.WriteHeader(w.pending)
		w.pending = 0
	}
	return w.ResponseWriter.Write(data)
}

func serveOriginContent(w http.ResponseWriter, r *http.Request, name string, mod time.Time, body io.ReadSeeker) {
	if r.Method == http.MethodHead {
		http.ServeContent(w, r, name, mod, body)
		return
	}
	response := &originResponse{ResponseWriter: w}
	http.ServeContent(response, r, name, mod, body)
	if response.pending == 0 {
		return
	}
	if w.Header().Get("Content-Length") == "0" {
		w.WriteHeader(response.pending)
		return
	}
	for _, header := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified", "ETag"} {
		w.Header().Del(header)
	}
	http.Error(w, "origin unavailable", http.StatusServiceUnavailable)
}
