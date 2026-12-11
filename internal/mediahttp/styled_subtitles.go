package mediahttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/playback/subtitleingest"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/streamtoken"
)

// StyledSubtitleConverter is the optional extraction the styled subtitle route
// probes the subtitle converter for; a missing font attachment wraps fs.ErrNotExist.
type StyledSubtitleConverter interface {
	ExtractStyledSubtitle(context.Context, string, int) ([]byte, error)
	SubtitleFontIndexes(context.Context, string) ([]int, error)
	ExtractSubtitleFont(context.Context, string, int) ([]byte, error)
}

func (h *Handler) serveStyledSubtitle(w http.ResponseWriter, r *http.Request, grant streamtoken.Grant, token string, library store.Library, file store.MediaFile, resource string) {
	// Styled extraction opens the original through the local-file runner.
	// Encrypted sources keep the encrypted WebVTT delivery path.
	converter, ok := h.subtitles.(StyledSubtitleConverter)
	if !ok || library.Encrypted || grant.SubtitleFileFingerprint == "" || grant.SubtitleStreamIndex == 0 {
		http.NotFound(w, r)
		return
	}
	streams, err := h.store.MediaFileStreams(r.Context(), file.ContentFingerprint)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	streamIndex := grant.SubtitleStreamIndex - 1
	styled := false
	for _, stream := range streams {
		if stream.Index == streamIndex && stream.Type == "subtitle" {
			styled = strings.EqualFold(stream.Codec, "ass") || strings.EqualFold(stream.Codec, "ssa")
			break
		}
	}
	if !styled {
		http.NotFound(w, r)
		return
	}

	fontIndex, ok := parseFontResource(resource)
	if !ok {
		http.NotFound(w, r)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	release, err := h.subtitleJobs.acquireSlot(ctx, h.subtitleWaitLimit())
	if err != nil {
		http.Error(w, "subtitle unavailable", http.StatusServiceUnavailable)
		return
	}
	var data []byte
	contentType := "text/x-ssa; charset=utf-8"
	func() {
		defer release()
		switch resource {
		case "":
			data, err = converter.ExtractStyledSubtitle(ctx, file.Path, streamIndex)
			if err == nil {
				err = subtitleingest.Guard("ass", data)
			}
		default:
			data, contentType, err = extractFontResource(ctx, converter, file.Path, resource, fontIndex)
		}
	}()
	if errors.Is(err, fs.ErrNotExist) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "subtitle unavailable", http.StatusServiceUnavailable)
		return
	}
	// A file read can outlive a relock or a change to the viewer's library scope.
	_, scope, err := h.verifyMediaGrant(r.Context(), token, streamtoken.TargetMediaSubtitle)
	if err != nil {
		if refuseAccessScheduleEnded(w, err) {
			return
		}
		http.Error(w, "stream ended", endedSubtitleStatus(err))
		return
	}
	if h.sealed != nil && h.sealed(library.ID) ||
		h.subtitleSourceStillVisible(r.Context(), scope, grant.MediaID, library.ID, file.ContentFingerprint) != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// parseFontResource reads the font part of a styled subtitle path: "fonts" asks
// for the manifest and "fonts/<n>" for one attachment. Any other non-empty
// resource is refused.
func parseFontResource(resource string) (index int, ok bool) {
	if resource == "" || resource == "fonts" {
		return 0, true
	}
	attachment, ok := strings.CutPrefix(resource, "fonts/")
	index, err := strconv.Atoi(attachment)
	if !ok || err != nil || index < 0 {
		return 0, false
	}
	return index, true
}

// extractFontResource returns a media file's font manifest ("fonts") or the
// bytes of one font attachment. A missing attachment wraps fs.ErrNotExist.
func extractFontResource(ctx context.Context, converter StyledSubtitleConverter, path, resource string, fontIndex int) ([]byte, string, error) {
	if resource == "fonts" {
		indexes, err := converter.SubtitleFontIndexes(ctx, path)
		if err != nil {
			return nil, "", err
		}
		data, err := json.Marshal(indexes)
		return data, "application/json", err
	}
	data, err := converter.ExtractSubtitleFont(ctx, path, fontIndex)
	return data, "application/octet-stream", err
}

// serveSidecarFont serves the selected media file's font manifest and
// attachments under an external ASS sidecar's playback grant, so the sidecar
// renders with the fonts its styles name (CORE-2907). It takes the same
// extraction slots as the muxed route.
func (h *Handler) serveSidecarFont(w http.ResponseWriter, r *http.Request, grant streamtoken.Grant, scope auth.Scope, token string, file store.MediaFile, resource string) {
	converter, ok := h.subtitles.(StyledSubtitleConverter)
	fontIndex, valid := parseFontResource(resource)
	if !ok || !valid || resource == "" {
		http.NotFound(w, r)
		return
	}
	media, err := h.mediaResolver(r.Context(), grant.MediaID, scope.PlaybackFilter())
	if err != nil {
		http.NotFound(w, r)
		return
	}
	library, err := h.mediaLibrary(r.Context(), media.LibraryID, scope.PlaybackFilter())
	if err != nil || library.Encrypted {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	release, err := h.subtitleJobs.acquireSlot(ctx, h.subtitleWaitLimit())
	if err != nil {
		http.Error(w, "subtitle unavailable", http.StatusServiceUnavailable)
		return
	}
	data, contentType, err := func() ([]byte, string, error) {
		defer release()
		return extractFontResource(ctx, converter, file.Path, resource, fontIndex)
	}()
	if errors.Is(err, fs.ErrNotExist) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "subtitle unavailable", http.StatusServiceUnavailable)
		return
	}
	_, current, err := h.verifyMediaGrant(r.Context(), token, streamtoken.TargetMediaSidecar)
	if err != nil {
		if refuseAccessScheduleEnded(w, err) {
			return
		}
		http.Error(w, "stream ended", endedSubtitleStatus(err))
		return
	}
	if h.sealed != nil && h.sealed(library.ID) ||
		h.subtitleSourceStillVisible(r.Context(), current, grant.MediaID, library.ID, file.ContentFingerprint) != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}
