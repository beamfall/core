package offlinepack

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/encderiv"
	"github.com/beamfall/core/internal/store"
)

type deviceRegistration struct {
	publicKey   []byte
	attestation []byte
}

func (s *Service) SetDeviceKeyAttestationVerifier(verifier DeviceKeyAttestationVerifier) {
	s.attester = verifier
}

func (s *Service) SetPackRoot(root string) {
	s.packRoot = root
}

// SweepStaging deletes the encrypted staging files a crashed build left in the
// pack directories. Their keys were never written down, so they are already
// unreadable; the sweep reclaims the space. Call it before any build runs.
func (s *Service) SweepStaging() error {
	if s.packRoot == "" {
		return nil
	}
	return encderiv.SweepStaging(s.packRoot)
}

// SetBuildByteBudget sets the maximum cumulative plaintext bytes in one pack.
// A zero budget restores the fail-closed default.
func (s *Service) SetBuildByteBudget(bytes uint64) {
	if bytes == 0 {
		bytes = DefaultBuildByteBudget
	}
	s.buildByteBudget = bytes
}

// SetPipeTranscoder sets the transcoder used for non-original video qualities
// in an Encrypted Library.
func (s *Service) SetPipeTranscoder(transcode PipeTranscoder) {
	s.pipeTranscode = transcode
}

// SetPipeDurationProbe sets the probe that measures an Encrypted Library
// item's source before its pipe transcode.
func (s *Service) SetPipeDurationProbe(probe PipeDurationProbe) {
	s.pipeProbe = probe
}

// SetTranscoder sets the transcoder used for non-original video qualities.
func (s *Service) SetTranscoder(transcode Transcoder) {
	s.transcode = transcode
}

func (s *Service) RegisterDeviceKey(ctx context.Context, enrollmentID string, publicKey, attestation []byte) error {
	if s.attester == nil {
		return errors.New("offline pack attestation verifier is required")
	}
	if enrollmentID == "" || len(attestation) == 0 {
		return errors.New("offline pack enrollment and attestation are required")
	}
	if _, err := DeviceKID(publicKey); err != nil {
		return err
	}
	if err := s.attester.VerifyDeviceKey(ctx, enrollmentID, publicKey, attestation); err != nil {
		return err
	}
	s.deviceMu.Lock()
	s.devices[enrollmentID] = deviceRegistration{
		publicKey: append([]byte(nil), publicKey...), attestation: append([]byte(nil), attestation...),
	}
	s.deviceMu.Unlock()
	return nil
}

// RegisterResolver registers a TargetResolver for a target kind. Re-registering
// a kind replaces it. The kind string is the opaque target_kind stored on the
// pack row.
func (s *Service) RegisterResolver(kind string, resolver TargetResolver) {
	s.resolvers[kind] = resolver
}

// SetSealed wires the Sealed-Library predicate (ADR-0098 area 2). With it set,
// every pack build and serve-time re-check stamps the caller's Sealed Library
// IDs onto the store read filter, so a Sealed Library's Media is dropped at
// build time and a member sealed AFTER issue is denied at serve time. nil
// disables it (nothing sealed).
func (s *Service) SetSealed(sealed SealedPredicate) {
	s.sealed = sealed
}

// SetSealPending wires the lease-free check used while streaming an Original.
func (s *Service) SetSealPending(pending func(store.LibraryID) bool) {
	s.sealPending = pending
}

// SetScopeReauthorizer wires how a build rebuilds its scope from the current
// Profile policy at each re-check of an Encrypted Library item. Without one,
// a build containing an Encrypted Library item is refused.
func (s *Service) SetScopeReauthorizer(reauthorize ScopeReauthorizer) {
	s.reauthorize = reauthorize
}

// SetEncryptedContent wires encrypted Offline Pack byte reads to libencrypt's
// shared chunked reader, plus the resolver that binds each open to the file's
// immutable object identity. Sequential readahead remains here, at the pack
// consumer, rather than becoming policy in libencrypt.
func (s *Service) SetEncryptedContent(source EncryptedContentSource, encrypted EncryptedPredicate, resolve ObjectContextResolver) {
	s.content = source
	s.encrypted = encrypted
	s.resolveContext = resolve
}

const contentReadaheadSize = 256 * 1024

func (s *Service) openContent(libraryID store.LibraryID, path string) (io.ReadSeekCloser, error) {
	return s.openLibraryContent(libraryID, path, s.isEncrypted(libraryID))
}

func (s *Service) openLibraryContent(libraryID store.LibraryID, path string, encrypted bool) (io.ReadSeekCloser, error) {
	if s.content == nil || !encrypted {
		return os.Open(path) //nolint:gosec // authenticated store-owned media path
	}
	// Fail closed: an encrypted object without a resolvable immutable identity
	// is never served.
	if s.resolveContext == nil {
		return nil, errors.New("encrypted object context resolver is not wired")
	}
	objectClass, immutableObjectID, err := s.resolveContext(libraryID, path)
	if err != nil {
		return nil, err
	}
	reader, err := s.content.OpenDecryptReader(string(libraryID), path, objectClass, immutableObjectID)
	if err != nil {
		return nil, err
	}
	return newReadaheadReadSeekCloser(reader, contentReadaheadSize), nil
}

type readaheadReadSeekCloser struct {
	src io.ReadSeekCloser
	buf *bufio.Reader
}

func newReadaheadReadSeekCloser(src io.ReadSeekCloser, size int) *readaheadReadSeekCloser {
	return &readaheadReadSeekCloser{src: src, buf: bufio.NewReaderSize(src, size)}
}

func (r *readaheadReadSeekCloser) Read(p []byte) (int, error) { return r.buf.Read(p) }

func (r *readaheadReadSeekCloser) Seek(offset int64, whence int) (int64, error) {
	if whence == io.SeekCurrent {
		offset -= int64(r.buf.Buffered())
	}
	position, err := r.src.Seek(offset, whence)
	if err == nil {
		r.buf.Reset(r.src)
	}
	return position, err
}

func (r *readaheadReadSeekCloser) Close() error { return r.src.Close() }

// openPackOriginal lets a pending Seal close the decrypt reader even while a
// read is stalled. Closing only touches the ciphertext file and releases its
// lease, so it can run concurrently with the decoder and its readahead buffer.
func (s *Service) openPackOriginal(ctx context.Context, libraryID store.LibraryID, path string) (io.ReadCloser, error) {
	// The encryption predicate can take the Library lease. Resolve it before
	// opening the reader, since a queued Seal blocks nested shared acquisition.
	encrypted := s.isEncrypted(libraryID)
	src, err := s.openLibraryContent(libraryID, path, encrypted)
	if err != nil || s.sealPending == nil || !encrypted {
		return src, err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	reader := &packOriginalReader{src: src, ctx: ctx, stop: make(chan struct{}), done: make(chan struct{})}
	poll := s.pipePoll
	if poll <= 0 {
		poll = encderiv.DefaultPollInterval
	}
	go func() {
		defer close(reader.done)
		defer cancel(nil)
		defer func() { reader.closeErr = src.Close() }()
		ticker := time.NewTicker(poll)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				reader.interrupted = context.Cause(ctx)
				return
			case <-reader.stop:
				return
			case <-ticker.C:
				if s.sealPending(libraryID) {
					reader.interrupted = fmt.Errorf("offline pack seal stopped: %w", encderiv.ErrRevoked)
					cancel(reader.interrupted)
					return
				}
			}
		}
	}()
	return reader, nil
}

type packOriginalReader struct {
	src         io.Reader
	ctx         context.Context
	stop, done  chan struct{}
	interrupted error
	closeErr    error
}

func (r *packOriginalReader) Read(p []byte) (int, error) {
	if err := context.Cause(r.ctx); err != nil {
		return 0, err
	}
	n, err := r.src.Read(p)
	if cause := context.Cause(r.ctx); cause != nil {
		return 0, cause
	}
	return n, err
}

func (r *packOriginalReader) Close() error {
	close(r.stop)
	<-r.done
	return errors.Join(r.interrupted, r.closeErr)
}

// filter converts a caller scope into the store read policy with the caller's
// currently-Sealed Library IDs stamped on (LibraryFilter.SealedIDs). It
// enumerates the caller's visible Libraries and marks the sealed ones, mirroring
// the Stations chokepoint. When no Sealed predicate is wired the base filter is
// returned unchanged (zero cost). The returned filter feeds every store read so
// the Sealed gate in store.libraryVisible drops sealed Media uniformly.
func (s *Service) filter(ctx context.Context, scope auth.Scope) (store.LibraryFilter, error) {
	base := scope.LibraryFilter()
	if s.sealed == nil {
		return base, nil
	}
	libraries, err := s.store.Libraries(ctx, base)
	if err != nil {
		return store.LibraryFilter{}, err
	}
	var sealedIDs []store.LibraryID
	for _, lib := range libraries {
		if s.sealed(lib.ID) {
			sealedIDs = append(sealedIDs, lib.ID)
		}
	}
	base.SealedIDs = sealedIDs
	return base, nil
}
