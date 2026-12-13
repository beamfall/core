package graph

import (
	"context"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/lyrics"
	"github.com/beamfall/core/internal/store"
)

// lyricsFieldName is the text Media field a plugin hydrates lyrics into.
const lyricsFieldName = "lyrics"

// MediaLyricsInfo is mediaLyrics(mediaID): the lyrics of an audio Media item,
// or the transcript stored for any Media item. Synced lyrics carry a startMs
// on every line, ascending. Source is "document" (a stored transcript
// document, CORE-2965), "sidecar-lrc", "embedded", "metadata", "sidecar-txt",
// or "" with no lines.
type MediaLyricsInfo struct {
	Synced bool             `json:"synced"`
	Source string           `json:"source"`
	Lines  []MediaLyricLine `json:"lines"`
}

// MediaLyricLine is one lyric line; startMs is set only for synced lyrics.
type MediaLyricLine struct {
	StartMs *int   `json:"startMs,omitempty"`
	Text    string `json:"text"`
}

// SetLyricsProviders configures pluggable lyrics providers evaluated ahead
// of Core's built-in sidecar, embedded, and field resolution.
func (h *Handler) SetLyricsProviders(providers ...lyrics.Provider) {
	var out []lyrics.Provider
	for _, p := range providers {
		if p != nil {
			out = append(out, p)
		}
	}
	h.lyricsProviders = out
}

// mediaLyrics resolves mediaLyrics(mediaID), read at request time from the
// item's primary file, its same-name sidecars and its lyrics field (CORE-1638).
// A stored transcript document comes first, for any item class, since a feed
// item has one before its file is downloaded (CORE-2965). Otherwise non-audio
// items answer no lines without touching the file system.
func (h *Handler) mediaLyrics(ctx context.Context, scope auth.Scope, req request) (MediaLyricsInfo, error) {
	empty := MediaLyricsInfo{Lines: []MediaLyricLine{}}
	mediaID := store.MediaID(trimmedVariable(req, "mediaID"))
	if mediaID == "" {
		return empty, clientError("mediaID is required")
	}
	if err := h.requireWalkUpOrCommandedMedia(ctx, scope, mediaID); err != nil {
		return empty, err
	}
	media, err := h.store.Media(ctx, mediaID, scope.PlaybackFilter())
	if err != nil {
		return empty, clientError("unknown media")
	}
	if transcript, ok := h.storedTranscript(ctx, mediaID, scope); ok {
		return lyricsInfo(transcript, lyricsSourceDocument), nil
	}
	if media.Class != store.MediaClassAudio {
		return empty, nil
	}
	files, err := h.store.MediaFilesForMedia(ctx, mediaID, scope.LibraryFilter())
	if err != nil {
		return empty, clientError("unknown media")
	}
	doc, source := lyrics.NewResolver(h.lyricsProviders...).Resolve(ctx, primaryMediaPath(files), h.lyricsFieldText(ctx, mediaID, scope))
	return lyricsInfo(doc, source), nil
}

// lyricsSourceDocument is the mediaLyrics source of a stored transcript.
const lyricsSourceDocument = "document"

func lyricsInfo(doc lyrics.Document, source string) MediaLyricsInfo {
	info := MediaLyricsInfo{Synced: doc.Synced, Source: source, Lines: make([]MediaLyricLine, 0, len(doc.Lines))}
	for _, line := range doc.Lines {
		info.Lines = append(info.Lines, MediaLyricLine{StartMs: line.StartMs, Text: line.Text})
	}
	return info
}

// storedTranscript parses the item's stored transcript document; ok is false
// when none is stored or it holds no lines.
func (h *Handler) storedTranscript(ctx context.Context, mediaID store.MediaID, scope auth.Scope) (lyrics.Document, bool) {
	stored, ok, err := h.store.MediaDocumentFor(ctx, mediaID, store.MediaDocumentTranscript, scope.LibraryFilter())
	if err != nil || !ok {
		return lyrics.Document{}, false
	}
	doc := lyrics.ParseTranscript(stored.Body, stored.MediaType)
	return doc, !doc.Empty()
}

// primaryMediaPath picks the first Part of the default Version, else the
// first file.
func primaryMediaPath(files []store.MediaFile) string {
	for _, file := range files {
		if file.VersionLabel == "" && file.PartOrdinal == 0 {
			return file.Path
		}
	}
	if len(files) > 0 {
		return files[0].Path
	}
	return ""
}

// lyricsFieldText returns the item's lyrics field text unless the owning
// plugin marks the field Sensitive.
func (h *Handler) lyricsFieldText(ctx context.Context, mediaID store.MediaID, scope auth.Scope) string {
	fields, err := h.store.MediaFields(ctx, mediaID, scope.LibraryFilter())
	if err != nil {
		return ""
	}
	for _, field := range fields {
		if field.Name != lyricsFieldName || field.Type != store.EntityFieldText {
			continue
		}
		if h.mediaFieldSpecs(ctx, mediaID)[lyricsFieldName].Sensitive {
			return ""
		}
		return field.Text
	}
	return ""
}
