// Package mediahttp serves token-gated Media bytes.
package mediahttp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/genassets"
	"github.com/beamfall/core/internal/photometa"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/playback/subtitleingest"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/streamtoken"
)

// Handler serves media-byte routes.
type Handler struct {
	OpenOrigin            func(context.Context, store.LibraryID, store.MediaFile, func() bool) (io.ReadSeekCloser, error)
	store                 *store.Store
	auth                  *auth.Service
	tokens                *streamtoken.Service
	artwork               *artwork.Service
	hls                   *playback.Sessions
	playback              *playback.Service
	assets                *genassets.Service
	artworkCandidateFetch ArtworkCandidateFetcher
	providerSubtitles     *ProviderSubtitleFetcher
	subtitles             SubtitleConverter
	subtitleDir           string
	managedSubtitleDir    string
	// managedSubtitleMu keeps a download's member write and row record atomic
	// against the sweeps, which delete members that no row names.
	managedSubtitleMu  sync.RWMutex
	subtitleJobs       subtitleJobs
	subtitleWait       time.Duration
	encryptedSubtitles EncryptedSubtitleExtractor
	encryptedObjects   EncryptedObjectWriter
	hotSegments        *hotSegmentCache
	artworkCache       *artworkCache
	sealed             SealedPredicate
	liveRevocation     func(store.LibraryID) <-chan struct{}
	encryptedBytes     EncryptedByteDecryptor
	mediaResolver      func(context.Context, store.MediaID, store.LibraryFilter) (store.Media, error)
	subtitleSearch     SubtitleSearcher
	selectors          *playback.SelectorService
	proxyArchiveRoot   string
	renditionUseMu     sync.Mutex
	renditionUseAt     map[store.PlaybackRenditionID]time.Time
	prewarmWG          sync.WaitGroup
	prewarmEnvMode     string
}

// SealedPredicate reports whether a Library is currently Sealed (ADR-0098 area
// 2). Every byte/asset route refuses a previously-minted token once its Media's
// Library is sealed. Composition wires it off libencrypt.Manager.Sealed; nil
// (the default) treats no Library as sealed, so deployments without library
// encryption pay nothing.
type SealedPredicate func(libraryID store.LibraryID) bool

// SetSealed wires the Sealed Library predicate (ADR-0098 area 2). Nil disables it.
func (h *Handler) SetSealed(sealed SealedPredicate) {
	h.sealed = sealed
}

// SetEncryptedLiveRevocation wires the per-unseal token for live playback.
func (h *Handler) SetEncryptedLiveRevocation(token func(store.LibraryID) <-chan struct{}) {
	h.liveRevocation = token
}

// SetSelectors wires the Part selector service playbackInfo mints with, so the
// direct route can serve a multi-Part Version's later Parts (CORE-3636). Nil
// (the default) refuses every Part request.
func (h *Handler) SetSelectors(selectors *playback.SelectorService) {
	h.selectors = selectors
}

// SetProxyArchiveRoot wires the proxy archive folder (proxytee.Service
// ArchiveDir) that promoted first-play copies live under, so the direct route
// can open them rooted on it (CORE-3652). "" (the default) serves none.
func (h *Handler) SetProxyArchiveRoot(dir string) {
	h.proxyArchiveRoot = dir
}

// SetPrewarmEnvMode sets an optional bootstrap environment override for the
// global speculative pre-warm mode ("off", "metadata", or "transcode").
func (h *Handler) SetPrewarmEnvMode(mode string) {
	h.prewarmEnvMode = mode
}

// EncryptedByteDecryptor decrypts one encrypted-Library ciphertext object after
// the byte route has already rechecked Stream Token, Session/Reveal, and Sealed
// state. It returns plaintext bytes in memory; no plaintext file is created.
type EncryptedByteDecryptor interface {
	DecryptBytes(libraryID store.LibraryID, ciphertextPath, objectClass, immutableObjectID string) ([]byte, error)
}

// EncryptedByteReadSeeker is the streaming extension used by live encoding.
// Implementations decrypt chunks on demand and must return a fresh reader for
// each request. mediahttp owns closing the returned reader. Every open carries
// the caller-derived immutable object identity (persisted content fingerprint
// or persisted derivative ids — never the path) so ciphertext presented under
// the wrong identity fails closed. The identity travels as plain strings; the
// composition root adapts them onto libencrypt's ObjectContext.
type EncryptedByteReadSeeker interface {
	OpenDecryptReader(libraryID store.LibraryID, ciphertextPath, objectClass, immutableObjectID string) (io.ReadSeekCloser, error)
}

// EncryptedFileReadSeeker streams direct play from the verified ciphertext
// descriptor. The route owns both the file and the returned plaintext reader.
type EncryptedFileReadSeeker interface {
	OpenDecryptFile(libraryID store.LibraryID, ciphertext *os.File, objectClass, immutableObjectID string) (io.ReadSeekCloser, error)
}

// EncryptedFileDecryptor decrypts a whole object in memory from the verified
// ciphertext descriptor.
type EncryptedFileDecryptor interface {
	DecryptFileBytes(libraryID store.LibraryID, ciphertext *os.File, objectClass, immutableObjectID string) ([]byte, error)
}

// Encrypted object classes — the byte routes' view of libencrypt's closed
// ObjectClass vocabulary (kept as plain strings so this package stays
// decoupled from the crypto layer; the adapter validates them fail-closed).
const (
	encryptedClassMediaBytes     = "media-bytes"
	encryptedClassGeneratedAsset = "generated-asset"
	streamTokenCacheControl      = "private, no-store"
)

type streamTokenResponseWriter struct {
	http.ResponseWriter
}

// MarkStreamTokenResponseNonStorable guards the header commit because
// http.ServeContent removes cache directives from its generated error replies.
func MarkStreamTokenResponseNonStorable(w http.ResponseWriter) http.ResponseWriter {
	wrapped := &streamTokenResponseWriter{ResponseWriter: w}
	wrapped.markNonStorable()
	return wrapped
}

func (w *streamTokenResponseWriter) WriteHeader(statusCode int) {
	w.markNonStorable()
	w.ResponseWriter.WriteHeader(statusCode)
}

func (w *streamTokenResponseWriter) Write(body []byte) (int, error) {
	w.markNonStorable()
	return w.ResponseWriter.Write(body)
}

func (w *streamTokenResponseWriter) ReadFrom(src io.Reader) (int64, error) {
	w.markNonStorable()
	if readerFrom, ok := w.ResponseWriter.(io.ReaderFrom); ok {
		return readerFrom.ReadFrom(src)
	}
	return io.Copy(w.ResponseWriter, src)
}

func (w *streamTokenResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *streamTokenResponseWriter) markNonStorable() {
	w.Header().Set("Cache-Control", streamTokenCacheControl)
}

// SetEncryptedBytes wires the encrypted-Library byte decryptor. Nil means
// encrypted originals fail closed.
func (h *Handler) SetEncryptedBytes(decryptor EncryptedByteDecryptor) {
	h.encryptedBytes = decryptor
}

// sealedMedia reports whether the Media's Library is currently Sealed. Resolving
// the Media under scope.LibraryFilter also re-checks reveal/hide; a sealed (or
// unresolvable) Media short-circuits the byte route to a fail-closed refusal.
// Returns false when no sealed predicate is wired (nothing is sealed).
func (h *Handler) sealedMedia(r *http.Request, mediaID store.MediaID, scope auth.Scope) bool {
	_, sealed := h.sealedMediaRecord(r, mediaID, scope)
	return sealed
}

// sealedMediaRecord is sealedMedia that also returns the Media it resolved, so
// a caller that needs the row does not repeat the visibility query. The Media is
// the zero value when no sealed predicate is wired (nothing was resolved) or
// the lookup failed; callers that need it fall back to their own read.
func (h *Handler) sealedMediaRecord(r *http.Request, mediaID store.MediaID, scope auth.Scope) (store.Media, bool) {
	if h.sealed == nil {
		return store.Media{}, false
	}
	media, err := h.store.Media(r.Context(), mediaID, scope.PlaybackFilter())
	if err != nil {
		// Unresolvable under the live filter: treat as denied (fail closed).
		return store.Media{}, true
	}
	return media, h.sealed(media.LibraryID)
}

func (h *Handler) verifyMediaGrant(ctx context.Context, token string, target streamtoken.Target) (streamtoken.Grant, auth.Scope, error) {
	if h.tokens == nil {
		return streamtoken.Grant{}, auth.Scope{}, errors.New("stream token service unavailable")
	}
	authenticated, err := h.tokens.Authenticate(token, target)
	if err != nil {
		return streamtoken.Grant{}, auth.Scope{}, err
	}
	return h.verifyAuthenticatedMediaGrant(ctx, authenticated)
}

func (h *Handler) verifyAuthenticatedMediaGrant(ctx context.Context, authenticated streamtoken.AuthenticatedGrant) (streamtoken.Grant, auth.Scope, error) {
	grant := authenticated.Grant()
	scope, err := h.auth.MediaByteScope(ctx, grant.SessionID, grant.MediaID)
	if err != nil {
		if auth.AccessScheduleEnded(err) && !h.grantMaySeeScheduleReason(ctx, err, authenticated) {
			// The schedule refusal belongs to the Profile the session held
			// when the schedule was evaluated. A token signed for another
			// Profile or device, or one whose own bindings no longer hold,
			// gets the generic refusal and never learns that Profile's
			// schedule state (CORE-2950).
			return streamtoken.Grant{}, auth.Scope{}, errStreamTokenScopeMismatch
		}
		return streamtoken.Grant{}, auth.Scope{}, sessionUnresolvedError{err: err}
	}
	grant, err = h.verifyCompatDecision(ctx, authenticated, scope)
	if err != nil {
		return streamtoken.Grant{}, auth.Scope{}, err
	}
	if err := verifyReceiverBinding(grant); err != nil {
		return streamtoken.Grant{}, auth.Scope{}, err
	}
	return grant, scope, nil
}

// refuseAccessScheduleEnded answers a grant verification that failed only
// because the session's managed Profile is outside its access schedule: 403
// with the ACCESS_SCHEDULE_ENDED reason in the X-Beamfall-Denial-Reason
// header, so a player can tell it from an expired or revoked stream
// (CORE-2950). For every other failure it writes nothing and reports false,
// and the route keeps its own status. The Stream Token verified before the
// session was resolved, and verifyAuthenticatedMediaGrant surfaces the reason
// only when the session snapshot the schedule was evaluated against holds the
// grant's Profile and device and the grant's other bindings still verify, so
// it reaches only that Profile's own player.
func refuseAccessScheduleEnded(w http.ResponseWriter, err error) bool {
	if !auth.AccessScheduleEnded(err) {
		return false
	}
	w.Header().Set(auth.DenialReasonHeader, auth.DenialReasonAccessScheduleEnded)
	http.Error(w, "access schedule ended", http.StatusForbidden)
	return true
}

// errStreamTokenScopeMismatch refuses a grant whose signed session binding no
// longer matches the live session.
var errStreamTokenScopeMismatch = errors.New("stream token scope mismatch")

// sessionUnresolvedError marks a grant refused because its session did not
// resolve to a scope, so a route can classify the failure from the one
// lookup that refused it instead of a second read that may disagree.
type sessionUnresolvedError struct{ err error }

func (e sessionUnresolvedError) Error() string { return e.err.Error() }

func (e sessionUnresolvedError) Unwrap() error { return e.err }

// grantMaySeeScheduleReason reports whether a grant refused on the access
// schedule may carry that reason. The session snapshot the schedule was
// evaluated against must hold the grant's session, Profile and device, and
// the grant's live bindings and compatibility decision must still verify,
// exactly as they would have to before the grant serves bytes. A restricted
// grant never qualifies: Reveal holds only for an adult Profile, and a Profile
// under an access schedule is never one, so the grant fails Reveal on its own.
func (h *Handler) grantMaySeeScheduleReason(ctx context.Context, err error, authenticated streamtoken.AuthenticatedGrant) bool {
	grant := authenticated.Grant()
	if grant.Restricted {
		return false
	}
	bound := auth.SessionBinding{SessionID: grant.SessionID, ProfileID: grant.ProfileID, DeviceID: grant.DeviceID}
	if !auth.AccessScheduleReasonVisible(err, &bound) {
		return false
	}
	// The evaluated Profile is managed, so it can hold neither Reveal nor a
	// Player binding. The snapshot supplies the identity for live verification.
	if _, err := h.verifyCompatDecision(ctx, authenticated, auth.Scope{
		SessionID: bound.SessionID, ProfileID: bound.ProfileID, DeviceID: bound.DeviceID,
	}); err != nil {
		return false
	}
	return verifyReceiverBinding(grant) == nil
}

// errUnverifiedReceiver refuses bytes for a receiver-bound grant whose receiver
// profile never resolved through the ADR-0161 quirks selectors.
var errUnverifiedReceiver = errors.New("unverified receiver profile")

// verifyReceiverBinding enforces the SUBSYS-20 trust boundary: never serve bytes
// on an unverified receiver assumption. It lives in verifyMediaGrant so every
// byte route inherits it — a per-route copy left Direct unguarded.
func verifyReceiverBinding(grant streamtoken.Grant) error {
	if !grant.ReceiverBound {
		return nil
	}
	if !grant.ReceiverProfileResolved || !grant.HasResolvedProfileCapability() {
		return errUnverifiedReceiver
	}
	return nil
}

type ArtworkCandidateFetcher interface {
	FetchResource(ctx context.Context, rawURL string) ([]byte, error)
}

// SubtitleConverter extracts a muxed text subtitle stream (by absolute ffprobe
// stream index) from src and writes it to dst as WebVTT.
// Satisfied by *ffmpeg.Runner.
type SubtitleConverter interface {
	ExtractSubtitleToWebVTT(ctx context.Context, src string, streamIndex int, dst string) error
}

// NewHandler creates a media HTTP handler.
func NewHandler(st *store.Store, authService *auth.Service, tokens *streamtoken.Service, artworkService *artwork.Service, hls *playback.Sessions) *Handler {
	return &Handler{
		store:         st,
		auth:          authService,
		tokens:        tokens,
		artwork:       artworkService,
		hls:           hls,
		artworkCache:  newArtworkCache(defaultArtworkCacheMaxBytes),
		mediaResolver: st.Media,
	}
}

// SetPlayback wires the playback negotiation service used by pre-warm.
func (h *Handler) SetPlayback(service *playback.Service) {
	h.playback = service
}

// SetAssets wires the Generated Assets service so the assets route can
// resolve fingerprint-keyed files. Nil (the default) serves nothing.
func (h *Handler) SetAssets(assets *genassets.Service) {
	h.assets = assets
}

func (h *Handler) SetArtworkCandidateFetcher(fetcher ArtworkCandidateFetcher) {
	h.artworkCandidateFetch = fetcher
}

// SetSubtitles wires the WebVTT subtitle converter and the directory under
// which converted sidecars are cached. Nil converter (the
// default) serves no subtitle sidecars. dir is created on first use.
func (h *Handler) SetSubtitles(converter SubtitleConverter, dir string) {
	h.subtitles = converter
	h.subtitleDir = dir
}

// safeSubtitleFingerprint maps a content fingerprint to the filesystem-safe stem
// the subtitle-sidecar cache keys on: the "sha256:" prefix's colon is replaced so
// the fingerprint is a single path element. It is the single source of truth for
// the sidecar naming — both the extract-cache write path and PurgeSubtitles use
// it, so the purge can never drift from the layout.
func safeSubtitleFingerprint(fingerprint string) string {
	return strings.ReplaceAll(fingerprint, ":", "_")
}

// PurgeSubtitlesForFingerprint removes every cached WebVTT subtitle sidecar for a
// content fingerprint — one file per subtitle stream index, all sharing the
// fingerprint stem — through the same keying the write path uses. It is the
// reconcile hook for the Encrypted-Library crash-recovery sweep (ADR-0045
// §reconcile, ENCPRIV-10d): subtitle extraction is fail-closed for an Encrypted
// Library, so any sidecar found for its media's fingerprints is a crash-stranded
// plaintext leak. No configured subtitle dir (the default) is a no-op. Missing
// files are fine (the common case). Hard delete is correct: a leaked plaintext
// caption of an encrypted item is the invariant-#5 at-rest violation and is
// losslessly regenerable from the sealed source, so invariant #6 does not attach.
func (h *Handler) PurgeSubtitlesForFingerprint(fingerprint string) error {
	if h.subtitleDir == "" || fingerprint == "" {
		return nil
	}
	// The match and the removal both run through ONE descriptor on the cache
	// directory. Globbing an absolute pattern and then removing each result names
	// the directory once per match, so a directory re-pointed mid-purge would send
	// the deletes somewhere the caller never inspected — and this purge deletes
	// unconditionally.
	root, err := os.OpenRoot(h.subtitleDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer root.Close()
	if err := verifyRootUnreplaced(root, h.subtitleDir); err != nil {
		return err
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	// Trailing "*" also catches subtitleSidecarPath's/hardenExtractedWebVTT's
	// in-flight ".vtt.staged"/".vtt.tmp" siblings (and any future derived
	// suffix) rather than enumerating suffixes the purge would otherwise go
	// blind to again.
	pattern := safeSubtitleFingerprint(fingerprint) + ".*.vtt*"
	var joined error
	for _, entry := range entries {
		matched, err := filepath.Match(pattern, entry.Name())
		if err != nil {
			return err
		}
		if !matched {
			continue
		}
		if err := root.Remove(entry.Name()); err != nil && !errors.Is(err, os.ErrNotExist) {
			joined = errors.Join(joined, err)
		}
	}
	return joined
}

// SetHotSegmentCache enables a bounded RAM cache for precomputed HLS segment
// bytes while there is active fan-out for the same segment. Playlists stay
// disk-served; Stream Token and Reveal checks still run before cache lookup.
func (h *Handler) SetHotSegmentCache(maxBytes int64) {
	h.hotSegments = newHotSegmentCache(maxBytes)
}

// Assets serves Generated Asset bytes for a signed token URL:
// trickplay manifest and sheets, the preview clip, and Marker thumbnails.
// These are media bytes — Stream Tokens and the Reveal contract apply as-is
// (a restricted item's token requires the session to currently hold reveal),
// and the visible-file lookup re-verifies on every request like HLS.
func (h *Handler) Assets(w http.ResponseWriter, r *http.Request) {
	w = MarkStreamTokenResponseNonStorable(w)
	rest := strings.TrimPrefix(r.URL.Path, "/api/media/assets/")
	token, name, ok := strings.Cut(rest, "/")
	if !ok || token == "" || name == "" {
		http.Error(w, "missing stream token", http.StatusUnauthorized)
		return
	}
	grant, scope, err := h.verifyMediaGrant(r.Context(), token, streamtoken.TargetMediaAssets)
	if err != nil {
		if refuseAccessScheduleEnded(w, err) {
			return
		}
		http.Error(w, "invalid stream token", http.StatusUnauthorized)
		return
	}
	if grant.PlayerPreviewBinding != "" || (grant.GrantID == "" && scope.IsPlayerBound() && !scope.WalkUpEnabled) {
		// Controlled display previews need an explicit live binding. Older
		// standalone URLs lack one and cannot survive release.
		if grant.PlayerPreviewBinding == "" || !scope.IsPlayerBound() {
			http.Error(w, "invalid stream token", http.StatusUnauthorized)
			return
		}
		binding, err := h.store.PlayerPreviewBinding(r.Context(), scope.PlayerProfileID, scope.SessionID, grant.MediaID, scope.PlayerBindingGeneration,
			store.PlayerOriginatorPolicy{CertificationConstraints: h.auth.CertificationConstraints})
		if err != nil || binding != grant.PlayerPreviewBinding {
			http.Error(w, "invalid stream token", http.StatusUnauthorized)
			return
		}
	}
	if h.assets == nil {
		http.Error(w, "unknown asset", http.StatusNotFound)
		return
	}
	media, err := h.mediaResolver(r.Context(), grant.MediaID, scope.PlaybackFilter())
	if err != nil || h.sealed != nil && h.sealed(media.LibraryID) {
		http.Error(w, "unknown asset", http.StatusNotFound)
		return
	}
	library, err := h.mediaLibrary(r.Context(), media.LibraryID, scope.PlaybackFilter())
	if err != nil {
		http.Error(w, "unknown asset", http.StatusNotFound)
		return
	}
	file, err := h.grantFile(r.Context(), grant.MediaID, grant.FileFingerprint, scope.PlaybackFilter())
	if err != nil {
		http.Error(w, "unknown asset", http.StatusNotFound)
		return
	}
	if name == genassets.WaveformName {
		// Audio decisions advertise the waveform before the sweep reaches the
		// file, so the first fetch generates it (CORE-2401).
		h.assets.EnsureWaveform(r.Context(), grant.MediaID, file.ContentFingerprint)
	}
	path, err := h.assets.AssetPath(file.ContentFingerprint, name)
	if err != nil {
		http.Error(w, "unknown asset", http.StatusNotFound)
		return
	}
	contentType := "image/jpeg"
	switch filepath.Ext(name) {
	case ".json":
		contentType = "application/json"
	case ".mp4":
		contentType = "video/mp4"
	}
	// A generated asset's immutable identity is the persisted content
	// fingerprint of the media it derives from plus the asset name — never the
	// asset path. An encrypted asset without a fingerprint fails closed.
	if library.Encrypted && file.ContentFingerprint == "" {
		http.Error(w, "unknown asset", http.StatusNotFound)
		return
	}
	h.serveLibraryFile(w, r, library, path, name, contentType, "unknown asset",
		encryptedClassGeneratedAsset, file.ContentFingerprint+"/"+name, false)
}

// Subtitles serves a signed muxed subtitle resource under
// /api/media/subtitle/<token>/<streamIndex>.<format> (ADR-0010 §5).
// WebVTT uses the existing conversion cache. Styled ASS and its font
// attachments share the same live, file- and track-bound grant.
func (h *Handler) Subtitles(w http.ResponseWriter, r *http.Request) {
	w = MarkStreamTokenResponseNonStorable(w)
	rest := strings.TrimPrefix(r.URL.Path, "/api/media/subtitle/")
	token, name, ok := strings.Cut(rest, "/")
	if !ok || token == "" || name == "" {
		http.Error(w, "missing stream token", http.StatusUnauthorized)
		return
	}
	trackName, resource, hasResource := strings.Cut(name, "/")
	streamIndex, format, ok := parseSidecarName(trackName)
	if !ok || (hasResource && (format != "ass" || resource == "")) {
		http.Error(w, "unknown subtitle", http.StatusNotFound)
		return
	}
	grant, scope, err := h.verifyMediaGrant(r.Context(), token, streamtoken.TargetMediaSubtitle)
	if err != nil {
		// A well-formed, unexpired grant whose session no longer resolves is a
		// playback that ended (ADR-0012 §7 revocation, relock). The track menu
		// keeps the URL for the whole runtime, so 410 tells the player the
		// track is gone for good instead of inviting a retry; a token that never
		// verified at all stays 401. A session refused only by its Profile's
		// access schedule says so instead (CORE-2950).
		if refuseAccessScheduleEnded(w, err) {
			return
		}
		http.Error(w, "stream ended", endedSubtitleStatus(err))
		return
	}
	if grant.SubtitleStreamIndex != 0 && grant.SubtitleStreamIndex-1 != streamIndex {
		http.Error(w, "unknown subtitle", http.StatusNotFound)
		return
	}
	if h.subtitles == nil || h.subtitleDir == "" {
		http.Error(w, "unknown subtitle", http.StatusNotFound)
		return
	}
	media, err := h.mediaResolver(r.Context(), grant.MediaID, scope.PlaybackFilter())
	if err != nil || h.sealed != nil && h.sealed(media.LibraryID) {
		http.Error(w, "media unavailable", http.StatusNotFound)
		return
	}
	file, err := h.grantFile(r.Context(), grant.MediaID, grant.SubtitleFileFingerprint, scope.PlaybackFilter())
	if err != nil {
		http.Error(w, "unknown subtitle", http.StatusNotFound)
		return
	}
	// An Encrypted Library never takes the plaintext sidecar path below: its
	// subtitle is extracted in memory through the shared encrypted-derivative
	// helper and cached as a ciphertext object (ADR-0235). A Sealed Library was
	// refused above.
	library, err := h.mediaLibrary(r.Context(), media.LibraryID, scope.PlaybackFilter())
	if err != nil {
		http.Error(w, "media unavailable", http.StatusNotFound)
		return
	}
	if format == "ass" {
		h.serveStyledSubtitle(w, r, grant, token, library, file, resource)
		return
	}
	if library.Encrypted {
		mediaID, fingerprint := grant.MediaID, file.ContentFingerprint
		h.serveEncryptedSubtitle(w, r, library.ID, file, streamIndex, name, func(ctx context.Context) error {
			if h.sealed != nil && h.sealed(library.ID) {
				return errors.New("library is sealed")
			}
			_, current, err := h.verifyMediaGrant(ctx, token, streamtoken.TargetMediaSubtitle)
			if err != nil {
				return errors.New("subtitle grant no longer verifies")
			}
			return h.subtitleSourceStillVisible(ctx, current, mediaID, library.ID, fingerprint)
		})
		return
	}
	cached, err := h.subtitleSidecarPath(r.Context(), file.ContentFingerprint, file.Path, streamIndex)
	if errors.Is(err, errSubtitlePending) {
		writeSubtitlePending(w)
		return
	}
	if err != nil {
		slog.Error("subtitle convert failed", "error", err.Error())
		http.Error(w, "subtitle unavailable", http.StatusServiceUnavailable)
		return
	}
	// The cache member is re-derived from a descriptor on the subtitle cache
	// directory and bound to its directory entry, so the conversion that just ran
	// and the bytes now served name the same file even if the cache entry was
	// replaced in between.
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	if err := serveRooted(w, r, name, cached, time.Time{}); err != nil {
		http.Error(w, "unknown subtitle", rootScopeStatus(err))
		return
	}
}

// subtitleSourceStillVisible re-resolves a subtitle's Media and
// source file under the session's current scope. The grant verifying is not
// enough: it checks identity and Reveal, while a removed Library grant or a
// tightened certification ceiling only shows in the refreshed playback filter.
func (h *Handler) subtitleSourceStillVisible(ctx context.Context, scope auth.Scope, mediaID store.MediaID, libraryID store.LibraryID, fingerprint string) error {
	filter := scope.PlaybackFilter()
	media, err := h.mediaResolver(ctx, mediaID, filter)
	if err != nil || media.LibraryID != libraryID {
		return errors.New("media is no longer visible")
	}
	files, err := h.store.MediaFilesForMedia(ctx, mediaID, filter)
	if err != nil {
		return errors.New("media files are unavailable")
	}
	for _, candidate := range files {
		if candidate.ContentFingerprint == fingerprint {
			return nil
		}
	}
	return errors.New("subtitle source is no longer visible")
}

// subtitleSidecarPath returns the cached WebVTT member for a (fingerprint,
// streamIndex), converting it on first request. The cache key embeds the
// content fingerprint, so two files that share content share the conversion
// and a re-scanned file with new content gets a fresh sidecar.
//
// It returns a rootedPath rather than a flattened path so the serve step reads
// the cache member through a descriptor on subtitleDir instead of re-walking the
// name: the directory this function published into and the directory the bytes
// come out of are then provably the same one.
//
// The extraction lands on a staging path and is hardened into place, so the
// cache file only ever exists in its sanitised form: nothing under subtitleDir
// is servable until it has passed the ingest boundary, including for the
// lock-free cache-hit above.
//
// Requests for one file share a single extraction that converts every text
// track of that file in one pass; requests for other files never wait on it
// (CORE-2315). A request waits a bounded time and then gets errSubtitlePending
// while the extraction finishes detached from it.
//
// subtitleConvertTimeout bounds one muxed-subtitle conversion once it is
// detached from the request that started it.
const subtitleConvertTimeout = 15 * time.Minute

func (h *Handler) subtitleSidecarPath(ctx context.Context, fingerprint, srcPath string, streamIndex int) (rootedPath, error) {
	if fingerprint == "" {
		return rootedPath{}, errors.New("media file has no content fingerprint")
	}
	if err := os.MkdirAll(h.subtitleDir, 0o700); err != nil {
		return rootedPath{}, err
	}
	member, err := newRootedPath(h.subtitleDir, fmt.Sprintf("%s.%d.vtt", safeSubtitleFingerprint(fingerprint), streamIndex))
	if err != nil {
		return rootedPath{}, err
	}
	if rootedRegularFileExists(member) {
		return member, nil
	}
	return h.awaitSubtitleMember(ctx, fingerprint, srcPath, streamIndex, member)
}

// endedSubtitleStatus maps a failed subtitle grant verification to its status:
// 410 when the token itself authenticated (signature, expiry, target) but its
// session no longer resolved to a scope, 401 for every other failure. It reads
// only the verification's own result: a second session lookup could see the
// access schedule close in between and tell a grant refused on its own
// bindings that session's schedule state (CORE-2950).
func endedSubtitleStatus(verifyErr error) int {
	var unresolved sessionUnresolvedError
	if errors.As(verifyErr, &unresolved) {
		return http.StatusGone
	}
	return http.StatusUnauthorized
}

// rootedRegularFileExists reports whether a rooted member currently resolves to
// a regular file through a descriptor on its root. It replaces a bare os.Stat
// cache probe: a stat that follows a symlink would report a cache HIT for an
// entry whose bytes live outside the cache directory entirely.
func rootedRegularFileExists(p rootedPath) bool {
	_, err := statRooted(p)
	return err == nil
}

// hardenExtractedWebVTT runs a freshly extracted muxed subtitle through the
// shared ingest boundary and publishes the result at dst with an atomic rename.
//
// A muxed track is not safer than an external sidecar. ffmpeg's `-c:s webvtt`
// re-emits the source's inline markup verbatim, so an ASS- or SRT-sourced muxed
// stream carries the same cue-injection surface into every renderer's DOM
// (ADR-0194 §7 makes the hardening pipeline blocking for any ingest path that
// ships). The pass is paid once, at cache-write time, rather than on every
// request — and a file that cannot be hardened is never published, so the
// failure is not cached and the next request retries the conversion.
//
// The publish is root-scoped: the sanitised bytes are written to a temp member
// and renamed onto the cache name through ONE descriptor held on the cache
// directory, so the write and the rename land in the directory that was checked
// rather than in whatever the name resolves to at each step. O_EXCL is what makes
// the final component fail closed — openat refuses an existing entry, symlink
// included, so a planted link is never written through.
func hardenExtractedWebVTT(cacheDir, staged string, dst rootedPath) error {
	raw, err := readGuardedSidecar(rootedFile(staged), string(subtitleingest.FormatVTT))
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(cacheDir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := verifyRootUnreplaced(root, cacheDir); err != nil {
		return err
	}
	tmp := dst.rel + ".tmp"
	if err := root.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.WriteString(subtitleingest.SanitizeWebVTT(string(raw))); err != nil {
		_ = file.Close()
		_ = root.Remove(tmp)
		return err
	}
	if err := file.Close(); err != nil {
		_ = root.Remove(tmp)
		return err
	}
	if err := verifyRootUnreplaced(root, cacheDir); err != nil {
		_ = root.Remove(tmp)
		return err
	}
	if err := root.Rename(tmp, dst.rel); err != nil {
		_ = root.Remove(tmp)
		return err
	}
	return nil
}

// parseSidecarName parses a "<index>.<ext>" sidecar request name into its
// 0-based sidecar index and requested extension. Two extensions are accepted:
// ".vtt" (the flattened WebVTT projection, the universal default) and ".ass"
// (the raw-ASS passthrough for a declared-`ass` libass profile, ADR-0194 §1 /
// SUBSYS-5). The index must be a non-negative integer.
func parseSidecarName(name string) (index int, ext string, ok bool) {
	for _, candidate := range []string{"vtt", "ass"} {
		if base, cut := strings.CutSuffix(name, "."+candidate); cut && base != "" {
			if i, err := strconv.Atoi(base); err == nil && i >= 0 {
				return i, candidate, true
			}
			return 0, "", false
		}
	}
	return 0, "", false
}

// parseSidecarTrackName parses a sidecar request name: "<key>.<ext>" with the
// path-derived playback.SidecarKey (key set, index -1), or the legacy
// "<index>.<ext>" positional form (key empty).
func parseSidecarTrackName(name string) (index int, key, ext string, ok bool) {
	if i, e, ok := parseSidecarName(name); ok {
		return i, "", e, true
	}
	for _, candidate := range []string{"vtt", "ass"} {
		if base, cut := strings.CutSuffix(name, "."+candidate); cut && playback.IsSidecarKey(base) {
			return -1, base, candidate, true
		}
	}
	return 0, "", "", false
}

// sidecarIndexByKey returns the position of the sidecar whose SidecarKey is key,
// or -1.
func sidecarIndexByKey(captions []store.MediaFileSidecarCaption, key string) int {
	for i, c := range captions {
		if playback.SidecarKey(c.RelPath) == key {
			return i
		}
	}
	return -1
}

// Sidecars serves a sidecar caption track as WebVTT for a signed token URL.
// The path is /api/media/sidecar/<token>/<key>.vtt
// where key is the sidecar's path-derived playback.SidecarKey, stable when other
// sidecars are recorded (a legacy 0-based position in the media file's recorded
// sidecar list, ordered by relative path, still resolves). Unlike Subtitles — which
// extracts a MUXED stream by ffprobe index — this serves an external .srt/.vtt
// file discovered next to the media file. The bytes join Reveal exactly like
// the muxed subtitle: the token is re-verified against the live session scope
// on every fetch, so a relock or device revocation stops serving the sidecar.
//
// Security (HARD CONSTRAINT): the served file is the recorded sidecar resolved
// against the media file's own directory and re-confined to that directory at
// serve time (sidecarFilePath) — a sidecar is never served outside the library
// root, and the stored rel_path can never traverse out (it is a sibling base
// name recorded by scan, and the join is guarded here regardless).
func (h *Handler) Sidecars(w http.ResponseWriter, r *http.Request) {
	w = MarkStreamTokenResponseNonStorable(w)
	rest := strings.TrimPrefix(r.URL.Path, "/api/media/sidecar/")
	token, name, ok := strings.Cut(rest, "/")
	if !ok || token == "" || name == "" {
		http.Error(w, "missing stream token", http.StatusUnauthorized)
		return
	}
	// "<index>.ass/fonts[/<n>]" is the selected media file's font manifest and
	// attachments for a raw-ASS sidecar (CORE-2907).
	trackName, resource, hasResource := strings.Cut(name, "/")
	index, key, ext, ok := parseSidecarTrackName(trackName)
	if !ok || hasResource && (ext != "ass" || resource == "") {
		http.Error(w, "unknown subtitle", http.StatusNotFound)
		return
	}
	grant, scope, err := h.verifyMediaGrant(r.Context(), token, streamtoken.TargetMediaSidecar)
	if err != nil {
		if refuseAccessScheduleEnded(w, err) {
			return
		}
		http.Error(w, "invalid stream token", http.StatusUnauthorized)
		return
	}
	if ext == "ass" && !grant.SidecarRawASS {
		http.Error(w, "unknown subtitle", http.StatusNotFound)
		return
	}
	if h.sealedMedia(r, grant.MediaID, scope) {
		http.Error(w, "media unavailable", http.StatusNotFound)
		return
	}
	file, err := h.grantFile(r.Context(), grant.MediaID, grant.FileFingerprint, scope.PlaybackFilter())
	if err != nil {
		http.Error(w, "unknown subtitle", http.StatusNotFound)
		return
	}
	captions, err := h.store.MediaFileSidecarCaptions(r.Context(), grant.MediaID, file.ContentFingerprint)
	if err != nil {
		http.Error(w, "subtitle unavailable", http.StatusInternalServerError)
		return
	}
	if key != "" {
		index = sidecarIndexByKey(captions, key)
	}
	if index < 0 || index >= len(captions) {
		http.Error(w, "unknown subtitle", http.StatusNotFound)
		return
	}
	caption := captions[index]
	if hasResource {
		if caption.Format != "ass" && caption.Format != "ssa" {
			http.Error(w, "unknown subtitle", http.StatusNotFound)
			return
		}
		h.serveSidecarFont(w, r, grant, scope, token, file, resource)
		return
	}
	if caption.Managed() {
		h.serveManagedSidecar(w, r, name, ext, scope, file, caption)
		return
	}
	path, ok := sidecarFilePath(file.Path, caption.RelPath)
	if !ok {
		// A rel_path that does not re-confine to the media file's directory is
		// served as a 404, indistinguishable from a missing sidecar — the path
		// escape never reaches the filesystem.
		http.Error(w, "unknown subtitle", http.StatusNotFound)
		return
	}
	// An interactive sidecar carries a plugin-defined payload
	// outside the subtitle vocabulary entirely, so it takes neither the WebVTT
	// transform nor the subtitle boundary. It streams straight off the open file:
	// nothing is buffered, so its size needs no ceiling of its own.
	if caption.Kind == store.SidecarKindInteractive {
		serveRawSidecarFile(w, r, name, path)
		return
	}
	// A bitmap subtitle sidecar (ADR-0194 §5 Tier 2: PGS .sup, VobSub .idx/.sub)
	// is served as RAW bytes — it is not text, and running it through the WebVTT
	// transform would corrupt its body. It reaches the native libmpv / burn-in
	// ladder, not the WebVTT rung. Raw delivery is not unchecked delivery: the
	// bytes pass the ingest boundary, which is where MaxBitmapBytes is enforced.
	// A text caption sidecar is read as WebVTT below (vtt verbatim, srt/ass
	// converted in-process).
	if isBitmapSubtitleFormat(caption.Format) {
		raw, err := readGuardedSidecar(path, caption.Format)
		if err != nil {
			writeSidecarReadError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(raw))
		return
	}
	// Raw-ASS passthrough: a ".ass" request for an
	// ass/ssa caption serves the authored bytes BYTE-IDENTICALLY, so a libass
	// engine renders the original styling. The URL is minted with the .ass
	// extension only for a declared-`ass` profile (captionTracksInfo); every
	// other client's URL ends in .vtt and takes the flattening path below. The
	// bytes still pass the ingest-hardening boundary (size + override-tag scope)
	// before serve — passthrough is byte-identical, not unchecked.
	if ext == "ass" {
		if caption.Format != "ass" && caption.Format != "ssa" {
			http.Error(w, "unknown subtitle", http.StatusNotFound)
			return
		}
		raw, err := readGuardedSidecar(path, caption.Format)
		if err != nil {
			writeSidecarReadError(w, err)
			return
		}
		// A persisted offset cannot be applied server-side here without rewriting
		// authored timestamps and violating this route's byte-identity contract.
		// ADR-0194 §4 assigns live offset for raw ASS to the libass engine's
		// sub-delay path; the server-applied shift below is for WebVTT projections.
		w.Header().Set("Content-Type", "text/x-ssa")
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(raw))
		return
	}
	body, fingerprint, err := readSidecarAsWebVTT(path, caption.Format)
	if err != nil {
		writeSidecarReadError(w, err)
		return
	}
	// Apply the viewer's persisted offset nudge server-side:
	// re-issuing the VTT with shifted cue timings carries the correction to every
	// client, including a cast receiver with no sub-delay control of its own.
	body = h.applySubtitleOffset(r.Context(), scope.ProfileID, fingerprint, body)
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	http.ServeContent(w, r, name, time.Time{}, strings.NewReader(body))
}

// serveManagedSidecar serves a managed sidecar (CORE-3103) from its Library's
// managed store: always a text caption, so only the WebVTT projection applies
// and the raw-ASS, bitmap and interactive rungs never do. An Encrypted
// Library's member is decrypted in memory and never touches the disk in
// plaintext.
func (h *Handler) serveManagedSidecar(w http.ResponseWriter, r *http.Request, name, ext string, scope auth.Scope, file store.MediaFile, caption store.MediaFileSidecarCaption) {
	if ext != "vtt" || caption.Kind == store.SidecarKindInteractive || isBitmapSubtitleFormat(caption.Format) {
		http.Error(w, "unknown subtitle", http.StatusNotFound)
		return
	}
	raw, fingerprint, err := h.readFingerprintedCaption(r.Context(), file, caption, scope.PlaybackFilter())
	if err != nil {
		writeSidecarReadError(w, err)
		return
	}
	body, err := guardedSidecarAsWebVTT(raw, caption.Format)
	clear(raw)
	if err != nil {
		writeSidecarReadError(w, err)
		return
	}
	body = h.applySubtitleOffset(r.Context(), scope.ProfileID, fingerprint, body)
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	http.ServeContent(w, r, name, time.Time{}, strings.NewReader(body))
}

// applySubtitleOffset shifts a served WebVTT by the Profile's persisted nudge for
// this track fingerprint. It fails OPEN: an unreadable nudge serves
// the unshifted subtitle rather than failing playback, because a missing shift is
// a minor sync annoyance while a refused sidecar is a broken track.
func (h *Handler) applySubtitleOffset(ctx context.Context, profileID store.ProfileID, fingerprint, body string) string {
	if fingerprint == "" || profileID == "" {
		return body
	}
	offsetMS, err := h.store.SubtitleOffset(ctx, profileID, fingerprint)
	if err != nil || offsetMS == 0 {
		return body
	}
	return subtitleingest.ShiftWebVTT(body, offsetMS)
}

// sidecarFilePath binds a recorded sidecar rel_path to the media file's own
// directory as the containment root (the path-escape guard, HARD CONSTRAINT). It
// returns the (root, member) pair and true only when the member name is a
// non-escaping relative name; a rel_path that climbs out ("..") or is absolute
// returns false, so the byte route 404s without touching the filesystem.
//
// It deliberately does NOT resolve the name to an absolute path. The previous
// form checked containment with EvalSymlinks and then handed the RESOLVED string
// to os.Open — two independent walks of the same name, with the whole gap between
// them available for swapping any component. Returning the root instead means the
// only walk that ever happens is openRooted's, from a held descriptor, with the
// final component bound to the entry it checked.
func sidecarFilePath(mediaPath, relPath string) (rootedPath, bool) {
	dir := filepath.Dir(mediaPath)
	if dir == "" || dir == "." {
		return rootedPath{}, false
	}
	member, err := newRootedPath(dir, relPath)
	if err != nil {
		return rootedPath{}, false
	}
	return member, true
}

// readGuardedSidecar reads a sidecar caption file into memory bounded by its
// format's byte ceiling. The length is taken from the DIRECTORY ENTRY and
// checked before the allocation, and the read is capped at that same length, so
// an oversize file is refused without ever becoming resident. That is the
// difference between a size cap and a memory bound: a 4 GiB file carrying a
// ".srt" extension is rejected from its stat, not after 4 GiB has been allocated
// and the 8 MiB cap is finally consulted. The resident bytes then take the
// content half of the boundary — format whitelist, re-checked size, and the
// crafted-ASS scope limits.
func readGuardedSidecar(p rootedPath, format string) ([]byte, error) {
	f, info, err := openRooted(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := subtitleingest.CheckSize(format, info.Size()); err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, info.Size()))
	if err != nil {
		return nil, err
	}
	if err := subtitleingest.Guard(format, raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// readFingerprintedSidecar reads a sidecar through the ingest-hardening boundary
// and returns its raw bytes alongside their track fingerprint (ADR-0194 §4 /
// SUBSYS-12). It is the SINGLE derivation of that key: the serve path
// (readSidecarAsWebVTT) and the nudge write path (SetSubtitleOffset) both go
// through it, so a stored offset can never be keyed on a hash the serve path
// would not compute for the same track.
func readFingerprintedSidecar(p rootedPath, format string) (raw []byte, fingerprint string, err error) {
	raw, err = readGuardedSidecar(p, format)
	if err != nil {
		return nil, "", err
	}
	fingerprint, err = store.SubtitleTrackFingerprint(bytes.NewReader(raw))
	if err != nil {
		return nil, "", err
	}
	return raw, fingerprint, nil
}

// readFingerprintedCaption is readFingerprintedSidecar for any recorded caption:
// a managed sidecar (CORE-3103) is read from its Library's managed store, any
// other from beside the media file. Both take the same ingest boundary and the
// same fingerprint, so a nudge keys the same way wherever the bytes live.
func (h *Handler) readFingerprintedCaption(ctx context.Context, file store.MediaFile, caption store.MediaFileSidecarCaption, filter store.LibraryFilter) ([]byte, string, error) {
	name, managed := store.ManagedSidecarName(caption.RelPath)
	if !caption.Managed() {
		if managed {
			return nil, "", errRootScope
		}
		path, ok := sidecarFilePath(file.Path, caption.RelPath)
		if !ok {
			return nil, "", errRootScope
		}
		return readFingerprintedSidecar(path, caption.Format)
	}
	if !managed {
		return nil, "", errRootScope
	}
	library, err := h.mediaLibrary(ctx, caption.ManagedLibraryID, filter)
	if err != nil {
		return nil, "", os.ErrNotExist
	}
	raw, err := h.readManagedSubtitle(library.ID, library.Encrypted, name, caption.Format)
	if err != nil {
		return nil, "", err
	}
	fingerprint, err := store.SubtitleTrackFingerprint(bytes.NewReader(raw))
	if err != nil {
		clear(raw)
		return nil, "", err
	}
	return raw, fingerprint, nil
}

// serveRawSidecarFile streams a sidecar's bytes straight off the open file. It
// never buffers the payload, so a large file costs no server memory and range
// requests are served from disk.
func serveRawSidecarFile(w http.ResponseWriter, r *http.Request, name string, p rootedPath) {
	w.Header().Set("Content-Type", "application/octet-stream")
	if err := serveRooted(w, r, name, p, time.Time{}); err != nil {
		writeSidecarReadError(w, err)
	}
}

// writeSidecarReadError maps a sidecar read failure onto its HTTP status: a
// missing file is indistinguishable from an unknown track (404), while a
// boundary rejection or I/O fault is an explicit refusal to serve (503).
func writeSidecarReadError(w http.ResponseWriter, err error) {
	// A root-scoped refusal joins the missing-file arm on purpose: a rel_path
	// pointing at a symlink, an escaped member, or a replaced directory must look
	// exactly like a sidecar that was never recorded.
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, errRootScope) {
		http.Error(w, "unknown subtitle", http.StatusNotFound)
		return
	}
	http.Error(w, "subtitle unavailable", http.StatusServiceUnavailable)
}

// readSidecarAsWebVTT reads a sidecar caption file and returns its WebVTT bytes.
// A "vtt" sidecar is already WebVTT and returned verbatim; an "srt" sidecar is
// converted in-process: SubRip and WebVTT share cue structure, so the lossless
// transform is a "WEBVTT" header plus the comma→dot decimal separator in cue
// timestamps. This keeps the sidecar path free of an ffmpeg dependency (the
// muxed-stream path still uses ffmpeg, where stream demuxing is unavoidable).
//
// Every served sidecar passes the shared ingest-hardening boundary (ADR-0194
// §7): the raw bytes are format+size guarded before the in-process parse, and
// the resulting WebVTT is markup-sanitised before it can reach the browser DOM.
// The boundary fails CLOSED — an oversize or unwhitelisted sidecar returns an
// error rather than bytes.
// It also returns the track's FINGERPRINT — the content hash of the raw sidecar
// bytes — which keys the viewer's persisted offset
// nudge. Hashing the source bytes (not the projection) is what makes the key
// survive a rename or remux and change only under a real content/timing edit.
func readSidecarAsWebVTT(p rootedPath, format string) (body string, fingerprint string, err error) {
	raw, fingerprint, err := readFingerprintedSidecar(p, format)
	if err != nil {
		return "", "", err
	}
	body, err = guardedSidecarAsWebVTT(raw, format)
	return body, fingerprint, err
}

// guardedSidecarAsWebVTT projects sidecar bytes that already passed the ingest
// boundary into sanitised WebVTT.
func guardedSidecarAsWebVTT(raw []byte, format string) (string, error) {
	// Legacy sidecars are routinely CP1252/Latin-1; normalise to UTF-8 before
	// the WebVTT transform so accented text does not render as mojibake.
	//
	text := subtitleingest.DecodeText(raw)
	vtt, err := sidecarTextToWebVTT(text, format)
	if err != nil {
		return "", err
	}
	return subtitleingest.SanitizeWebVTT(vtt), nil
}

// sidecarTextToWebVTT projects a decoded text sidecar into WebVTT by format:
// a .vtt is already WebVTT, an .srt takes the lossless comma→dot
// transform, and an .ass/.ssa is flattened (styling dropped for non-libass
// clients; libass engines take the raw-passthrough route instead). A bitmap
// format never reaches here — the byte route serves it raw.
//
// There is deliberately no branch for the empty format, even though the column
// carries DEFAULT ”. Scan is the only writer of a caption row and always
// records a non-empty format from the closed extension vocabulary, and the
// INSERT has named the column since the table was created, so the default can
// never be taken. An empty format would in any case be rejected by the ingest
// boundary one step earlier — Guard fails closed on it — so a branch here could
// not run.
func sidecarTextToWebVTT(text, format string) (string, error) {
	switch format {
	case "vtt":
		return text, nil
	case "ass", "ssa":
		return subtitleingest.FlattenASS(text), nil
	case "srt":
		return srtToWebVTT(text), nil
	default:
		return "", fmt.Errorf("mediahttp: no WebVTT projection for sidecar format %q", format)
	}
}

// isBitmapSubtitleFormat reports whether a sidecar caption format is a bitmap
// subtitle (ADR-0194 §5 Tier 2) delivered as raw bytes to the native/burn-in
// ladder rather than flattened to WebVTT.
func isBitmapSubtitleFormat(format string) bool {
	switch format {
	case "sup", "idx", "sub":
		return true
	default:
		return false
	}
}

// srtToWebVTT converts SubRip cue text to WebVTT. WebVTT timestamps use a dot
// decimal separator where SubRip uses a comma, and are stricter than the files
// found in the wild: hours of at least two digits, two-digit minutes and
// seconds, exactly three fractional digits. Each timing line is therefore
// rewritten field by field rather than by a comma swap; a line that is not a
// timing line (cue numbering, cue text, even text containing an arrow) is
// copied untouched. A leading BOM is stripped so the header is the first bytes.
func srtToWebVTT(srt string) string {
	srt = strings.TrimPrefix(srt, "\ufeff")
	var b strings.Builder
	b.Grow(len(srt) + len("WEBVTT\n\n") + 1)
	b.WriteString("WEBVTT\n\n")
	timed := false
	for line, ending := range subtitleingest.TextLines(srt) {
		if strings.TrimSpace(line) == "" {
			line = ""
			timed = false
		} else if !timed {
			if m := srtTimingLine.FindStringSubmatch(line); m != nil {
				line = m[1] + webVTTStamp(m[2], m[3], m[4], m[5]) + m[6] + webVTTStamp(m[7], m[8], m[9], m[10]) + m[11]
				timed = true
			}
		}
		b.WriteString(line)
		b.WriteString(ending)
	}
	b.WriteByte('\n')
	return b.String()
}

// srtTimingLine matches "h:mm:ss,mmm --> h:mm:ss,mmm" with one to two digits
// per clock field (three or more for hours) and a one to nine digit fraction,
// keeping the surrounding text (indent, arrow spacing and trailing
// coordinates) in the capture groups.
var srtTimingLine = regexp.MustCompile(`^(\s*)(\d{1,9}):(\d{1,2}):(\d{1,2})[,.](\d{1,9})(\s*-->\s*)(\d{1,9}):(\d{1,2}):(\d{1,2})[,.](\d{1,9})(.*)$`)

// webVTTStamp renders one timestamp in the WebVTT form. The fraction is read as
// decimal digits after the point, so "5" is half a second, as WebVTT itself
// reads it, and digits past the millisecond are truncated.
func webVTTStamp(h, m, s, frac string) string {
	if len(h) < 2 {
		h = "0" + h
	}
	if len(m) < 2 {
		m = "0" + m
	}
	if len(s) < 2 {
		s = "0" + s
	}
	frac = (frac + "000")[:3]
	return h + ":" + m + ":" + s + "." + frac
}

// HLS serves transcode playlist and segment bytes for a signed token URL.
// Segment URLs inside the playlist are relative, so every fetch stays under
// the same token path and re-verifies the live session scope (revocation or
// relock stops the stream mid-segment, ADR-0010).
func (h *Handler) HLS(w http.ResponseWriter, r *http.Request) {
	w = MarkStreamTokenResponseNonStorable(w)
	rest := strings.TrimPrefix(r.URL.Path, "/api/media/hls/")
	token, name, ok := strings.Cut(rest, "/")
	if !ok || token == "" || name == "" {
		http.Error(w, "missing stream token", http.StatusUnauthorized)
		return
	}
	if h.tokens == nil {
		http.Error(w, "invalid stream token", http.StatusUnauthorized)
		return
	}
	authenticated, err := h.tokens.Authenticate(token, streamtoken.TargetMediaHLS)
	if err != nil {
		http.Error(w, "invalid stream token", http.StatusUnauthorized)
		return
	}
	requestCtx := r.Context()
	signed := authenticated.Grant()
	var binding *playback.LiveBinding
	if signed.PlaybackRenditionID == "" {
		if h.hls == nil {
			http.Error(w, "stream unavailable", http.StatusServiceUnavailable)
			return
		}
		binding, err = h.hls.BindLive(playback.SessionKey{
			SessionID: signed.SessionID, MediaID: signed.MediaID, ProfileCapability: signed.ProfileCapability,
		})
		if err != nil {
			http.Error(w, "stream ended", http.StatusGone)
			return
		}
		binding.SetDevice(signed.DeviceID)
		defer binding.Release()
		ctx, cancel := binding.Context(r.Context())
		defer cancel()
		r = r.WithContext(ctx)
	}
	ended := func() bool {
		if binding != nil && binding.Check() != nil {
			http.Error(w, "stream ended", http.StatusGone)
			return true
		}
		return false
	}
	grant, scope, err := h.verifyAuthenticatedMediaGrant(r.Context(), authenticated)
	if ended() {
		return
	}
	if err != nil {
		if refuseAccessScheduleEnded(w, err) {
			return
		}
		http.Error(w, "invalid stream token", http.StatusUnauthorized)
		return
	}
	r, guestDone := h.guardGuestResponse(w, r, scope, grant.MediaID)
	defer guestDone()
	media, err := h.store.Media(r.Context(), grant.MediaID, scope.PlaybackFilter())
	if ended() {
		return
	}
	if err != nil {
		http.Error(w, "media unavailable", http.StatusNotFound)
		return
	}
	if h.sealed != nil && h.sealed(media.LibraryID) {
		http.Error(w, "media unavailable", http.StatusNotFound)
		return
	}
	library, err := h.mediaLibrary(r.Context(), media.LibraryID, scope.PlaybackFilter())
	if ended() {
		return
	}
	if err != nil {
		http.Error(w, "media unavailable", http.StatusNotFound)
		return
	}
	if grant.PlaybackRenditionID != "" {
		h.servePrecomputedHLS(w, r, grant, scope, library, name)
		return
	}
	loadProfile := h.store.Profile
	if scope.GuestLinkID != "" {
		loadProfile = func(_ context.Context, id store.ProfileID) (store.Profile, error) {
			return store.GuestPlaybackProfile(id), nil
		}
	}
	if err := binding.Attach(media.LibraryID, scope.ProfileID, loadProfile); err != nil {
		http.Error(w, "stream ended", http.StatusGone)
		return
	}
	binding.SetDevice(scope.DeviceID)
	file, err := h.grantFile(r.Context(), grant.MediaID, grant.FileFingerprint, scope.PlaybackFilter())
	if ended() {
		return
	}
	if err != nil || strings.HasPrefix(file.Path, "origin://") {
		http.Error(w, "media unavailable", http.StatusNotFound)
		return
	}
	// An Encrypted Library's live session reads the source decrypted through
	// a loopback endpoint and keeps only encrypted files (ADR-0236).
	var secure *playback.EncryptedSource
	if library.Encrypted {
		release, err := binding.HoldSource(r.Context())
		if err != nil {
			writeLiveHLSError(w, r, err)
			return
		}
		secure, ok = h.encryptedLiveSource(library, file, binding.Check)
		release()
		if ended() {
			return
		}
		if !ok {
			http.Error(w, "stream unavailable", http.StatusNotFound)
			return
		}
	}
	streams, err := h.store.MediaFileStreams(r.Context(), file.ContentFingerprint)
	if ended() {
		return
	}
	if err != nil {
		http.Error(w, "media unavailable", http.StatusNotFound)
		return
	}
	// The audio-only-transcode verdict (ADR-0010 §5: video copied, only audio
	// transcoded) rides the signed grant, captured at mint where the capability
	// decision runs. The grant is authoritative because the master.m3u8 URL is
	// shared with the standard transcode: a pure-HLS player that fetches the
	// master before any audio-copy/* artifact must still seed the single
	// audio-copy rung, which the requested rung name alone cannot decide. The
	// rung-name signal stays a secondary check so a per-rung fetch under an
	// older token (minted without the flag) still seeds correctly.
	audioCopy := grant.AudioCopy || playback.IsAudioCopyArtifact(name)
	// The capacity-degrade verdict (ADR-0010 §6 "drop to this quality"; PANEL-16)
	// rides the signed grant, decided at mint where party membership + admission
	// are known. The byte layer holds only the grant, so a degraded session is
	// created capped to the lowest rung and admitted over the transcode cap.
	degraded := grant.Degraded
	// Cross-Profile preemption authority is server-decided and signed. The
	// optional client hint may lower a foreground grant, but cannot raise a
	// normal grant into an eviction-capable rank.
	priority := foregroundPriority(grant, r)
	if scope.GuestLinkID != "" {
		priority = playback.PriorityGuest
	}
	burnSubtitleIndex := grant.BurnSubtitleIndex - 1
	var audioStreamIndex *int
	if grant.AudioStreamIndex > 0 {
		index := grant.AudioStreamIndex - 1
		audioStreamIndex = &index
	}
	audioProfile := playback.HLSAudioProfileFromGrant(grant)
	caps := playback.LadderCapsFromGrant(grant)
	// A live composed-picture session (no precomputed composed rendition was
	// Ready at mint) is likewise decided at mint and carried by the grant.
	shape := playback.StreamShapeFromGrant(grant, media)
	shape.AudioSource = playback.AudioSourceStream(streams, audioStreamIndex)
	shape.BurnSubtitleText = playback.BurnSubtitleIsText(streams, burnSubtitleIndex)
	shape.LibraryID = media.LibraryID
	shape.Encrypted = secure
	// The catalog runtime describes the primary file. Other files need their
	// own runtime for live playlist geometry (CORE-2314).
	factsFingerprint, _, err := h.store.MediaFactsFingerprint(r.Context(), media.ID)
	if ended() {
		return
	}
	if err != nil {
		http.Error(w, "media unavailable", http.StatusNotFound)
		return
	}
	primary := file.PartOrdinal == 0 && file.ContentFingerprint == factsFingerprint
	durationSeconds := 0
	if primary {
		durationSeconds = media.DurationSeconds
	}
	if durationSeconds <= 0 && secure == nil {
		persist := false
		if primary {
			multipart, err := h.store.MediaVersionHasAdditionalParts(r.Context(), media.ID, file.VersionLabel)
			persist = err == nil && !multipart
		}
		durationSeconds = binding.ProbedDurationSeconds(r.Context(), file.ContentFingerprint, file.Path, persist)
	}
	r = r.WithContext(requestCtx)
	artifact, err := binding.ArtifactShaped(requestCtx, file.Path, durationSeconds, media.VideoWidth, media.VideoHeight, audioCopy, degraded, caps, playback.VideoSignalFromStreams(streams), burnSubtitleIndex, audioProfile, audioStreamIndex, shape, priority, name)
	if err != nil {
		writeLiveHLSError(w, r, err)
		return
	}
	defer artifact.Release()
	// Re-bind the response context to the resolved session's cutoff now that
	// ArtifactShaped has selected the final session instance.
	servedCtx, cancelServed := binding.Context(requestCtx)
	defer cancelServed()
	r = r.WithContext(servedCtx)
	if strings.HasSuffix(name, ".m3u8") {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	} else {
		w.Header().Set("Content-Type", "video/mp4")
	}
	if secure != nil {
		serveLiveArtifact(w, r, name, func() (liveArtifactFile, error) { return artifact.OpenEncrypted() })
		return
	}
	f, info, err := artifact.OpenPlain()
	if err != nil {
		writeLiveHLSError(w, r, err)
		return
	}
	defer f.Close()
	if ended() {
		return
	}
	cutoff := artifact.Cutoff()
	defer interruptResponseWritesOnContextOrCutoff(r.Context(), cutoff, w)()
	http.ServeContent(w, r, name, info.ModTime(), livePlainReadSeeker{
		ctx:        r.Context(),
		cutoff:     cutoff,
		ReadSeeker: f,
	})
}

func (h *Handler) servePrecomputedHLS(w http.ResponseWriter, r *http.Request, grant streamtoken.Grant, scope auth.Scope, library store.Library, name string) {
	rendition, err := h.store.PlaybackRendition(r.Context(), grant.PlaybackRenditionID, scope.PlaybackFilter())
	if err != nil || rendition.MediaID != grant.MediaID || rendition.Status != store.PlaybackRenditionReady {
		http.Error(w, "stream unavailable", http.StatusNotFound)
		return
	}
	// The rendition must still be cut from the file the grant negotiated, as
	// the live path requires (CORE-0747): a rendition of another Version of
	// this Media, or of a file that is no longer live, is refused.
	file, err := h.grantFile(r.Context(), grant.MediaID, grant.FileFingerprint, scope.PlaybackFilter())
	if err != nil || file.ContentFingerprint == "" || rendition.ContentFingerprint != file.ContentFingerprint {
		http.Error(w, "stream unavailable", http.StatusNotFound)
		return
	}
	member, ok := precomputedHLSPath(rendition.Path, name)
	if !ok {
		http.Error(w, "stream unavailable", http.StatusNotFound)
		return
	}
	info, err := statRooted(member)
	if err != nil {
		http.Error(w, "stream unavailable", http.StatusNotFound)
		return
	}
	h.recordRenditionUseDebounced(r.Context(), rendition.ID)
	if strings.HasSuffix(name, ".m3u8") {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	} else {
		w.Header().Set("Content-Type", "video/mp4")
	}
	if library.Encrypted {
		// The rendition file's immutable identity is the persisted rendition row
		// id plus the member name within it — never the file path.
		h.serveLibraryFile(w, r, library, member.String(), filepath.Base(member.rel), w.Header().Get("Content-Type"), "stream unavailable",
			encryptedClassGeneratedAsset, playback.PrecomputeMemberObjectID(rendition.ID, name), false)
		return
	}
	if h.hotSegments != nil && !strings.HasSuffix(name, ".m3u8") {
		h.servePrecomputedHotSegment(w, r, member, rendition.ID, name, info.ModTime())
		return
	}
	if err := serveRooted(w, r, filepath.Base(member.rel), member, info.ModTime()); err != nil {
		http.Error(w, "stream unavailable", rootScopeStatus(err))
		return
	}
}

const (
	renditionUseDebounce = time.Minute
	renditionUseMaxKeys  = 4096
)

func (h *Handler) recordRenditionUseDebounced(ctx context.Context, id store.PlaybackRenditionID) {
	now := time.Now().UTC()
	h.renditionUseMu.Lock()
	if h.renditionUseAt == nil || len(h.renditionUseAt) >= renditionUseMaxKeys {
		h.renditionUseAt = make(map[store.PlaybackRenditionID]time.Time)
	}
	if last, ok := h.renditionUseAt[id]; ok && now.Sub(last) < renditionUseDebounce {
		h.renditionUseMu.Unlock()
		return
	}
	h.renditionUseAt[id] = now
	h.renditionUseMu.Unlock()
	if err := h.store.RecordPlaybackRenditionUse(ctx, id, now); err != nil {
		h.renditionUseMu.Lock()
		if last, ok := h.renditionUseAt[id]; ok && last.Equal(now) {
			delete(h.renditionUseAt, id)
		}
		h.renditionUseMu.Unlock()
		slog.Debug("record playback rendition use failed", "rendition", id, "error", err)
	}
}

func (h *Handler) servePrecomputedHotSegment(w http.ResponseWriter, r *http.Request, member rootedPath, renditionID store.PlaybackRenditionID, name string, modTime time.Time) {
	key := string(renditionID) + "/" + name
	reader, cachedModTime, hit, fanout, lease := h.hotSegments.beginReader(key)
	defer lease.done()
	served := filepath.Base(member.rel)
	if hit {
		http.ServeContent(w, r, served, cachedModTime, reader)
		return
	}
	if fanout {
		// The cache is filled from the bound descriptor, never from a second walk
		// of the name: a segment swapped after the stat above cannot be the thing
		// that gets memoised and then handed to every other waiter in the fan-out.
		if file, info, err := openRooted(member); err == nil {
			if info.Size() <= h.hotSegments.max {
				data, readErr := io.ReadAll(file)
				_ = file.Close()
				if readErr == nil {
					h.hotSegments.storeOwned(key, data, modTime)
					http.ServeContent(w, r, served, modTime, bytes.NewReader(data))
					return
				}
			} else {
				defer file.Close()
				http.ServeContent(w, r, served, modTime, file)
				return
			}
		}
	}
	if err := serveRooted(w, r, served, member, modTime); err != nil {
		http.Error(w, "stream unavailable", rootScopeStatus(err))
		return
	}
}

// precomputedHLSPath binds a requested rendition member name to the rendition
// directory as its containment root. The lexical checks below are a prefilter
// only — they reject the obviously hostile name before any syscall — while the
// containment itself is openRooted's descriptor-relative resolution of the
// returned pair. Returning the root instead of a joined string is what keeps the
// two from drifting: nothing downstream can re-derive the member any other way.
func precomputedHLSPath(root, name string) (rootedPath, bool) {
	member, err := newRootedPath(root, name)
	if err != nil {
		return rootedPath{}, false
	}
	return member, true
}

// ForegroundHeader is an advisory client hint. An explicit false value may
// lower a signed foreground grant when the playhead is no longer interactive;
// no value can raise a grant that the server minted as normal.
const ForegroundHeader = "X-Beamfall-Foreground"

func foregroundPriority(grant streamtoken.Grant, r *http.Request) playback.Priority {
	if !grant.Foreground {
		return playback.PriorityNormal
	}
	switch strings.ToLower(strings.TrimSpace(r.Header.Get(ForegroundHeader))) {
	case "0", "false":
		return playback.PriorityNormal
	default:
		return playback.PriorityForeground
	}
}

// Artwork serves an artwork derivative for a visible Media item. Unlike Direct
// it authenticates with the standard credential headers — clients control
// their image fetches, so no URL-carried token is needed, and the Media
// visibility check reveal-filters restricted artwork by construction.
// A `bucket` query parameter selects a size-bucketed derivative (ADR-0014
// vocabulary: w320/w640/w1280/original); absent means full size, so existing
// URLs are untouched. Derivatives are generated lazily on first request and
// cached; generation failures fall back to the full-size file.
func (h *Handler) Artwork(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/media/artwork/")
	mediaID, slot, ok := strings.Cut(rest, "/")
	bucket := r.URL.Query().Get("bucket")
	if !ok || mediaID == "" || !artwork.ValidSlot(slot) || !artwork.ValidBucket(bucket) {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	scope, err := h.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if scope.IsPlayerBound() {
		if !scope.HasClientCapability(playerDisplayCapability) {
			http.Error(w, "update required", http.StatusForbidden)
			return
		}
		if !scope.WalkUpEnabled && !h.playerCommandedMediaAllowed(r.Context(), scope, store.MediaID(mediaID)) {
			http.Error(w, "walk-up browsing is disabled", http.StatusForbidden)
			return
		}
	}
	h.serveMediaArtwork(w, r, scope, store.MediaID(mediaID), slot, bucket)
}

// GuestArtwork serves one Media's artwork to a guest whose link the caller has
// already checked (CORE-5112).
func (h *Handler) GuestArtwork(w http.ResponseWriter, r *http.Request, scope auth.Scope, mediaID store.MediaID) {
	slot, bucket := r.URL.Query().Get("slot"), r.URL.Query().Get("bucket")
	if slot == "" {
		slot = "poster"
	}
	if scope.GuestLinkID == "" || !artwork.ValidSlot(slot) || !artwork.ValidBucket(bucket) {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	h.serveMediaArtwork(w, r, scope, mediaID, slot, bucket)
}

func (h *Handler) serveMediaArtwork(w http.ResponseWriter, r *http.Request, scope auth.Scope, mediaID store.MediaID, slot, bucket string) {
	artMedia, err := h.store.Media(r.Context(), mediaID, scope.PlaybackFilter())
	if err != nil {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	// A Sealed Library serves no artwork (ADR-0098 area 2).
	if h.sealed != nil && h.sealed(artMedia.LibraryID) {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	// Per-slot fallback resolves here, at the endpoint: a slot
	// with no stored file serves its fallback (poster) so clients never
	// re-implement the chain. The served slot also keys the derivative + the
	// content-addressed version below, so the ?v token matches the bytes sent.
	library, err := h.mediaLibrary(r.Context(), artMedia.LibraryID, scope.PlaybackFilter())
	if err != nil {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	nonCacheable := library.Encrypted || library.IsRestricted
	var opened openedArtwork
	var encryptedObjectID string
	var served string
	var version string
	var versionOK bool
	if !nonCacheable {
		if resolved, ok := h.artwork.ResolveSlot(artMedia.ID, slot); ok {
			served = resolved
			version, versionOK = h.artwork.ArtworkVersion(artMedia.ID, served)
		}
		if validators := r.Header.Values("If-None-Match"); len(validators) != 0 && r.URL.Query().Get("v") != "" {
			if artworkIfNoneMatchShortCircuit(w, r, validators, version, versionOK) {
				return
			}
		}
		if served != "" && versionOK && version != "" && h.artworkCache != nil {
			if entry, hit := h.artworkCache.get(artworkCacheKey{
				kind:    "media",
				id:      string(artMedia.ID),
				slot:    served,
				bucket:  bucket,
				version: version,
			}); hit {
				if !artworkNotModified(w, r, version, versionOK) {
					entry.serve(w, r)
				}
				return
			}
		}
	}
	err = h.artwork.WithArtworkDerivative(r.Context(), artMedia.ID, artMedia.ID, library.ID, library.Encrypted, slot, bucket, func(resolvedSlot, path string) error {
		served = resolvedSlot
		version, versionOK = h.artwork.ArtworkVersion(artMedia.ID, served)
		var err error
		encryptedObjectID = artwork.EncryptedSlotObjectID(artMedia.ID, served)
		opened, err = openArtwork(path)
		return err
	})
	if err != nil {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	defer opened.file.Close()
	if library.Encrypted {
		decryptor, ok := h.encryptedBytes.(EncryptedFileDecryptor)
		if !ok {
			http.Error(w, "unknown artwork", http.StatusNotFound)
			return
		}
		plain, err := decryptor.DecryptFileBytes(library.ID, opened.file, encryptedClassGeneratedAsset, encryptedObjectID)
		if err != nil {
			http.Error(w, "unknown artwork", http.StatusNotFound)
			return
		}
		opened.reader = bytes.NewReader(plain)
	}
	if nonCacheable {
		w.Header().Set("Cache-Control", "no-store")
		opened.serve(w, r)
		return
	}
	if !artworkNotModified(w, r, version, versionOK) {
		h.serveAndCacheArtwork(w, r, "media", string(artMedia.ID), served, bucket, version, versionOK, opened)
	}
}

// playerDisplayCapability matches capabilities.CapabilityPlayerDisplay without
// introducing a forbidden mediahttp -> capabilities import edge.
const playerDisplayCapability = "player-display"

func (h *Handler) playerCommandedMediaAllowed(ctx context.Context, scope auth.Scope, mediaID store.MediaID) bool {
	if !scope.IsPlayerBound() || scope.WalkUpEnabled {
		return true
	}
	if h.store == nil || scope.SessionID == "" || mediaID == "" {
		return false
	}
	if ok, err := h.store.IsPlayerCommandedMedia(ctx, scope.SessionID, mediaID, time.Now().UTC()); err == nil && ok {
		return true
	}
	if ok, err := h.store.IsPlayerPartyCurrentMedia(ctx, scope.SessionID, mediaID); err == nil && ok {
		return true
	}
	return false
}

// EntityArtwork serves an artwork derivative for a visible Entity, mirroring
// Artwork exactly: credential-header auth, the Entity visibility check
// reveal-filters restricted artwork (a hidden Entity 404s indistinguishably
// from a missing one), and the same bucket vocabulary.
func (h *Handler) EntityArtwork(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/entity/artwork/")
	entityID, slot, ok := strings.Cut(rest, "/")
	bucket := r.URL.Query().Get("bucket")
	if !ok || entityID == "" || !artwork.ValidSlot(slot) || !artwork.ValidBucket(bucket) {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	scope, err := h.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if scope.IsPlayerBound() {
		if !scope.HasClientCapability(playerDisplayCapability) {
			http.Error(w, "update required", http.StatusForbidden)
			return
		}
		if !scope.WalkUpEnabled {
			http.Error(w, "walk-up browsing is disabled", http.StatusForbidden)
			return
		}
	}
	entity, err := h.store.Entity(r.Context(), store.EntityID(entityID), scope.PlaybackFilter())
	if err != nil {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	if h.sealed != nil && h.sealed(entity.LibraryID) {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	library, err := h.mediaLibrary(r.Context(), entity.LibraryID, scope.PlaybackFilter())
	if err != nil {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	served, ok := h.artwork.ResolveEntitySlot(store.EntityID(entityID), slot)
	if !ok {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	nonCacheable := library.Encrypted || library.IsRestricted
	version, versionOK := h.artwork.EntityArtworkVersion(store.EntityID(entityID), served)
	if !nonCacheable {
		if validators := r.Header.Values("If-None-Match"); len(validators) != 0 && r.URL.Query().Get("v") != "" {
			if artworkIfNoneMatchShortCircuit(w, r, validators, version, versionOK) {
				return
			}
		}
		if versionOK && version != "" && h.artworkCache != nil {
			if entry, hit := h.artworkCache.get(artworkCacheKey{
				kind:    "entity",
				id:      entityID,
				slot:    served,
				bucket:  bucket,
				version: version,
			}); hit {
				if !artworkNotModified(w, r, version, versionOK) {
					entry.serve(w, r)
				}
				return
			}
		}
	}
	path, err := h.artwork.EntityArtworkDerivative(r.Context(), store.EntityID(entityID), served, bucket)
	if err != nil {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	if nonCacheable {
		w.Header().Set("Cache-Control", "no-store")
		if library.Encrypted {
			h.serveArtworkFile(w, r, library, path, "artwork/entity/"+entityID+"/"+served+"/"+bucket)
			return
		}
		opened, err := openArtwork(path)
		if err != nil {
			http.Error(w, "unknown artwork", http.StatusNotFound)
			return
		}
		defer opened.file.Close()
		opened.serve(w, r)
		return
	}
	if !artworkNotModified(w, r, version, versionOK) {
		opened, err := openArtwork(path)
		if err != nil {
			http.Error(w, "unknown artwork", http.StatusNotFound)
			return
		}
		defer opened.file.Close()
		h.serveAndCacheArtwork(w, r, "entity", entityID, served, bucket, version, versionOK, opened)
	}
}

// ArtworkCandidate serves a token-gated candidate preview. The raw candidate
// source URL is never redirected or echoed; it is fetched server-side through
// the wired hardened fetcher and cached under the candidate ID.
func (h *Handler) ArtworkCandidate(w http.ResponseWriter, r *http.Request) {
	w = MarkStreamTokenResponseNonStorable(w)
	rest := strings.TrimPrefix(r.URL.Path, "/api/media/artwork-candidate/")
	token, candidateID, ok := strings.Cut(rest, "/")
	bucket := r.URL.Query().Get("bucket")
	if !ok || token == "" || candidateID == "" {
		http.Error(w, "missing stream token", http.StatusUnauthorized)
		return
	}
	if !artwork.ValidBucket(bucket) {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	grant, scope, err := h.verifyMediaGrant(r.Context(), token, streamtoken.TargetArtworkCandidate)
	if err != nil {
		http.Error(w, "invalid stream token", http.StatusUnauthorized)
		return
	}
	media, sealed := h.sealedMediaRecord(r, grant.MediaID, scope)
	if sealed {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	if media.ID == "" {
		// No sealed predicate wired, so the sealed check resolved nothing.
		var err error
		media, err = h.store.Media(r.Context(), grant.MediaID, scope.PlaybackFilter())
		if err != nil {
			http.Error(w, "unknown artwork", http.StatusNotFound)
			return
		}
	}
	library, err := h.mediaLibrary(r.Context(), media.LibraryID, scope.PlaybackFilter())
	if err != nil || library.Encrypted {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	candidate, owner, err := h.store.ArtworkCandidateWithOwner(r.Context(), candidateID, scope.LibraryFilter())
	if err != nil || candidate.MediaID != grant.MediaID || owner != library.ID {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	ctx := r.Context()
	cacheID := artwork.CandidateCacheID(candidate.ID)
	var opened openedArtwork
	open := func() error {
		return h.artwork.WithArtworkDerivative(ctx, media.ID, cacheID, owner, false, artwork.SlotPoster, bucket, func(_ string, path string) error {
			var err error
			opened, err = openArtwork(path)
			return err
		})
	}
	err = open()
	if errors.Is(err, os.ErrNotExist) {
		if err = h.fillArtworkCandidatePreview(ctx, candidate, owner); err == nil {
			err = open()
		}
	}
	if err != nil {
		http.Error(w, "unknown artwork", http.StatusNotFound)
		return
	}
	defer opened.file.Close()
	opened.serve(w, r)
}

var errArtworkPreviewCacheMiss = errors.New("artwork candidate preview cache miss")

func (h *Handler) fillArtworkCandidatePreview(ctx context.Context, candidate store.ArtworkCandidate, owner store.LibraryID) error {
	var data []byte
	var err error
	switch {
	case artwork.IsUploadedSource(candidate.SourceURL):
		err = h.store.WithPlaintextMediaArtwork(ctx, candidate.MediaID, owner, func() error {
			data, err = h.artwork.UploadedCandidate(candidate.MediaID, candidate.SourceURL)
			return err
		})
	case h.artworkCandidateFetch != nil:
		data, err = h.artworkCandidateFetch.FetchResource(ctx, candidate.SourceURL)
	default:
		return errArtworkPreviewCacheMiss
	}
	if err != nil {
		return err
	}
	return h.artwork.ImportCandidateArtwork(ctx, candidate.MediaID, owner, candidate.ID, data)
}

type openedArtwork struct {
	path   string
	file   *os.File
	info   fs.FileInfo
	reader io.ReadSeeker
}

func openArtwork(path string) (openedArtwork, error) {
	file, info, err := openRooted(rootedFile(path))
	if err != nil {
		return openedArtwork{}, err
	}
	return openedArtwork{path: path, file: file, info: info, reader: file}, nil
}

func (art openedArtwork) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", artworkContentType(art.path))
	modTime := art.info.ModTime()
	if _, _, _, bound := CompatBindingFromContext(r.Context()); bound {
		modTime = time.Unix(0, 0)
	}
	http.ServeContent(w, r, filepath.Base(art.path), modTime, art.reader)
}

func (h *Handler) serveAndCacheArtwork(w http.ResponseWriter, r *http.Request, kind, id, served, bucket, version string, versionOK bool, opened openedArtwork) {
	if h.artworkCache != nil && versionOK && version != "" && opened.info.Size() > 0 && opened.info.Size() <= maxArtworkCacheEntryBytes {
		data, err := io.ReadAll(io.LimitReader(opened.file, maxArtworkCacheEntryBytes+1))
		if err == nil && len(data) > 0 && int64(len(data)) <= maxArtworkCacheEntryBytes {
			entry := artworkCacheEntry{
				key: artworkCacheKey{
					kind:    kind,
					id:      id,
					slot:    served,
					bucket:  bucket,
					version: version,
				},
				data:        data,
				name:        filepath.Base(opened.path),
				contentType: artworkContentType(opened.path),
				modTime:     opened.info.ModTime(),
			}
			h.artworkCache.put(entry)
			entry.serve(w, r)
			return
		}
		if _, seekErr := opened.file.Seek(0, io.SeekStart); seekErr != nil {
			http.Error(w, "unknown artwork", http.StatusNotFound)
			return
		}
	}
	opened.serve(w, r)
}

// artworkNotModified applies the content-addressed cache contract for an
// artwork response. The `v` query param is the wire's mtime
// version token; it is advisory — the path+slot still identify the file, so a
// missing or mismatched `v` never 404s, it just forgoes the long-cache header.
// When `v` matches the current slot version the response is immutable for a
// year (the URL changes when the art does) and carries an ETag; a matching
// If-None-Match short-circuits to 304 (reported via the bool so the caller
// skips serving bytes).
//
// A compatibility-bound request narrows that contract: the validator
// also covers the decision generation and the subject, under a revalidating
// directive, so a response authorised under one decision never satisfies a
// request made under another. A bound request whose decision cannot be
// established fails closed to no-store instead of the immutable default.
func artworkIfNoneMatchShortCircuit(w http.ResponseWriter, r *http.Request, validators []string, version string, versionOK bool) bool {
	if !versionOK || r.URL.Query().Get("v") != version {
		return false
	}
	_, etag := versionedCacheHeaders(r.Context(), version, true)
	if etag == "" || !ifNoneMatchMatches(validators, etag) {
		return false
	}
	artworkNotModified(w, r, version, true)
	return true
}

func artworkNotModified(w http.ResponseWriter, r *http.Request, currentVersion string, ok bool) bool {
	if !ok || r.URL.Query().Get("v") != currentVersion {
		currentVersion = ""
	}
	return VersionedResponseNotModified(w, r, currentVersion, true)
}

// serveArtworkFile serves one artwork derivative with the shared 404/500
// semantics — "doesn't exist" and "restricted" must stay observably identical
// upstream of this point. immutableObjectID is the caller-derived identity
// (persisted media/entity/candidate ids + slot/bucket — never the path) used
// when the Library is Encrypted.
func (h *Handler) serveArtworkFile(w http.ResponseWriter, r *http.Request, library store.Library, path, immutableObjectID string) {
	// Overlay slots (logo, clearart, disc) are stored as PNG to keep alpha.
	contentType := "image/jpeg"
	if filepath.Ext(path) == ".png" {
		contentType = "image/png"
	}
	_, _, _, bound := CompatBindingFromContext(r.Context())
	h.serveLibraryFile(w, r, library, path, filepath.Base(path), contentType, "unknown artwork", encryptedClassGeneratedAsset, immutableObjectID, bound)
}

// serveLibraryFile serves one server-derived library/asset member. The member is
// resolved root-scoped against the directory it was derived in, so the entry that
// is described (size, mod time, encrypted-plane lookup) and the entry whose bytes
// go out are bound to the same inode. A member whose final component is a symlink
// is refused here rather than followed — a generated-asset or artwork directory is
// a server-owned tree, and a link appearing in one is a swap, not a layout.
func (h *Handler) serveLibraryFile(w http.ResponseWriter, r *http.Request, library store.Library, path, name, contentType, notFoundMessage, objectClass, immutableObjectID string, omitModTime bool) {
	member := rootedFile(path)
	info, err := statRooted(member)
	if err != nil {
		http.Error(w, notFoundMessage, http.StatusNotFound)
		return
	}
	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	modTime := info.ModTime()
	if omitModTime {
		// File dates cannot distinguish compatibility decisions. ServeContent
		// treats the Unix epoch as unspecified, while serveRooted only falls
		// back to the file's date for a zero time.
		modTime = time.Unix(0, 0)
	}
	if library.Encrypted {
		h.serveEncryptedLibraryFile(w, r, library.ID, member, info.Size(), name, modTime, notFoundMessage, objectClass, immutableObjectID)
		return
	}
	if err := serveRooted(w, r, name, member, modTime); err != nil {
		http.Error(w, notFoundMessage, http.StatusNotFound)
		return
	}
}

// maxBufferedEncryptedRangeBytes caps the ciphertext a Range request may have
// decrypted whole when the decryptor cannot stream (CORE-0598). Authenticated
// ciphertext is never shorter than its plaintext, so the cap also bounds the
// plaintext buffer.
const maxBufferedEncryptedRangeBytes = 8 << 20

// serveEncryptedLibraryFile serves one Encrypted Library member. A streaming
// decryptor reads the root-opened ciphertext descriptor and decrypts only the
// chunks a request covers, so a Range request costs its own chunks rather than
// the whole object, and the bytes come from the entry that was checked. A
// decryptor without that extension decrypts the object whole into memory; a
// Range request against ciphertext above maxBufferedEncryptedRangeBytes is then
// refused before anything is decrypted.
func (h *Handler) serveEncryptedLibraryFile(w http.ResponseWriter, r *http.Request, libraryID store.LibraryID, member rootedPath, ciphertextSize int64, name string, modTime time.Time, notFoundMessage, objectClass, immutableObjectID string) {
	if h.encryptedBytes == nil {
		http.Error(w, notFoundMessage, http.StatusNotFound)
		return
	}
	if streaming, ok := h.encryptedBytes.(EncryptedFileReadSeeker); ok {
		ciphertext, _, err := openRooted(member)
		if err != nil {
			http.Error(w, notFoundMessage, http.StatusNotFound)
			return
		}
		defer ciphertext.Close()
		plain, err := streaming.OpenDecryptFile(libraryID, ciphertext, objectClass, immutableObjectID)
		if err != nil {
			http.Error(w, notFoundMessage, http.StatusNotFound)
			return
		}
		defer plain.Close()
		http.ServeContent(w, r, name, modTime, requestContextReadSeeker{ctx: r.Context(), ReadSeeker: plain})
		return
	}
	if r.Header.Get("Range") != "" && ciphertextSize > maxBufferedEncryptedRangeBytes {
		http.Error(w, "encrypted range requests unavailable", http.StatusRequestedRangeNotSatisfiable)
		return
	}
	plain, err := h.encryptedBytes.DecryptBytes(libraryID, member.String(), objectClass, immutableObjectID)
	if err != nil {
		http.Error(w, notFoundMessage, http.StatusNotFound)
		return
	}
	http.ServeContent(w, r, name, modTime, bytes.NewReader(plain))
}

// grantFile resolves the Media File a playback grant addresses: the live file
// of mediaID whose content fingerprint is fingerprint, or the primary file when
// fingerprint is empty (a primary-Version or pre-Version grant). A fingerprint
// that names no live file of the Media fails closed, so a grant can never be
// redirected to another Media's bytes.
func (h *Handler) grantFile(ctx context.Context, mediaID store.MediaID, fingerprint string, filter store.LibraryFilter) (store.MediaFile, error) {
	if fingerprint == "" {
		return h.store.PrimaryMediaFile(ctx, mediaID, filter)
	}
	files, err := h.store.MediaFilesForMedia(ctx, mediaID, filter)
	if err != nil {
		return store.MediaFile{}, err
	}
	for _, file := range files {
		if file.ContentFingerprint == fingerprint {
			return file, nil
		}
	}
	return store.MediaFile{}, errGrantFileGone
}

var errGrantFileGone = errors.New("granted media file is not available")

// selectedPart resolves a Part selector (CORE-3636) to a live file of the
// granted Media and Version. The selector must verify for the grant's Profile,
// name the grant's Media and the Version the grant is bound to; anything else
// fails closed, so a selector can never redirect a grant to other bytes.
func (h *Handler) selectedPart(ctx context.Context, selector string, scope auth.Scope, mediaID store.MediaID, versionLabel string, filter store.LibraryFilter) (store.MediaFile, error) {
	if h.selectors == nil {
		return store.MediaFile{}, errGrantFileGone
	}
	selected, err := h.selectors.Resolve(selector, scope)
	if err != nil {
		return store.MediaFile{}, err
	}
	if selected.MediaID != mediaID || selected.VersionLabel != versionLabel {
		return store.MediaFile{}, errGrantFileGone
	}
	files, err := h.store.MediaFilesForMedia(ctx, mediaID, filter)
	if err != nil {
		return store.MediaFile{}, err
	}
	for _, file := range files {
		if file.VersionLabel == selected.VersionLabel && file.PartOrdinal == selected.PartOrdinal {
			return file, nil
		}
	}
	return store.MediaFile{}, errGrantFileGone
}

// libraryRootedPath names a cataloged file by the trusted root that contains it
// and its path below that root, so openRooted confines every directory on the
// way down, not only the final component (CORE-3652). The trusted roots are the
// Library's folders, the folders its Subscriptions downloaded into, and the
// proxy archive. A link above a root (macOS /var, Unraid /mnt/user) resolves as
// it always has; a directory below one swapped for a link out of it does not.
// A file outside every root, such as a download of a Subscription removed
// before its root was recorded, fails closed.
func (h *Handler) libraryRootedPath(ctx context.Context, libraryID store.LibraryID, path string) (rootedPath, error) {
	roots, err := h.store.LibraryTrustedRoots(ctx, libraryID)
	if err != nil {
		return rootedPath{}, err
	}
	if h.proxyArchiveRoot != "" {
		roots = append(roots, h.proxyArchiveRoot)
	}
	root, rel, ok := containingRoot(roots, path)
	if !ok {
		return rootedPath{}, errRootScope
	}
	return newRootedPath(root, rel)
}

// regularFileExists reports whether path names a regular file, resolved through a
// descriptor on its own directory rather than by re-walking the name. A cache
// probe that followed a symlink would report a hit for content the server never
// generated.
func regularFileExists(path string) bool {
	return rootedRegularFileExists(rootedFile(path))
}

// Direct serves direct Media bytes for a signed token URL.
func (h *Handler) Direct(w http.ResponseWriter, r *http.Request) {
	w = MarkStreamTokenResponseNonStorable(w)
	token := strings.TrimPrefix(r.URL.Path, "/api/media/direct/")
	if token == "" || token == r.URL.Path {
		http.Error(w, "missing stream token", http.StatusUnauthorized)
		return
	}
	// /api/media/direct/{token}/parts/{selector} serves one Part of the
	// granted Version (CORE-3636). A token never contains "/".
	token, selector, partRequest := strings.Cut(token, "/parts/")
	if partRequest && (strings.Contains(token, "/") || selector == "" || strings.Contains(selector, "/")) {
		http.Error(w, "media unavailable", http.StatusNotFound)
		return
	}
	grant, scope, err := h.verifyMediaGrant(r.Context(), token, streamtoken.TargetMediaDirect)
	mediaID := grant.MediaID
	filter := scope.PlaybackFilter()
	leased := false
	// A Circle lease signs the Media only, so it always serves the primary file.
	fileFingerprint := ""
	if err == nil {
		fileFingerprint = grant.FileFingerprint
		// A Part is served only under a grant whose decision proved every
		// Part direct-plays, bound to the negotiated Version's primary file,
		// so its selector never resolves against a Version the primary has
		// since moved to.
		if partRequest && (!grant.Parts || fileFingerprint == "") {
			http.Error(w, "media unavailable", http.StatusNotFound)
			return
		}
	}
	if err != nil {
		// A media grant that authenticated but whose Profile is outside its
		// access schedule is not a Circle lease; refuse it as such (CORE-2950).
		if refuseAccessScheduleEnded(w, err) {
			return
		}
		// A Circle lease carries no Profile, so it cannot resolve a
		// Profile-bound Part selector.
		if h.tokens == nil || partRequest {
			http.Error(w, "invalid stream token", http.StatusUnauthorized)
			return
		}
		leaseContext, cancel, circleGrant, leaseErr := h.tokens.GuardCircleMediaLease(r.Context(), token, time.Second)
		if leaseErr != nil {
			http.Error(w, "invalid stream token", http.StatusUnauthorized)
			return
		}
		defer cancel(context.Canceled)
		r = r.WithContext(leaseContext)
		defer interruptResponseWritesOnContextDone(r.Context(), w)()
		leased = true
		mediaID = circleGrant.MediaID
		// CircleService already applied the shadow principal's full owner-side
		// policy before signing this exact Media subject. The live lease guard,
		// sealed check, and signed Media binding remain the byte-route gates.
		filter = store.LibraryFilter{AllLibraries: true, Revealed: true, PlaybackGate: true}
	}
	r, guestDone := h.guardGuestResponse(w, r, scope, mediaID)
	defer guestDone()
	media, err := h.store.Media(r.Context(), mediaID, filter)
	if err != nil {
		http.Error(w, "media unavailable", http.StatusNotFound)
		return
	}
	if h.sealed != nil && h.sealed(media.LibraryID) {
		http.Error(w, "media unavailable", http.StatusNotFound)
		return
	}
	file, err := h.grantFile(r.Context(), mediaID, fileFingerprint, filter)
	if err != nil {
		http.Error(w, "media unavailable", http.StatusNotFound)
		return
	}
	if partRequest {
		file, err = h.selectedPart(r.Context(), selector, scope, mediaID, file.VersionLabel, filter)
		if err != nil {
			http.Error(w, "media unavailable", http.StatusNotFound)
			return
		}
	}
	library, err := h.mediaLibrary(r.Context(), media.LibraryID, filter)
	if err != nil {
		http.Error(w, "media unavailable", http.StatusNotFound)
		return
	}
	// Parts stream only from unencrypted Libraries; playbackInfo never
	// offers them otherwise.
	if partRequest && library.Encrypted {
		http.Error(w, "media unavailable", http.StatusNotFound)
		return
	}
	// A Part's type comes from its own file: the Media row's container
	// describes the primary Part only.
	container := media.Container
	if partRequest {
		container = ""
	}
	if ct := directMediaContentType(container, file.Path); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if strings.HasPrefix(file.Path, "origin://") {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if leased || partRequest || library.Encrypted || media.Class == store.MediaClassImage || h.OpenOrigin == nil || directMediaContentType("", file.Path) == "" {
			http.Error(w, "media unavailable", http.StatusNotFound)
			return
		}
		if h.hls != nil && media.DurationSeconds > 0 {
			release, ok := h.hls.ReserveDirect(string(grant.SessionID)+"/"+string(mediaID), file.SizeBytes/int64(media.DurationSeconds)*8)
			if !ok {
				http.Error(w, "playback capacity reached", http.StatusServiceUnavailable)
				return
			}
			defer release()
		}
		body, err := h.OpenOrigin(r.Context(), media.LibraryID, file, func() bool {
			_, fresh, err := h.verifyMediaGrant(r.Context(), token, streamtoken.TargetMediaDirect)
			if err != nil || (h.sealed != nil && h.sealed(media.LibraryID)) {
				return false
			}
			// An open range can outlive a Profile's Library grant.
			current, err := h.store.Media(r.Context(), mediaID, fresh.PlaybackFilter())
			return err == nil && current.LibraryID == media.LibraryID
		})
		if err != nil {
			http.Error(w, "origin unavailable", http.StatusServiceUnavailable)
			return
		}
		defer body.Close()
		serveOriginContent(w, r, filepath.Base(file.Path), file.ModTime, body)
		return
	}
	// The cataloged file, primary or Part, is opened through a descriptor on the
	// trusted root that holds it and bound to the regular file it resolved, so
	// no directory on the catalog path can be swapped for a link that leads out
	// of that root, and the bytes served come from the verified descriptor.
	rooted, err := h.libraryRootedPath(r.Context(), media.LibraryID, file.Path)
	if err != nil {
		http.Error(w, "media file unavailable", http.StatusNotFound)
		return
	}
	f, info, err := openRooted(rooted)
	if err != nil {
		status := http.StatusInternalServerError
		if library.Encrypted || errors.Is(err, os.ErrNotExist) || errors.Is(err, errRootScope) {
			status = http.StatusNotFound
		}
		if status >= http.StatusInternalServerError {
			slog.Error("media byte serve failed", "status", status)
			slog.Debug("media byte serve failure detail", "error", redactMediaPathError(err, file.Path))
		}
		http.Error(w, "media file unavailable", status)
		return
	}
	defer f.Close()

	// Direct play holds no FFmpeg process but still reads the source and fills
	// the link, so it reserves its average bit rate against the same budgets
	// (CORE-3905). A Part's rate is not the Media's, so Parts are not reserved.
	if h.hls != nil && !partRequest && media.DurationSeconds > 0 && media.Class != store.MediaClassImage {
		bps := info.Size() / int64(media.DurationSeconds) * 8
		release, ok := h.hls.ReserveDirect(string(grant.SessionID)+"/"+string(mediaID), bps)
		if !ok {
			w.Header().Set("Retry-After", capacityRetryAfter)
			http.Error(w, "playback capacity reached", http.StatusServiceUnavailable)
			return
		}
		defer release()
	}

	// A still and its paired motion Part are served without their location and
	// device metadata while the server setting is on (CORE-3805, CORE-4303). A
	// failed read of the setting strips.
	stripMeta := false
	if media.Class == store.MediaClassImage {
		stripMeta, _ = h.store.StripPhotoMetadata(r.Context())
	}

	if library.Encrypted {
		h.serveEncryptedDirect(w, r, library.ID, file, f, info.ModTime(), stripMeta)
		return
	}

	// The bare *os.File lets net/http send it with sendfile. A client that goes
	// away fails the next write, which ends ServeContent, so nothing else is
	// needed to stop the copy. A Circle lease can end while the client is still
	// reading, so that path keeps the per-read context check as well.
	var body io.ReadSeeker = f
	if stripMeta {
		stripped, ok := strippedPhoto(w, f, info.Size(), photoStripper(file))
		if !ok {
			return
		}
		body = stripped
	}
	if leased {
		body = requestContextReadSeeker{ctx: r.Context(), ReadSeeker: body}
	}
	http.ServeContent(w, r, info.Name(), info.ModTime(), body)
}

// photoStripper returns the metadata strip for file: the QuickTime/MP4 one for
// a Live Photo's motion Part, the still one otherwise (CORE-4303). Every byte
// route of an image-class Media picks its strip here, plaintext and Encrypted
// Library alike, so the motion clip cannot fall through to the still parser,
// which serves a QuickTime clip unchanged.
func photoStripper(file store.MediaFile) func(io.ReaderAt, int64) (*photometa.View, error) {
	if file.PartRole == store.PartRoleMotion {
		return photometa.StripMovie
	}
	return photometa.Strip
}

// strippedPhoto returns the media in src with its location and device metadata
// removed (CORE-3805, CORE-4303, CORE-5045). A recognised container that does
// not parse or an unstrippable/unrecognised format (nil view) fails closed
// rather than serving raw bytes with metadata; ok is false once that reply is
// written.
func strippedPhoto(w http.ResponseWriter, src io.ReaderAt, size int64, strip func(io.ReaderAt, int64) (*photometa.View, error)) (io.ReadSeeker, bool) {
	view, err := strip(src, size)
	if err != nil || view == nil {
		if err == nil {
			err = photometa.ErrUnsupported
		}
		slog.Debug("photo metadata strip refused", "error", err)
		http.Error(w, "media unavailable", http.StatusNotFound)
		return nil, false
	}
	return view, true
}

// serveEncryptedDirect serves direct play on an Encrypted Library. modTime is
// the opened file's, the same date a plaintext response carries, so
// If-Modified-Since revalidates encrypted media too (CORE-0598).
func (h *Handler) serveEncryptedDirect(w http.ResponseWriter, r *http.Request, libraryID store.LibraryID, file store.MediaFile, ciphertext *os.File, modTime time.Time, stripMeta bool) {
	// The persisted content fingerprint is the immutable object identity.
	if h.encryptedBytes == nil || file.ContentFingerprint == "" {
		http.Error(w, "media unavailable", http.StatusNotFound)
		return
	}
	if streaming, ok := h.encryptedBytes.(EncryptedFileReadSeeker); ok {
		plain, err := streaming.OpenDecryptFile(libraryID, ciphertext, encryptedClassMediaBytes, file.ContentFingerprint)
		if err != nil {
			http.Error(w, "media unavailable", http.StatusNotFound)
			return
		}
		defer plain.Close()
		var body io.ReadSeeker = plain
		if stripMeta {
			src, size, err := photometa.NewSeekerReaderAt(plain)
			if err != nil {
				http.Error(w, "media unavailable", http.StatusNotFound)
				return
			}
			var ok bool
			if body, ok = strippedPhoto(w, src, size, photoStripper(file)); !ok {
				return
			}
		}
		http.ServeContent(w, r, filepath.Base(file.Path), modTime, requestContextReadSeeker{ctx: r.Context(), ReadSeeker: body})
		return
	}
	if r.Header.Get("Range") != "" {
		http.Error(w, "encrypted range requests unavailable", http.StatusRequestedRangeNotSatisfiable)
		return
	}
	buffered, ok := h.encryptedBytes.(EncryptedFileDecryptor)
	if !ok {
		http.Error(w, "media unavailable", http.StatusNotFound)
		return
	}
	plain, err := buffered.DecryptFileBytes(libraryID, ciphertext, encryptedClassMediaBytes, file.ContentFingerprint)
	if err != nil {
		http.Error(w, "media unavailable", http.StatusNotFound)
		return
	}
	var body io.ReadSeeker = bytes.NewReader(plain)
	if stripMeta {
		var ok bool
		if body, ok = strippedPhoto(w, bytes.NewReader(plain), int64(len(plain)), photoStripper(file)); !ok {
			return
		}
	}
	http.ServeContent(w, r, filepath.Base(file.Path), modTime, requestContextReadSeeker{ctx: r.Context(), ReadSeeker: body})
}

// directMediaContentType resolves a known media MIME type from the cataloged
// container or filename extension so http.ServeContent does not fall back to
// reading offset 0 for content sniffing on every Range request (which on
// encrypted libraries would decrypt chunk 0 on every byte-range fetch).
func directMediaContentType(container, path string) string {
	switch strings.ToLower(strings.TrimSpace(container)) {
	case "mp4", "m4v", "mov,mp4,m4a,3gp,3g2,mj2":
		if strings.EqualFold(filepath.Ext(path), ".m4a") {
			return "audio/mp4"
		}
		return "video/mp4"
	case "matroska", "matroska,webm", "mkv":
		switch strings.ToLower(filepath.Ext(path)) {
		case ".webm":
			return "video/webm"
		case ".mka":
			return "audio/x-matroska"
		}
		return "video/x-matroska"
	case "webm":
		return "video/webm"
	case "mov":
		return "video/quicktime"
	case "mpegts", "ts", "m2ts":
		return "video/mp2t"
	case "avi":
		return "video/x-msvideo"
	case "mp3":
		return "audio/mpeg"
	case "flac":
		return "audio/flac"
	case "ogg", "opus":
		return "audio/ogg"
	case "wav":
		return "audio/wav"
	case "aac", "adts":
		return "audio/aac"
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mkv":
		return "video/x-matroska"
	case ".mka":
		return "audio/x-matroska"
	case ".webm":
		return "video/webm"
	case ".mov":
		return "video/quicktime"
	case ".ts", ".m2ts":
		return "video/mp2t"
	case ".avi":
		return "video/x-msvideo"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a", ".m4b":
		return "audio/mp4"
	case ".flac":
		return "audio/flac"
	case ".ogg", ".oga":
		return "audio/ogg"
	case ".opus":
		return "audio/opus"
	case ".wav":
		return "audio/wav"
	case ".aac":
		return "audio/aac"
	}
	return ""
}

// encryptedLiveSource is the plaintext source of a live session on an
// Encrypted Library: a decrypting reader opened afresh for each encoder run,
// the plaintext size, and the revocation token that ends the session. It
// reports false when the file cannot be streamed decrypted.
func (h *Handler) encryptedLiveSource(library store.Library, file store.MediaFile, check func() error) (*playback.EncryptedSource, bool) {
	streaming, ok := h.encryptedBytes.(EncryptedByteReadSeeker)
	// The object identity is the content fingerprint, never the path.
	if !ok || file.ContentFingerprint == "" {
		return nil, false
	}
	libraryID, path, fingerprint := library.ID, file.Path, file.ContentFingerprint
	var revocation <-chan struct{}
	var revoked func() bool
	if h.liveRevocation != nil {
		revocation = h.liveRevocation(libraryID)
		if revocation == nil {
			return nil, false
		}
	} else if sealed := h.sealed; sealed != nil {
		revoked = func() bool { return sealed(libraryID) }
	}
	open := func() (io.ReadSeekCloser, error) {
		return streaming.OpenDecryptReader(libraryID, path, encryptedClassMediaBytes, fingerprint)
	}
	if check() != nil {
		return nil, false
	}
	plain, err := open()
	if err != nil {
		return nil, false
	}
	defer plain.Close()
	if check() != nil {
		return nil, false
	}
	size, err := plain.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, false
	}
	return &playback.EncryptedSource{LibraryID: string(libraryID), Fingerprint: fingerprint, Open: open, Size: size, Revocation: revocation, Revoked: revoked}, true
}

// liveArtifactFile is the decrypted view of one encrypted live-session file.
type liveArtifactFile interface {
	io.ReadSeekCloser
	ModTime() time.Time
}

// serveLiveArtifact serves one file of an encrypted live session decrypted.
func serveLiveArtifact(w http.ResponseWriter, r *http.Request, name string, open func() (liveArtifactFile, error)) {
	f, err := open()
	if err != nil {
		writeLiveHLSError(w, r, err)
		return
	}
	defer f.Close()
	http.ServeContent(w, r, filepath.Base(name), f.ModTime(), requestContextReadSeeker{ctx: r.Context(), ReadSeeker: f})
}

// capacityRetryAfter is the Retry-After hint, in seconds, on a playback
// capacity refusal.
const capacityRetryAfter = "5"

// Live artifact opens can rerun resolution after a seek. Both entry points
// report the same result for the bound session.
func writeLiveHLSError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, playback.ErrSessionEvicted):
		http.Error(w, "stream ended", http.StatusGone)
	case errors.Is(err, playback.ErrNotFound):
		http.Error(w, "segment does not exist", http.StatusNotFound)
	case errors.Is(err, playback.ErrTranscodeCapacity):
		// Capacity is transient: a retry hint and a distinct body let the
		// player back off instead of treating it as a failed stream.
		w.Header().Set("Retry-After", capacityRetryAfter)
		http.Error(w, "playback capacity reached", http.StatusServiceUnavailable)
	case errors.Is(err, playback.ErrEncryptedLiveUnavailable):
		http.Error(w, "stream unavailable", http.StatusNotFound)
	case errors.Is(err, playback.ErrTranscodeFailed):
		http.Error(w, "transcode failed", http.StatusInternalServerError)
	default:
		logHLSServeFailure(r.Context(), err)
		http.Error(w, "stream unavailable", http.StatusServiceUnavailable)
	}
}

type requestContextReadSeeker struct {
	ctx context.Context
	io.ReadSeeker
}

func (r requestContextReadSeeker) Read(p []byte) (int, error) {
	select {
	case <-r.ctx.Done():
		return 0, context.Cause(r.ctx)
	default:
		return r.ReadSeeker.Read(p)
	}
}

// livePlainReadSeeker binds unencrypted live HLS segment reads to both the
// request context and the session's scratch cutoff channel, and omits
// io.WriterTo so http.ServeContent cannot bypass Read via sendfile.
type livePlainReadSeeker struct {
	ctx    context.Context
	cutoff <-chan struct{}
	io.ReadSeeker
}

func (r livePlainReadSeeker) checkRevoked() error {
	select {
	case <-r.ctx.Done():
		return context.Cause(r.ctx)
	case <-r.cutoff:
		return playback.ErrSessionEvicted
	default:
		return nil
	}
}

func (r livePlainReadSeeker) Read(p []byte) (int, error) {
	if err := r.checkRevoked(); err != nil {
		return 0, err
	}
	return r.ReadSeeker.Read(p)
}

func (r livePlainReadSeeker) Seek(offset int64, whence int) (int64, error) {
	if err := r.checkRevoked(); err != nil {
		return 0, err
	}
	return r.ReadSeeker.Seek(offset, whence)
}

func interruptResponseWritesOnContextDone(ctx context.Context, w http.ResponseWriter) func() {
	return interruptResponseWritesOnContextOrCutoff(ctx, nil, w)
}

func interruptResponseWritesOnContextOrCutoff(ctx context.Context, cutoff <-chan struct{}, w http.ResponseWriter) func() {
	finished := make(chan struct{})
	stopped := make(chan struct{})
	controller := http.NewResponseController(w)
	go func() {
		defer close(stopped)
		select {
		case <-ctx.Done():
			_ = controller.SetWriteDeadline(time.Now())
		case <-cutoff:
			_ = controller.SetWriteDeadline(time.Now())
		case <-finished:
		}
	}()
	return func() {
		close(finished)
		<-stopped
		_ = controller.SetWriteDeadline(time.Time{})
	}
}

func redactMediaPathError(err error, path string) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if path != "" {
		msg = strings.ReplaceAll(msg, path, "[media-path]")
	}
	return msg
}

func (h *Handler) mediaLibrary(ctx context.Context, libraryID store.LibraryID, filter store.LibraryFilter) (store.Library, error) {
	libraries, err := h.store.Libraries(ctx, filter)
	if err != nil {
		return store.Library{}, err
	}
	for _, library := range libraries {
		if library.ID == libraryID {
			return library, nil
		}
	}
	return store.Library{}, errors.New("library unavailable")
}

// logHLSServeFailure records a failed HLS request. A player that disconnects
// mid-request (seek, tab close, quality switch) cancels the request context;
// that is normal client behaviour, so it logs at debug. Real failures stay at
// error so they remain visible to operators.
func logHLSServeFailure(ctx context.Context, err error) {
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		slog.DebugContext(ctx, "hls request ended by client", "error", err.Error())
		return
	}
	slog.ErrorContext(ctx, "hls serve failed", "error", err.Error())
}
