package graph

import (
	"context"
	"strings"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/lyrics"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// lyricsFieldName is the text Media field a plugin hydrates lyrics into.
const lyricsFieldName = "lyrics"

// MediaLyricsInfo is mediaLyrics(mediaID): the lyrics of an audio Media item,
// or the transcript stored for any Media item. Synced lyrics carry a startMs
// on every line, ascending. Source is "document" (a stored transcript
// document, CORE-2965), "sidecar-lrc", "embedded", "metadata", "sidecar-txt",
// "lrclib", or "" with no lines.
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

// SetLyricsFetcher configures an optional online lyrics fetcher consulted when
// local sources and the SQLite lyrics cache have no lyrics.
func (h *Handler) SetLyricsFetcher(fetcher lyrics.OnlineFetcher) {
	h.lyricsFetcher = fetcher
}

// mediaLyrics resolves mediaLyrics(mediaID), read at request time from the
// item's primary file, its same-name sidecars and its lyrics field (CORE-1638).
// A stored transcript document comes first, for any item class, since a feed
// item has one before its file is downloaded (CORE-2965). Otherwise non-audio
// items answer no lines without touching the file system. For audio items with
// no local lyrics, cached SQLite lyrics documents are checked before falling
// back to the configured online fetcher (for non-restricted, non-encrypted
// libraries) and persisting the result into SQLite.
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
	fields, _ := h.store.MediaFields(ctx, mediaID, scope.LibraryFilter())
	specs := h.mediaFieldSpecs(ctx, mediaID)
	doc, source := lyrics.NewResolver(h.lyricsProviders...).Resolve(ctx, primaryMediaPath(files), lyricsFieldTextFrom(fields, specs))
	if !doc.Empty() {
		return lyricsInfo(doc, source), nil
	}
	if cached, cachedSource, ok := h.storedLyrics(ctx, mediaID, scope); ok {
		return lyricsInfo(cached, cachedSource), nil
	}
	if h.lyricsFetcher == nil {
		return empty, nil
	}
	restricted, err := h.store.LibraryRestricted(ctx, media.LibraryID)
	if err != nil || restricted {
		return empty, nil
	}
	encrypted, err := h.store.LibraryEncrypted(ctx, media.LibraryID)
	if err != nil || encrypted {
		return empty, nil
	}
	artist, album := h.lyricsLookupMetadata(ctx, scope, mediaID, fields, specs)
	rawBody, mediaType, fetchedDoc, ok := h.lyricsFetcher.Lookup(ctx, lyrics.LookupQuery{
		TrackName:       media.Title,
		ArtistName:      artist,
		AlbumName:       album,
		DurationSeconds: media.DurationSeconds,
	})
	if !ok || fetchedDoc.Empty() {
		return empty, nil
	}
	if mediaType == "" {
		if fetchedDoc.Synced {
			mediaType = "text/lrc"
		} else {
			mediaType = "text/plain"
		}
	}
	_ = h.store.PutMediaDocument(ctx, store.MediaDocument{
		MediaID:   mediaID,
		Kind:      store.MediaDocumentLyrics,
		SourceURL: lyricsSourceLRCLIB,
		MediaType: mediaType,
		Body:      []byte(rawBody),
		FetchedAt: h.now(),
	})
	return lyricsInfo(fetchedDoc, lyricsSourceLRCLIB), nil
}

const (
	// lyricsSourceDocument is the mediaLyrics source of a stored transcript or generic cached document.
	lyricsSourceDocument = "document"
	// lyricsSourceLRCLIB is the mediaLyrics source and stored SourceURL for LRCLIB lookups.
	lyricsSourceLRCLIB = "lrclib"
)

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

// storedLyrics reads a cached lyrics document from SQLite without hitting the network.
func (h *Handler) storedLyrics(ctx context.Context, mediaID store.MediaID, scope auth.Scope) (lyrics.Document, string, bool) {
	stored, ok, err := h.store.MediaDocumentFor(ctx, mediaID, store.MediaDocumentLyrics, scope.LibraryFilter())
	if err != nil || !ok {
		return lyrics.Document{}, "", false
	}
	var doc lyrics.Document
	if strings.EqualFold(strings.TrimSpace(stored.MediaType), "text/lrc") {
		doc = lyrics.ParseLRC(string(stored.Body))
	} else {
		doc = lyrics.ParsePlain(string(stored.Body))
	}
	if doc.Empty() {
		return lyrics.Document{}, "", false
	}
	source := lyricsSourceDocument
	if stored.SourceURL == lyricsSourceLRCLIB {
		source = lyricsSourceLRCLIB
	}
	return doc, source, true
}

func (h *Handler) lyricsLookupMetadata(
	ctx context.Context,
	scope auth.Scope,
	mediaID store.MediaID,
	fields []store.MediaField,
	specs map[string]plugin.FieldSpec,
) (artist, album string) {
	for _, field := range fields {
		if field.Type != store.EntityFieldText || specs[field.Name].Sensitive {
			continue
		}
		text := strings.TrimSpace(field.Text)
		if text == "" {
			continue
		}
		switch field.Name {
		case "artist":
			if artist == "" {
				artist = text
			}
		case "album":
			if album == "" {
				album = text
			}
		}
	}
	if artist != "" && album != "" {
		return artist, album
	}
	for _, credit := range h.mediaCredits(ctx, scope, mediaID) {
		title := strings.TrimSpace(credit.Title)
		if title == "" {
			continue
		}
		switch credit.Archetype {
		case "person":
			if artist == "" {
				artist = title
			}
		case "container":
			if album == "" {
				album = title
			}
		}
	}
	if artist == "" {
		if related, err := h.store.EntitiesForMedia(ctx, mediaID, "artist", scope.LibraryFilter()); err == nil && len(related) > 0 {
			artist = strings.TrimSpace(related[0].Entity.Title)
		}
	}
	if album == "" {
		for _, rel := range []string{"album-track", "album"} {
			if related, err := h.store.EntitiesForMedia(ctx, mediaID, rel, scope.LibraryFilter()); err == nil && len(related) > 0 {
				if title := strings.TrimSpace(related[0].Entity.Title); title != "" {
					album = title
					break
				}
			}
		}
	}
	return artist, album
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

func lyricsFieldTextFrom(fields []store.MediaField, specs map[string]plugin.FieldSpec) string {
	for _, field := range fields {
		if field.Name != lyricsFieldName || field.Type != store.EntityFieldText {
			continue
		}
		if specs[lyricsFieldName].Sensitive {
			return ""
		}
		return field.Text
	}
	return ""
}
