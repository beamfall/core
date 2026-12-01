package livetune

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
)

// segmentName matches the fMP4 media segments StartLiveHLS writes.
var segmentName = regexp.MustCompile(`^seg[0-9]{5}\.m4s$`)

// ValidFileName reports whether name is a file a live session serves: the
// playlist, the initialization segment or a media segment.
func ValidFileName(name string) bool {
	return name == ffmpeg.LivePlaylistName || name == ffmpeg.LiveInitName || segmentName.MatchString(name)
}

// playlistPoll is how often a playlist request re-checks a starting session.
const playlistPoll = 100 * time.Millisecond

// Serve writes one file of a running session and counts the request as the
// viewer's activity. It returns ErrNoSession, having written nothing, when no
// session is running for key; any other outcome is written to w. A playlist
// request on a session that has not produced its first segment yet waits up
// to the ready timeout.
func (m *Manager) Serve(w http.ResponseWriter, r *http.Request, key Key, viewer, name string) error {
	if !ValidFileName(name) {
		http.NotFound(w, r)
		return nil
	}
	m.mu.Lock()
	s := m.sessions[key]
	if s != nil {
		m.touchLocked(s, viewer)
	}
	m.mu.Unlock()
	if s == nil {
		return ErrNoSession
	}
	if err := s.waitStarted(r.Context()); err != nil {
		return ErrNoSession
	}
	if name == ffmpeg.LivePlaylistName {
		if err := s.waitForPlaylist(r.Context(), m.opts.ReadyTimeout); err != nil {
			if errors.Is(err, ErrNoSession) {
				return err
			}
			w.Header().Set("Retry-After", "2")
			http.Error(w, "live stream starting", http.StatusServiceUnavailable)
			return nil
		}
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return ErrNoSession
	}
	defer root.Close()
	file, err := root.Open(name)
	if err != nil {
		// A segment that slid out of the window is gone for good.
		http.NotFound(w, r)
		return nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return nil
	}
	header := w.Header()
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	if name == ffmpeg.LivePlaylistName {
		header.Set("Content-Type", "application/vnd.apple.mpegurl")
	} else {
		header.Set("Content-Type", "video/mp4")
	}
	http.ServeContent(w, r, "", info.ModTime(), file)
	return nil
}

// waitForPlaylist waits until the playlist names at least one segment, the
// session ends, ctx ends or timeout passes.
func (s *session) waitForPlaylist(ctx context.Context, timeout time.Duration) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(playlistPoll)
	defer ticker.Stop()
	for {
		if playlistReady(s.dir) {
			return nil
		}
		select {
		case <-s.done:
			return ErrNoSession
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return context.DeadlineExceeded
		case <-ticker.C:
		}
	}
}

func playlistReady(dir string) bool {
	data, err := fs.ReadFile(os.DirFS(dir), ffmpeg.LivePlaylistName)
	return err == nil && strings.Contains(string(data), "#EXTINF")
}
