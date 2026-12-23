package offlinepack

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

const (
	DownloadGrantHeader         = "X-Beamfall-Pack-Download-Grant"
	downloadGrantLifetime       = 20 * time.Minute
	downloadGrantAuditOperation = "http:GET /api/pack/content/ download grant"
	// downloadLeaseIssueOperation and downloadLeaseCompleteOperation bracket a
	// lease: issue at POST /api/pack/transfer, complete when the final byte of
	// the Part has been delivered.
	downloadLeaseIssueOperation    = "http:POST /api/pack/transfer lease issue"
	downloadLeaseCompleteOperation = "http:GET /api/pack/content/ lease complete"
	// downloadLeaseByteCapFactor bounds the bytes one lease may deliver to a
	// multiple of the Part's size, which covers resumes that overlap.
	downloadLeaseByteCapFactor = 2
	downloadGrantIssueBurst    = 8
)

// The Session cap in the catalog bounds outstanding credentials across
// restarts. This short window limits work before any pack reads.
func (s *Service) allowDownloadGrantIssue(sessionID store.SessionID, now time.Time) bool {
	s.downloadGrantMu.Lock()
	defer s.downloadGrantMu.Unlock()
	if !now.Before(s.downloadGrantWindow) {
		s.downloadGrantWindow = now.Add(time.Second)
		s.downloadGrantAttempts = make(map[store.SessionID]int)
	}
	if s.downloadGrantAttempts[sessionID] >= downloadGrantIssueBurst {
		return false
	}
	s.downloadGrantAttempts[sessionID]++
	return true
}

func (s *Service) IssueDownloadGrant(ctx context.Context, scope auth.Scope, target store.OfflinePackDownloadTarget) (string, time.Time, error) {
	if !scope.IsEnrolledDeviceSession() {
		return "", time.Time{}, ErrPackNotServable
	}
	if !s.allowDownloadGrantIssue(scope.SessionID, s.now()) {
		return "", time.Time{}, store.ErrOfflinePackDownloadThrottled
	}
	pack, err := s.store.OfflinePackByID(ctx, target.PackID, scope.ProfileID)
	if err != nil {
		return "", time.Time{}, err
	}
	if !s.servable(pack) || !pack.DeviceAttested || pack.DeviceEnrollmentID != string(scope.DeviceID) {
		return "", time.Time{}, ErrPackNotServable
	}
	content, err := s.livePackItems(ctx, pack, scope)
	switch err {
	case nil:
	case errPackRequiresReveal, errPackSealed:
		return "", time.Time{}, ErrPackNotServable
	case errPackMediaUnavailable:
		return "", time.Time{}, store.ErrOfflinePackNotFound
	default:
		return "", time.Time{}, err
	}
	if packPart(content.items, target).MediaID == "" {
		return "", time.Time{}, store.ErrOfflinePackNotFound
	}
	now := s.now()
	expires := now.Add(downloadGrantLifetime)
	if !scope.ExpiresAt.IsZero() && scope.ExpiresAt.Before(expires) {
		expires = scope.ExpiresAt
	}
	if pack.ExpiresAt != nil && pack.ExpiresAt.Before(expires) {
		expires = *pack.ExpiresAt
	}
	expires = expires.UTC().Truncate(time.Millisecond)
	if !expires.After(now) {
		return "", time.Time{}, ErrPackNotServable
	}

	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", time.Time{}, err
	}
	binding := store.OfflinePackDownloadBinding{
		OfflinePackDownloadTarget: target, SessionID: scope.SessionID, ProfileID: scope.ProfileID,
		DeviceID: scope.DeviceID, ManifestRevision: pack.ManifestRevision,
	}
	created, err := s.store.CreateOfflinePackDownloadGrant(ctx, sha256.Sum256(secret[:]), binding, content.libraries, now, expires)
	if err != nil {
		return "", time.Time{}, err
	}
	if !created {
		return "", time.Time{}, ErrPackNotServable
	}
	return base64.RawURLEncoding.EncodeToString(secret[:]), expires, nil
}

type downloadAuthorization struct {
	pack    store.OfflinePack
	items   []store.OfflinePackItem
	binding store.OfflinePackDownloadBinding
	hash    [sha256.Size]byte
}

func (h *HTTPHandlers) authorizeDownload(w http.ResponseWriter, r *http.Request, values []string, target store.OfflinePackDownloadTarget) (downloadAuthorization, bool) {
	deny := func(status int, message string) (downloadAuthorization, bool) {
		http.Error(w, message, status)
		return downloadAuthorization{}, false
	}
	if len(values) != 1 || len(values[0]) != base64.RawURLEncoding.EncodedLen(32) || h.auth == nil {
		return deny(http.StatusUnauthorized, "invalid offline pack grant")
	}
	secret, err := decodeCanonicalRawURL(values[0])
	if err != nil {
		return deny(http.StatusUnauthorized, "invalid offline pack grant")
	}
	ctx := r.Context()
	hash := sha256.Sum256(secret)
	binding, err := h.svc.store.OfflinePackDownloadGrantBinding(ctx, hash, target, h.svc.now())
	if err != nil {
		return deny(http.StatusInternalServerError, "offline pack unavailable")
	}
	if binding.SessionID == "" {
		return deny(http.StatusUnauthorized, "invalid offline pack grant")
	}

	scope, err := h.auth.Scope(ctx, binding.SessionID)
	if err != nil {
		bound := auth.SessionBinding{SessionID: binding.SessionID, ProfileID: binding.ProfileID, DeviceID: binding.DeviceID}
		if auth.AccessScheduleReasonVisible(err, &bound) {
			w.Header().Set(auth.DenialReasonHeader, auth.DenialReasonAccessScheduleEnded)
			return deny(http.StatusForbidden, "access schedule ended")
		}
		if auth.AccessScheduleEnded(err) || errors.Is(err, store.ErrSessionNotFound) ||
			errors.Is(err, store.ErrSessionExpired) || errors.Is(err, store.ErrSessionProfileMismatch) ||
			errors.Is(err, store.ErrDeviceRevoked) || errors.Is(err, store.ErrDeviceNotFound) ||
			errors.Is(err, store.ErrProfileDisabled) || errors.Is(err, store.ValidationError("profile not found")) {
			return deny(http.StatusUnauthorized, "invalid offline pack grant")
		}
		return deny(http.StatusInternalServerError, "offline pack unavailable")
	}
	if !scope.IsEnrolledDeviceSession() || scope.ProfileID != binding.ProfileID || scope.DeviceID != binding.DeviceID {
		return deny(http.StatusUnauthorized, "invalid offline pack grant")
	}
	pack, err := h.svc.store.OfflinePackByID(ctx, target.PackID, scope.ProfileID)
	if errors.Is(err, store.ErrOfflinePackNotFound) {
		return deny(http.StatusUnauthorized, "invalid offline pack grant")
	}
	if err != nil {
		return deny(http.StatusInternalServerError, "offline pack unavailable")
	}
	if !h.svc.servable(pack) || pack.ManifestRevision != binding.ManifestRevision ||
		!pack.DeviceAttested || pack.DeviceEnrollmentID != string(scope.DeviceID) {
		return deny(http.StatusUnauthorized, "invalid offline pack grant")
	}
	content, err := h.svc.livePackItems(ctx, pack, scope)
	if err != nil {
		return deny(packContentStatus(err))
	}
	binding.RequiresReveal = content.requiresReveal
	return downloadAuthorization{pack: pack, items: content.items, binding: binding, hash: hash}, true
}

// downloadLease is the in-memory accounting for one grant. The grant row in the
// store is the credential; the lease only meters it. Losing it on restart
// resets the byte meter, never widens what the grant may reach.
type downloadLease struct {
	mu      sync.Mutex
	started bool
	served  int64
	seen    time.Time
}

type downloadLeases struct {
	mu     sync.Mutex
	leases map[[sha256.Size]byte]*downloadLease
}

func (l *downloadLeases) lease(hash [sha256.Size]byte, now time.Time) *downloadLease {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.leases == nil {
		l.leases = map[[sha256.Size]byte]*downloadLease{}
	}
	for key, lease := range l.leases {
		if now.Sub(lease.seen) > downloadGrantLifetime+time.Minute {
			delete(l.leases, key)
		}
	}
	lease := l.leases[hash]
	if lease == nil {
		lease = &downloadLease{seen: now}
		l.leases[hash] = lease
	}
	return lease
}

func (l *downloadLeases) drop(hash [sha256.Size]byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.leases, hash)
}

// begin audits the lease's first byte request, once, before any byte is sent.
// An audit failure leaves the lease unstarted so a retry audits again.
func (h *HTTPHandlers) beginLease(ctx context.Context, lease *downloadLease, binding store.OfflinePackDownloadBinding) error {
	lease.mu.Lock()
	defer lease.mu.Unlock()
	if lease.started {
		return nil
	}
	if err := h.recordLeaseAudit(ctx, binding, downloadGrantAuditOperation, AuditSuccess); err != nil {
		return err
	}
	lease.started = true
	return nil
}

func (h *HTTPHandlers) recordLeaseAudit(ctx context.Context, binding store.OfflinePackDownloadBinding, operation string, outcome AuditOutcome) error {
	return h.audit.RecordAudit(ctx, AuditRecord{
		Actor: AuditActor{
			Authenticated: true, SessionID: string(binding.SessionID),
			DeviceID: string(binding.DeviceID), ProfileID: string(binding.ProfileID),
		},
		Operation: operation,
		Outcome:   outcome,
		PackID:    string(binding.PackID),
		At:        h.svc.now(),
	})
}

// leaseWriter meters the bytes a lease delivers and refuses to exceed its cap.
type leaseWriter struct {
	http.ResponseWriter
	lease   *downloadLease
	limit   int64
	status  int
	written int64
	failed  bool
}

func (w *leaseWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *leaseWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.lease.mu.Lock()
	room := w.limit - w.lease.served
	if room < 0 {
		room = 0
	}
	capped := int64(len(p)) > room
	if capped {
		p = p[:room]
	}
	w.lease.served += int64(len(p))
	w.lease.mu.Unlock()
	n, err := w.ResponseWriter.Write(p)
	w.written += int64(n)
	if err == nil && capped {
		err = errLeaseByteCap
	}
	if err != nil {
		w.failed = true
	}
	return n, err
}

func (w *leaseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *leaseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

var errLeaseByteCap = errors.New("offline pack lease byte cap reached")

// deliveredFinalByte reports whether the response just served ended at the
// last byte of a size-byte Part, with every promised byte written.
func (w *leaseWriter) deliveredFinalByte(size int64) bool {
	if w.failed || size <= 0 {
		return false
	}
	switch w.status {
	case http.StatusOK:
		return w.written == size
	case http.StatusPartialContent:
		var first, last, total int64
		if _, err := fmt.Sscanf(w.Header().Get("Content-Range"), "bytes %d-%d/%d", &first, &last, &total); err != nil {
			return false // multipart or unparsable: not a completion
		}
		return total == size && last == size-1 && w.written == last-first+1
	}
	return false
}

// completeLease audits a finished Part and spends the lease: a grant has no use
// once its Part has been delivered, and the catalog caps outstanding grants.
func (h *HTTPHandlers) completeLease(ctx context.Context, download downloadAuthorization) {
	ctx = context.WithoutCancel(ctx)
	_ = h.recordLeaseAudit(ctx, download.binding, downloadLeaseCompleteOperation, AuditSuccess)
	_, _ = h.svc.store.ConsumeOfflinePackDownloadGrant(ctx, download.hash, download.binding, h.svc.now())
	h.leases.drop(download.hash)
}

// IssueTransferGrant mints a download grant for target and returns it in the
// self-describing form served at GET /api/pack/transfer/<grant>: the 43
// character secret followed by the base64url target. The secret alone is the
// credential; the suffix only names which Part it was minted for, and the
// store still binds the secret to that exact Part.
func (s *Service) IssueTransferGrant(ctx context.Context, scope auth.Scope, target store.OfflinePackDownloadTarget) (string, time.Time, error) {
	secret, expires, err := s.IssueDownloadGrant(ctx, scope, target)
	if err != nil {
		return "", time.Time{}, err
	}
	return secret + encodeTransferTarget(target), expires, nil
}

func encodeTransferTarget(target store.OfflinePackDownloadTarget) string {
	text := fmt.Sprintf("%s\x00%s\x00%d", target.PackID, target.MediaID, target.PartOrdinal)
	return base64.RawURLEncoding.EncodeToString([]byte(text))
}

const downloadGrantSecretLength = 43 // base64.RawURLEncoding.EncodedLen(32)

// parseTransferGrant splits a transfer grant into its secret and target.
func parseTransferGrant(grant string) (string, store.OfflinePackDownloadTarget, bool) {
	if len(grant) <= downloadGrantSecretLength || len(grant) > 512 {
		return "", store.OfflinePackDownloadTarget{}, false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(grant[downloadGrantSecretLength:])
	if err != nil {
		return "", store.OfflinePackDownloadTarget{}, false
	}
	parts := strings.Split(string(raw), "\x00")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" {
		return "", store.OfflinePackDownloadTarget{}, false
	}
	ordinal, err := strconv.Atoi(parts[2])
	if err != nil || ordinal < 0 || strconv.Itoa(ordinal) != parts[2] {
		return "", store.OfflinePackDownloadTarget{}, false
	}
	return grant[:downloadGrantSecretLength], store.OfflinePackDownloadTarget{
		PackID: store.OfflinePackID(parts[0]), MediaID: store.MediaID(parts[1]), PartOrdinal: ordinal,
	}, true
}
