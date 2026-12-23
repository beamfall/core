package mediahttp

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// ServeContent writes success headers before it reads the requested range.
// A satellite may have gone offline or the file may have changed since indexing.
// Hold the status and any multipart preamble until the first verified bytes reach the response.
type originResponse struct {
	http.ResponseWriter
	pending  int
	verified atomic.Bool
	prefix   []byte
}

type originBody struct {
	io.ReadSeeker
	verified *atomic.Bool
}

func (b originBody) Read(p []byte) (int, error) {
	n, err := b.ReadSeeker.Read(p)
	if n > 0 {
		b.verified.Store(true)
	}
	return n, err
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
		// ServeContent can write MIME framing from a pipe before its first
		// range read. Save only that preamble until media is available.
		if !w.verified.Load() {
			if len(w.prefix)+len(data) > 8192 {
				return 0, io.ErrShortBuffer
			}
			w.prefix = append(w.prefix, data...)
			return len(data), nil
		}
		w.ResponseWriter.WriteHeader(w.pending)
		w.pending = 0
		if len(w.prefix) > 0 {
			if _, err := w.ResponseWriter.Write(w.prefix); err != nil {
				return 0, err
			}
			w.prefix = nil
		}
	}
	return w.ResponseWriter.Write(data)
}

func serveOriginContent(w http.ResponseWriter, r *http.Request, name string, mod time.Time, body io.ReadSeeker) {
	// Bound multipart framing, including zero-length suffix ranges that
	// would otherwise permit unlimited MIME parts without any media bytes.
	ranges := r.Header.Get("Range")
	invalid := strings.Count(ranges, ",") >= 16
	if !invalid && strings.HasPrefix(ranges, "bytes=") {
		for _, part := range strings.Split(strings.TrimPrefix(ranges, "bytes="), ",") {
			if strings.Contains(part, "+") {
				invalid = true
				break
			}
			if suffix, ok := strings.CutPrefix(strings.TrimSpace(part), "-"); ok && strings.Trim(strings.TrimSpace(suffix), "0") == "" {
				invalid = true
				break
			}
		}
	}
	if invalid {
		if size, err := body.Seek(0, io.SeekEnd); err == nil {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", size))
		}
		http.Error(w, "invalid range request", http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if r.Method == http.MethodHead {
		http.ServeContent(w, r, name, mod, body)
		return
	}
	response := &originResponse{ResponseWriter: w}
	if strings.Contains(r.Header.Get("Range"), ",") {
		// Don't count MIME sniffing as a successful range read.
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", "application/octet-stream")
		}
		body = originBody{body, &response.verified}
	} else {
		response.verified.Store(true)
	}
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
