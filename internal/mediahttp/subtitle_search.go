package mediahttp

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// Online subtitle search (CORE-1690). The handler owns access, visibility and
// the sidecar write; the provider work sits behind SubtitleSearcher, which
// composition adapts from internal/subtitlesearch. A nil searcher (the
// default) means the operator has not enabled any provider: the status route
// reports that and the search and download routes refuse, so the server makes
// no outbound request.

// SubtitleSearchQuery is what the handler knows about the Media: the primary
// file's OpenSubtitles-style hash and size, plus generic title, year and the
// ordered position (sequence, index) plugins contributed. Zero means unknown.
type SubtitleSearchQuery struct {
	OSHash    string
	ByteSize  int64
	Title     string
	Year      int
	Sequence  int
	Index     int
	Languages []string
}

// SubtitleSearchResult is one downloadable candidate, already in wire shape.
type SubtitleSearchResult struct {
	Provider  string  `json:"provider"`
	FileID    string  `json:"fileId"`
	Language  string  `json:"language"`
	Release   string  `json:"release"`
	Rating    float64 `json:"rating"`
	Downloads int     `json:"downloads"`
	HashMatch bool    `json:"hashMatch"`
	SDH       bool    `json:"sdh"`
	Forced    bool    `json:"forced"`
}

// SubtitleSearchProvider reports one configured provider and whether it can be
// asked (a provider without its API key is configured but not ready).
type SubtitleSearchProvider struct {
	ID    string `json:"id"`
	Ready bool   `json:"ready"`
}

// SubtitleSearcher is the consumer-side view of the provider service.
type SubtitleSearcher interface {
	Status(ctx context.Context) []SubtitleSearchProvider
	Search(ctx context.Context, query SubtitleSearchQuery) ([]SubtitleSearchResult, error)
	Download(ctx context.Context, provider, fileID string) ([]byte, error)
}

// Sentinel errors a SubtitleSearcher adapter maps its provider errors onto.
var (
	// ErrSubtitleSearchDisabled: no subtitle provider is enabled.
	ErrSubtitleSearchDisabled = errors.New("online subtitle search is not enabled")
	// ErrSubtitleSearchNoKey: no configured provider has an API key.
	ErrSubtitleSearchNoKey = errors.New("no subtitle provider has an API key")
	// ErrSubtitleSearchNotSubtitle: the downloaded bytes are not a subtitle.
	ErrSubtitleSearchNotSubtitle = errors.New("downloaded file is not a subtitle")
	// ErrSubtitleSearchUnknownProvider: the request named a provider that is not configured.
	ErrSubtitleSearchUnknownProvider = errors.New("unknown subtitle provider")
)

const (
	maxSubtitleSearchBody = 4 << 10
	// maxSidecarNumber bounds the numbered-name walk on collision
	// (<stem>.en.srt, <stem>.en.2.srt, ...).
	maxSidecarNumber = 20
)

// SetSubtitleSearch wires the online subtitle searcher. Nil disables it.
func (h *Handler) SetSubtitleSearch(searcher SubtitleSearcher) {
	h.subtitleSearch = searcher
}

type subtitleSearchRequest struct {
	MediaID   string   `json:"mediaId"`
	Languages []string `json:"languages"`
}

type subtitleDownloadRequest struct {
	MediaID  string `json:"mediaId"`
	Provider string `json:"provider"`
	FileID   string `json:"fileId"`
	Language string `json:"language"`
	SDH      bool   `json:"sdh"`
	Forced   bool   `json:"forced"`
}

// SubtitleSearchStatus reports whether online search is enabled and which
// providers are ready. Any Profile session may read it so the UI can hide the
// entry; canSearch says whether this session may use it.
func (h *Handler) SubtitleSearchStatus(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.profileScope(w, r)
	if !ok {
		return
	}
	providers := []SubtitleSearchProvider{}
	if h.subtitleSearch != nil {
		providers = h.subtitleSearch.Status(r.Context())
	}
	writeSubtitleJSON(w, map[string]any{
		"enabled":   h.subtitleSearch != nil && len(providers) > 0,
		"canSearch": subtitleSearchAllowed(scope),
		"providers": providers,
	})
}

// SearchSubtitles asks the ready providers for subtitles matching one Media.
func (h *Handler) SearchSubtitles(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	var req subtitleSearchRequest
	target, ok := h.subtitleSearchTarget(w, r, &req, func() string { return req.MediaID })
	if !ok {
		return
	}
	languages := make([]string, 0, len(req.Languages))
	for _, tag := range req.Languages {
		if lang := sidecarLanguage(tag); lang != "" {
			languages = append(languages, lang)
		}
	}
	query := SubtitleSearchQuery{
		Title:     target.media.Title,
		Year:      target.media.Year,
		Languages: languages,
	}
	query.Sequence, query.Index = h.orderedPosition(r.Context(), target.media.ID)
	// Every Version is a different encode with its own hash, so each is
	// searched and a hash match on any of them is kept.
	results := []SubtitleSearchResult{}
	seen := map[[2]string]int{}
	for _, file := range target.files {
		query.OSHash, query.ByteSize = file.OSHash, file.SizeBytes
		if target.library.Encrypted {
			// An Encrypted Library's file hash and size identify the exact
			// release it holds; only the title-level query leaves the server.
			query.OSHash, query.ByteSize = "", 0
		}
		found, err := h.subtitleSearch.Search(r.Context(), query)
		if err != nil {
			writeSubtitleSearchError(w, err)
			return
		}
		for _, result := range found {
			key := [2]string{result.Provider, result.FileID}
			if at, dup := seen[key]; dup {
				results[at].HashMatch = results[at].HashMatch || result.HashMatch
				continue
			}
			seen[key] = len(results)
			results = append(results, result)
		}
	}
	writeSubtitleJSON(w, map[string]any{"results": results})
}

// DownloadSubtitle fetches one result and records it as a sidecar caption.
// For a Scanned, unencrypted Library it lands beside each Version's file,
// exactly where a scan would find it: created exclusively (an existing file is
// never overwritten: a taken name moves to the next number). When that folder
// is read-only, and always for a Custodial or Encrypted Library, it lands in
// the managed subtitle store under the data directory instead (CORE-3103),
// sealed under the Library's key when the Library is Encrypted. Either way the
// sidecar row makes the track playable at once, and an activity row records
// who added it so it can be found and removed later.
func (h *Handler) DownloadSubtitle(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	var req subtitleDownloadRequest
	target, ok := h.subtitleSearchTarget(w, r, &req, func() string { return req.MediaID })
	if !ok {
		return
	}
	language := sidecarLanguage(req.Language)
	if language == "" || !validSubtitleToken(req.Provider) || !validSubtitleToken(req.FileID) {
		http.Error(w, "download needs a provider, a file ID and a language", http.StatusBadRequest)
		return
	}
	body, err := h.subtitleSearch.Download(r.Context(), req.Provider, req.FileID)
	if err != nil {
		writeSubtitleSearchError(w, err)
		return
	}
	defer clear(body)
	caption := store.MediaFileSidecarCaption{
		Kind: store.SidecarKindCaption, Format: "srt",
		Language: language, SDH: req.SDH, Forced: req.Forced,
	}
	managed := target.library.Encrypted || target.library.Custodial
	name := ""
	if !managed {
		var status int
		name, status = h.downloadBesideMedia(r, target, caption, body)
		switch status {
		case http.StatusOK:
		case http.StatusConflict:
			managed = true
		default:
			http.Error(w, "subtitle download failed", status)
			return
		}
	}
	if managed {
		var status int
		name, status = h.downloadToManagedStore(r, target, caption, body)
		if status != http.StatusOK {
			message := "subtitle download failed"
			if status == http.StatusConflict {
				message = "the media folder is not writable and no managed subtitle store is available"
			}
			http.Error(w, message, status)
			return
		}
	}
	h.auditSubtitleChange(r.Context(), store.ActivitySubtitleDownload, target)
	writeSubtitleJSON(w, map[string]any{"file": name, "language": language, "managed": managed})
}

// downloadBesideMedia writes body beside every Version, so it is there
// whichever one plays; any failure removes what this request already wrote. A
// read-only folder answers 409 with nothing left behind, so the caller can fall
// back to the managed store.
func (h *Handler) downloadBesideMedia(r *http.Request, target subtitleSearchTarget, caption store.MediaFileSidecarCaption, body []byte) (string, int) {
	roots, err := h.store.LibraryRoots(r.Context(), target.media.LibraryID)
	if err != nil {
		slog.Error("subtitle download roots failed", "media", target.media.ID, "error", err)
		return "", http.StatusInternalServerError
	}
	var undo []func() error
	rollback := func() {
		for _, remove := range undo {
			if rerr := remove(); rerr != nil {
				slog.Error("subtitle download rollback failed", "media", target.media.ID, "error", rerr)
			}
		}
	}
	name := ""
	for i, file := range target.files {
		written, remove, err := writeSidecarExclusive(roots, file.Path, caption.Language, caption.SDH, caption.Forced, body)
		if err != nil {
			rollback()
			if errors.Is(err, fs.ErrPermission) || isReadOnlyFS(err) {
				return "", http.StatusConflict
			}
			slog.Error("subtitle download write failed", "media", target.media.ID, "error", err)
			return "", http.StatusInternalServerError
		}
		undo = append(undo, remove)
		if i == 0 {
			name = written
		}
		row := caption
		row.RelPath = written
		if err := h.store.AddMediaFileSidecarCaption(r.Context(), file.ContentFingerprint, row); err != nil {
			rollback()
			slog.Error("subtitle download record failed", "media", target.media.ID, "error", err)
			return "", http.StatusInternalServerError
		}
	}
	return name, http.StatusOK
}

// downloadToManagedStore stores body once in the Library's managed directory
// and records one managed row per Version. An Encrypted Library's body is
// sealed from memory and its rows go to the Library's own encrypted plane, so
// neither the subtitle nor its row reaches the shared plane in plaintext. Any
// failure removes the rows and the member this request wrote.
func (h *Handler) downloadToManagedStore(r *http.Request, target subtitleSearchTarget, caption store.MediaFileSidecarCaption, body []byte) (string, int) {
	library := target.library
	if !h.managedSubtitlesAvailable(library.Encrypted) {
		return "", http.StatusConflict
	}
	h.managedSubtitleMu.RLock()
	defer h.managedSubtitleMu.RUnlock()
	name, err := h.writeManagedSubtitle(library.ID, library.Encrypted, body)
	if err != nil {
		slog.Error("managed subtitle write failed", "media", target.media.ID, "error", err)
		return "", http.StatusInternalServerError
	}
	caption.RelPath = store.ManagedSidecarPrefix + name
	var recorded []string
	rollback := func() {
		for _, fingerprint := range recorded {
			if _, rerr := h.store.RemoveManagedSidecarCaption(r.Context(), library.ID, fingerprint, caption.RelPath); rerr != nil {
				slog.Error("managed subtitle rollback failed", "media", target.media.ID, "error", rerr)
			}
		}
		if rerr := h.removeManagedSubtitle(library.ID, name); rerr != nil {
			slog.Error("managed subtitle rollback failed", "media", target.media.ID, "error", rerr)
		}
	}
	for _, file := range target.files {
		if err := h.store.AddManagedSidecarCaption(r.Context(), library.ID, file.ContentFingerprint, caption); err != nil {
			rollback()
			slog.Error("managed subtitle record failed", "media", target.media.ID, "error", err)
			return "", http.StatusInternalServerError
		}
		recorded = append(recorded, file.ContentFingerprint)
	}
	return caption.RelPath, http.StatusOK
}

// auditSubtitleChange records who added or removed a subtitle on a Media. A
// failed append is logged; the change itself has already happened.
func (h *Handler) auditSubtitleChange(ctx context.Context, action string, target subtitleSearchTarget) {
	if err := h.store.AppendActivity(ctx, store.ActivityEntry{
		OccurredAt: time.Now().UTC(),
		Action:     action,
		SessionID:  target.scope.SessionID,
		DeviceID:   target.scope.DeviceID,
		ProfileID:  target.scope.ProfileID,
		TargetType: "media",
		TargetID:   string(target.media.ID),
		LibraryID:  target.media.LibraryID,
	}); err != nil {
		slog.Error("subtitle audit append failed", "action", action, "media", target.media.ID, "error", err)
	}
}

type subtitleRemoveRequest struct {
	MediaID string `json:"mediaId"`
	File    string `json:"file"`
}

// RemoveSubtitle removes a downloaded subtitle that lives in the managed
// subtitle store (CORE-3103): the "file" a download answered with
// "managed": true. Its row goes from every Version of the Media, the stored
// member goes once no row of the Library names it, and a subtitle.remove
// activity row records who removed it. A subtitle written beside the media is
// an ordinary file in the operator's folder and is removed there, so any other
// name answers 404. Removal needs the same authority as download but not an
// enabled provider.
func (h *Handler) RemoveSubtitle(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	var req subtitleRemoveRequest
	target, ok := h.subtitleMediaTarget(w, r, false, &req, func() string { return req.MediaID })
	if !ok {
		return
	}
	name, managed := store.ManagedSidecarName(req.File)
	if !managed || !validManagedSubtitleName(name) {
		http.Error(w, "unknown managed subtitle", http.StatusNotFound)
		return
	}
	library := target.library
	removed := false
	for _, file := range target.files {
		gone, err := h.store.RemoveManagedSidecarCaption(r.Context(), library.ID, file.ContentFingerprint, req.File)
		if err != nil {
			writeSubtitleWriteError(w, err, "subtitle removal failed")
			return
		}
		removed = removed || gone
	}
	if !removed {
		http.Error(w, "unknown managed subtitle", http.StatusNotFound)
		return
	}
	h.auditSubtitleChange(r.Context(), store.ActivitySubtitleRemove, target)
	// A member another Media's row still names stays; an unreferenced one goes.
	// A failure here leaves an unreferenced member, never a dangling row.
	names, err := h.store.ManagedSidecarNames(r.Context(), library.ID)
	if err == nil && !slices.Contains(names, name) {
		err = h.removeManagedSubtitle(library.ID, name)
	}
	if err != nil {
		slog.Error("managed subtitle member removal failed", "media", target.media.ID, "error", err)
	}
	writeSubtitleJSON(w, map[string]any{"file": req.File, "removed": true})
}

type subtitleSearchTarget struct {
	scope   auth.Scope
	media   store.Media
	library store.Library
	// files is the first Part of each Version, the primary Version first.
	files []store.MediaFile
}

// subtitleSearchTarget runs the shared preamble: a Profile session allowed to
// search, an enabled searcher, a capped body, and a Media this session can see
// in an unsealed Library with a primary file. Encrypted and Custodial
// Libraries are served through the managed subtitle store (CORE-3103).
func (h *Handler) subtitleSearchTarget(w http.ResponseWriter, r *http.Request, into any, mediaID func() string) (subtitleSearchTarget, bool) {
	return h.subtitleMediaTarget(w, r, true, into, mediaID)
}

// subtitleMediaTarget is the preamble shared by search, download and removal:
// an allowed Profile session, an enabled searcher when needsSearch, a capped
// body, and a visible, unsealed Media with a primary file, plus its Library and
// the first Part of each Version. Removal does not need the searcher: a
// subtitle stays removable after the provider is turned off.
func (h *Handler) subtitleMediaTarget(w http.ResponseWriter, r *http.Request, needsSearch bool, into any, mediaID func() string) (subtitleSearchTarget, bool) {
	scope, ok := h.profileScope(w, r)
	if !ok {
		return subtitleSearchTarget{}, false
	}
	if !subtitleSearchAllowed(scope) {
		http.Error(w, "online subtitle search needs an adult Profile or a manager device", http.StatusForbidden)
		return subtitleSearchTarget{}, false
	}
	if needsSearch && (h.subtitleSearch == nil || len(h.subtitleSearch.Status(r.Context())) == 0) {
		http.Error(w, "online subtitle search is not enabled", http.StatusNotFound)
		return subtitleSearchTarget{}, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxSubtitleSearchBody)
	if !decodeSubtitleWrite(w, r, into) {
		return subtitleSearchTarget{}, false
	}
	id := store.MediaID(strings.TrimSpace(mediaID()))
	if id == "" {
		http.Error(w, "media ID is required", http.StatusBadRequest)
		return subtitleSearchTarget{}, false
	}
	media, err := h.store.Media(r.Context(), id, scope.PlaybackFilter())
	if err != nil || h.sealedMedia(r, id, scope) {
		http.Error(w, "unknown media", http.StatusNotFound)
		return subtitleSearchTarget{}, false
	}
	library, err := h.mediaLibrary(r.Context(), media.LibraryID, scope.PlaybackFilter())
	if err != nil {
		http.Error(w, "unknown media", http.StatusNotFound)
		return subtitleSearchTarget{}, false
	}
	primary, err := h.store.PrimaryMediaFile(r.Context(), id, scope.PlaybackFilter())
	if err != nil || primary.Path == "" {
		http.Error(w, "media has no file", http.StatusConflict)
		return subtitleSearchTarget{}, false
	}
	files := []store.MediaFile{primary}
	all, err := h.store.MediaFilesForMedia(r.Context(), id, scope.PlaybackFilter())
	if err != nil {
		http.Error(w, "media has no file", http.StatusConflict)
		return subtitleSearchTarget{}, false
	}
	versions := map[string]bool{primary.VersionLabel: true}
	for _, file := range all { // ordered by Version, then Part
		if file.Path == "" || versions[file.VersionLabel] {
			continue
		}
		versions[file.VersionLabel] = true
		files = append(files, file)
	}
	return subtitleSearchTarget{scope: scope, media: media, library: library, files: files}, true
}

// subtitleSearchAllowed: searching reaches the network and downloading writes
// beside the media, so it takes the same authority as other operator-facing
// lookups: an adult Profile or a manager device.
func subtitleSearchAllowed(scope auth.Scope) bool {
	return scope.DeviceRole == store.DeviceRoleManager || scope.Profile == store.ProfileAdult
}

// orderedPosition reads the generic ordered position plugins contribute as
// card fields. Missing or unreadable fields leave the position unknown.
func (h *Handler) orderedPosition(ctx context.Context, id store.MediaID) (sequence, index int) {
	fields, err := h.store.MediaCardFieldValues(ctx, []store.MediaID{id}, []string{"sequence", "index"})
	if err != nil {
		return 0, 0
	}
	return wholeNumber(fields[id]["sequence"].Number), wholeNumber(fields[id]["index"].Number)
}

func wholeNumber(v float64) int {
	if v < 1 || v > 100000 || v != math.Trunc(v) {
		return 0
	}
	return int(v)
}

func writeSubtitleSearchError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrSubtitleSearchDisabled):
		http.Error(w, "online subtitle search is not enabled", http.StatusNotFound)
	case errors.Is(err, ErrSubtitleSearchNoKey):
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"no subtitle provider has an API key","code":"NO_KEY"}` + "\n"))
	case errors.Is(err, ErrSubtitleSearchUnknownProvider):
		http.Error(w, "unknown subtitle provider", http.StatusBadRequest)
	case errors.Is(err, ErrSubtitleSearchNotSubtitle):
		http.Error(w, "the provider did not return a subtitle", http.StatusBadGateway)
	default:
		slog.Warn("subtitle provider request failed", "error", err)
		http.Error(w, "the subtitle provider did not answer", http.StatusBadGateway)
	}
}

// validSubtitleToken accepts a short opaque provider or file identifier.
func validSubtitleToken(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

// sidecarLanguage normalizes a BCP 47-ish tag to the form a scan records for a
// sidecar ("pt-br" becomes "pt-BR"; "zh-Hant" keeps only "zh"), or "" when it
// has no plain language subtag that can sit in a file name.
func sidecarLanguage(tag string) string {
	tag = strings.ToLower(strings.TrimSpace(strings.ReplaceAll(tag, "_", "-")))
	primary, region, hasRegion := strings.Cut(tag, "-")
	if len(primary) < 2 || len(primary) > 3 || !lowerLetters(primary) {
		return ""
	}
	if !hasRegion {
		return primary
	}
	if len(region) == 2 && lowerLetters(region) {
		return primary + "-" + strings.ToUpper(region)
	}
	// Script or numeric-region tags (zh-Hant, es-419) keep their language.
	return primary
}

func lowerLetters(s string) bool {
	for _, c := range s {
		if c < 'a' || c > 'z' {
			return false
		}
	}
	return s != ""
}

// writeSidecarExclusive creates <stem>.<lang>[.sdh|.forced][.n].srt beside
// mediaPath, never replacing an existing file. It holds a root on the Library
// root that contains the media file and descends to its folder through that
// root, so a symlink swapped into the path cannot redirect the write outside
// the Library. It returns the name it created and a func that removes it.
func writeSidecarExclusive(libraryRoots []string, mediaPath, language string, sdh, forced bool, body []byte) (string, func() error, error) {
	libraryRoot, rel, ok := containingRoot(libraryRoots, filepath.Dir(mediaPath))
	if !ok {
		return "", nil, errors.New("media file is not under a Library root")
	}
	top, err := os.OpenRoot(libraryRoot)
	if err != nil {
		return "", nil, err
	}
	defer top.Close()
	root := top
	if rel != "." {
		if root, err = top.OpenRoot(rel); err != nil {
			return "", nil, err
		}
		defer root.Close()
	}
	base := filepath.Base(mediaPath)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	suffix := strings.ToLower(language)
	switch {
	case forced:
		suffix += ".forced"
	case sdh:
		suffix += ".sdh"
	}
	for n := 1; n <= maxSidecarNumber; n++ {
		name := stem + "." + suffix + ".srt"
		if n > 1 {
			name = fmt.Sprintf("%s.%s.%d.srt", stem, suffix, n)
		}
		f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", nil, err
		}
		_, werr := f.Write(body)
		cerr := f.Close()
		if werr != nil || cerr != nil {
			_ = root.Remove(name)
			return "", nil, errors.Join(werr, cerr)
		}
		removePath := filepath.Join(rel, name)
		remove := func() error {
			r, err := os.OpenRoot(libraryRoot)
			if err != nil {
				return err
			}
			defer r.Close()
			return r.Remove(removePath)
		}
		return name, remove, nil
	}
	return "", nil, errors.New("too many subtitle files for this language")
}

// containingRoot picks the Library root that lexically contains dir and the
// path of dir relative to it.
func containingRoot(roots []string, dir string) (string, string, bool) {
	dir = filepath.Clean(dir)
	for _, root := range roots {
		root = filepath.Clean(root)
		rel, err := filepath.Rel(root, dir)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		return root, rel, true
	}
	return "", "", false
}

// isReadOnlyFS reports a write refused because the filesystem is mounted
// read-only (a common media share setup).
func isReadOnlyFS(err error) bool {
	return errors.Is(err, syscall.EROFS)
}
