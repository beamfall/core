package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// Backup upload grants (CORE-4186). An iOS background URLSession follows a
// redirect without asking its delegate, so a long-lived backup key sent on a
// chunk PUT could be forwarded to wherever a redirect points. Chunk PUTs and
// finalize therefore accept only a grant: a random secret that createBackupUpload
// and getBackupUpload mint for one upload session. A grant is bound to that
// session's Library, Profile and upload ID and to the scoped key that minted
// it, expires after backupUploadGrantLifetime (or with its session, whichever
// is first), and dies when the session is finalized or cancelled. Only the
// SHA-256 of the secret is held, in memory: a restart drops every grant and
// the client mints a fresh one with getBackupUpload. The secret is never
// logged or echoed in an error.
const (
	backupUploadGrantHeader = "X-Beamfall-Upload-Grant"
	// backupUploadGrantLifetime matches backupUploadReadDeadline, so a grant
	// read at the start of a chunk outlives the slowest permitted chunk body.
	backupUploadGrantLifetime = 15 * time.Minute
	// backupUploadGrantsPerUpload bounds the live grants of one session; minting
	// another evicts the one closest to expiry.
	backupUploadGrantsPerUpload = 4
	// backupUploadGrantsMax bounds the whole registry after expired grants are
	// swept. The store caps open sessions per Profile, so reaching it means
	// abuse; minting then fails rather than evicting another session's grant.
	backupUploadGrantsMax = 4096
)

var errBackupUploadGrantsFull = errors.New("too many live backup upload grants")

type backupUploadGrantBinding struct {
	libraryID store.LibraryID
	profileID store.ProfileID
	uploadID  string
	apiKeyID  string
	expires   time.Time
}

func (b backupUploadGrantBinding) sameSession(other backupUploadGrantBinding) bool {
	return b.libraryID == other.libraryID && b.profileID == other.profileID && b.uploadID == other.uploadID
}

type backupUploadGrants struct {
	mu     sync.Mutex
	now    func() time.Time
	byHash map[[sha256.Size]byte]backupUploadGrantBinding
}

func newBackupUploadGrants(now func() time.Time) *backupUploadGrants {
	return &backupUploadGrants{now: now, byHash: make(map[[sha256.Size]byte]backupUploadGrantBinding)}
}

// v1BackupUploadGrant is the wire shape of a minted grant.
type v1BackupUploadGrant struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// issue mints a grant for binding's session that expires after the grant
// lifetime or at sessionExpires, whichever is first.
func (g *backupUploadGrants) issue(binding backupUploadGrantBinding, sessionExpires time.Time) (*v1BackupUploadGrant, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	expires := now.Add(backupUploadGrantLifetime)
	if !sessionExpires.IsZero() && sessionExpires.Before(expires) {
		expires = sessionExpires
	}
	expires = expires.UTC().Truncate(time.Millisecond)
	if !expires.After(now) {
		return nil, store.ErrBackupUploadNotFound
	}
	binding.expires = expires
	g.sweepLocked(now)
	g.evictForSessionLocked(binding)
	if len(g.byHash) >= backupUploadGrantsMax {
		return nil, errBackupUploadGrantsFull
	}
	g.byHash[sha256.Sum256(secret[:])] = binding
	return &v1BackupUploadGrant{Token: base64.RawURLEncoding.EncodeToString(secret[:]), ExpiresAt: expires}, nil
}

// redeem returns the binding of a live grant for this Library and upload ID.
// Any other session, an expired grant, or an unknown token answers false.
func (g *backupUploadGrants) redeem(token string, libraryID store.LibraryID, uploadID string) (backupUploadGrantBinding, bool) {
	secret, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(secret) != 32 {
		return backupUploadGrantBinding{}, false
	}
	hash := sha256.Sum256(secret)
	g.mu.Lock()
	defer g.mu.Unlock()
	binding, ok := g.byHash[hash]
	if !ok {
		return backupUploadGrantBinding{}, false
	}
	if !g.now().Before(binding.expires) {
		delete(g.byHash, hash)
		return backupUploadGrantBinding{}, false
	}
	if binding.libraryID != libraryID || binding.uploadID != uploadID {
		return backupUploadGrantBinding{}, false
	}
	return binding, true
}

// revokeSession drops every grant for one upload session.
func (g *backupUploadGrants) revokeSession(libraryID store.LibraryID, profileID store.ProfileID, uploadID string) {
	session := backupUploadGrantBinding{libraryID: libraryID, profileID: profileID, uploadID: uploadID}
	g.mu.Lock()
	defer g.mu.Unlock()
	for hash, binding := range g.byHash {
		if binding.sameSession(session) {
			delete(g.byHash, hash)
		}
	}
}

func (g *backupUploadGrants) sweepLocked(now time.Time) {
	for hash, binding := range g.byHash {
		if !now.Before(binding.expires) {
			delete(g.byHash, hash)
		}
	}
}

func (g *backupUploadGrants) evictForSessionLocked(session backupUploadGrantBinding) {
	for {
		var oldest [sha256.Size]byte
		var oldestExpires time.Time
		count := 0
		for hash, binding := range g.byHash {
			if !binding.sameSession(session) {
				continue
			}
			if count == 0 || binding.expires.Before(oldestExpires) {
				oldest, oldestExpires = hash, binding.expires
			}
			count++
		}
		if count < backupUploadGrantsPerUpload {
			return
		}
		delete(g.byHash, oldest)
	}
}

// issueBackupUploadGrant mints a grant for an open session. A complete session
// takes no more chunks, so it gets none.
func (s *Server) issueBackupUploadGrant(scope auth.Scope, session store.BackupUploadSession) (*v1BackupUploadGrant, error) {
	if session.ID == "" || session.Complete {
		return nil, nil
	}
	return s.uploadGrants.issue(backupUploadGrantBinding{
		libraryID: session.LibraryID,
		profileID: scope.ProfileID,
		uploadID:  session.ID,
		apiKeyID:  scope.APIKeyID,
	}, session.ExpiresAt)
}

// v1BackupUploadGrantScope authenticates a chunk PUT or finalize by its upload
// grant alone; an Authorization header is not consulted. The grant must be live
// and bound to the path's Library and upload ID, and the scoped key that minted
// it must still resolve to a backup-scope key of the same Profile that can see
// the Library.
func (s *Server) v1BackupUploadGrantScope(w http.ResponseWriter, r *http.Request) (auth.Scope, store.LibraryID, bool) {
	if s.v1 == nil {
		writeError(w, r, http.StatusServiceUnavailable, "backup ingest unavailable")
		return auth.Scope{}, "", false
	}
	token := strings.TrimSpace(r.Header.Get(backupUploadGrantHeader))
	if token == "" {
		writeError(w, r, http.StatusUnauthorized, backupUploadGrantHeader+" is required")
		return auth.Scope{}, "", false
	}
	libraryID := store.LibraryID(strings.TrimSpace(r.PathValue("libraryID")))
	binding, ok := s.uploadGrants.redeem(token, libraryID, r.PathValue("uploadID"))
	if !ok {
		writeError(w, r, http.StatusUnauthorized, "invalid upload grant")
		return auth.Scope{}, "", false
	}
	scope, err := s.auth.ScopeFromScopedKeyID(r.Context(), binding.apiKeyID)
	if err != nil {
		writeScopeError(w, r, err, "invalid upload grant")
		return auth.Scope{}, "", false
	}
	if !scope.HasAPIScope(store.ScopeBackup) || scope.ProfileID == "" || scope.ProfileID != binding.profileID {
		writeError(w, r, http.StatusUnauthorized, "invalid upload grant")
		return auth.Scope{}, "", false
	}
	if !s.v1BackupLibraryAllowed(w, r, scope, libraryID) {
		return auth.Scope{}, "", false
	}
	return scope, libraryID, true
}

// backupUploadPathCanonical reports whether a request path is safe to hand to
// the mux. The mux answers a non-canonical path (a "//", "." or ".." segment)
// with a 301 to the cleaned path, and a client that follows it would resend
// its credential; backup upload routes never redirect (CORE-4186), so such a
// path under /v1/backups/ is refused instead.
func backupUploadPathCanonical(r *http.Request) bool {
	for _, p := range []string{r.URL.Path, r.URL.EscapedPath()} {
		cleaned := path.Clean(p)
		if !strings.HasPrefix(p, "/v1/backups/") && !strings.HasPrefix(cleaned, "/v1/backups/") {
			continue
		}
		if cleaned != p {
			return false
		}
	}
	return true
}
