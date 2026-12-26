package offlinepack

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/encderiv"
	"github.com/beamfall/core/internal/playerspec"
	"github.com/beamfall/core/internal/store"
)

type deviceRegistration struct {
	publicKey   []byte
	attestation []byte
}

func (s *Service) SetDeviceKeyAttestationVerifier(verifier DeviceKeyAttestationVerifier) {
	s.attester = verifier
}

// PlayerSpecResolver resolves an item's Player Spec for its manifest entry,
// without the user layer (ADR-0246 §4.3). It must not fail.
type PlayerSpecResolver func(ctx context.Context, scope auth.Scope, media store.Media) playerspec.OfflineSpec

// SetPlayerSpecResolver wires Player Spec resolution for manifests. Without
// one, manifests carry no player_spec even for a client that accepts it.
func (s *Service) SetPlayerSpecResolver(resolve PlayerSpecResolver) {
	s.playerSpecs = resolve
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
	if err := encderiv.SweepStaging(s.packRoot); err != nil {
		return err
	}
	if err := s.sweepStageDirs(); err != nil {
		return err
	}
	if s.store == nil {
		return nil
	}
	return s.sweepTerminalPackFiles(context.Background())
}

// stageDirPrefix names a build attempt's private staging directory under the
// pack root (see BuildPack). A crash leaves one behind with its transcodes.
const stageDirPrefix = ".stage-"

// sweepStageDirs removes the staging directories a crashed build left directly
// under the pack root. It works through an os.Root so a symlink cannot point
// the removal outside the pack root.
func (s *Service) sweepStageDirs() error {
	root, err := os.OpenRoot(s.packRoot)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), stageDirPrefix) {
			continue
		}
		if err := root.RemoveAll(entry.Name()); err != nil {
			errs = append(errs, fmt.Errorf("sweep offline pack staging %s: %w", entry.Name(), err))
		}
	}
	return errors.Join(errs...)
}

// orphanPackDirGrace is how long a pack directory with no catalog row and no
// live build job must sit untouched before the sweep treats it as an orphan.
// It covers the window between a build creating its directory and sealing the
// row, so a slow sync build is never swept from under itself.
const orphanPackDirGrace = 24 * time.Hour

// sweepTerminalPackFiles retries reclamation for every expired or revoked
// pack still on disk, finishes the directory removals owed to erased
// Profiles, and reclaims stale orphans: a directory with no pack row, no
// pending build row and no live build job that has not been touched for
// orphanPackDirGrace. A younger uncataloged directory may belong to an
// in-flight build and is left alone.
func (s *Service) sweepTerminalPackFiles(ctx context.Context) error {
	if s.packRoot == "" {
		return nil
	}
	root, err := os.OpenRoot(s.packRoot)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	cleanupErr := s.sweepPendingPackRemovals(ctx, root)
	dir, err := root.Open(".")
	if err != nil {
		return errors.Join(cleanupErr, err)
	}
	defer dir.Close()

	const cleanupBatch = 256
	var live map[store.OfflinePackID]bool
	for {
		if err := ctx.Err(); err != nil {
			return errors.Join(cleanupErr, err)
		}
		entries, readErr := dir.ReadDir(cleanupBatch)
		ids := make([]store.OfflinePackID, 0, len(entries))
		modified := make(map[store.OfflinePackID]time.Time, len(entries))
		for _, entry := range entries {
			id := store.OfflinePackID(entry.Name())
			if entry.IsDir() && ValidPackID(id) {
				ids = append(ids, id)
				if info, infoErr := entry.Info(); infoErr == nil {
					modified[id] = info.ModTime()
				}
			}
		}
		terminal, err := s.store.TerminalOfflinePackIDs(ctx, ids)
		if err != nil {
			return errors.Join(cleanupErr, err)
		}
		for _, id := range terminal {
			if err := root.RemoveAll(string(id)); err != nil {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("reclaim offline pack %s: %w", id, err))
			}
		}
		uncataloged, err := s.store.UncatalogedOfflinePackIDs(ctx, ids)
		if err != nil {
			return errors.Join(cleanupErr, err)
		}
		for _, id := range uncataloged {
			touched, ok := modified[id]
			if !ok || s.now().Sub(touched) < orphanPackDirGrace {
				continue
			}
			if live == nil {
				if live, err = s.liveBuildPackIDs(ctx); err != nil {
					return errors.Join(cleanupErr, err)
				}
			}
			if live[id] {
				continue
			}
			if err := root.RemoveAll(string(id)); err != nil {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("reclaim orphan offline pack %s: %w", id, err))
			}
		}
		if errors.Is(readErr, io.EOF) {
			return cleanupErr
		}
		if readErr != nil {
			return errors.Join(cleanupErr, readErr)
		}
	}
}

// sweepPendingPackRemovals removes the directories of packs whose Profile was
// erased. The store queued each ID in the erasing transaction; a row is
// cleared only after its directory is gone, so a failure retries next sweep.
func (s *Service) sweepPendingPackRemovals(ctx context.Context, root *os.Root) error {
	pending, err := s.store.PendingOfflinePackRemovals(ctx)
	if err != nil {
		return err
	}
	var errs []error
	done := make([]store.OfflinePackID, 0, len(pending))
	for _, id := range pending {
		if ValidPackID(id) {
			if err := root.RemoveAll(string(id)); err != nil {
				errs = append(errs, fmt.Errorf("remove erased offline pack %s: %w", id, err))
				continue
			}
		}
		done = append(done, id)
	}
	if err := s.store.ClearOfflinePackRemovals(ctx, done); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// liveBuildPackIDs names every pack ID a queued, running or yielded build job
// may still write under.
func (s *Service) liveBuildPackIDs(ctx context.Context) (map[store.OfflinePackID]bool, error) {
	liveJobs, err := s.store.ListJobs(ctx, store.JobStatusQueued, store.JobStatusRunning, store.JobStatusYielded)
	if err != nil {
		return nil, err
	}
	live := make(map[store.OfflinePackID]bool)
	for _, job := range liveJobs {
		if job.Kind != BuildJobKind {
			continue
		}
		var payload BuildJobPayload
		if json.Unmarshal(job.Payload, &payload) != nil {
			continue
		}
		live[payload.PackID] = true
		live[payload.ResultPackID] = true
	}
	return live, nil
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

// SetQualityKbps sets the bitrate ceiling of each reduced quality's transcode
// preset, which Estimate sizes transcoded video items by.
func (s *Service) SetQualityKbps(rate QualityKbps) {
	s.qualityKbps = rate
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

// SetSealPending wires the lease-free check used while opening and streaming
// an encrypted source.
func (s *Service) SetSealPending(pending func(store.LibraryID) bool) {
	s.sealPending = pending
}

// SetCommitWhileUnsealed wires the Seal guard held through pack publication.
func (s *Service) SetCommitWhileUnsealed(commit func([]string, func() error) error) {
	s.commitUnsealed = commit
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

func (s *Service) openBuildContent(ctx context.Context, libraryID store.LibraryID, path string, encrypted bool) (io.ReadSeekCloser, error) {
	// Resolve encryption before opening the reader. A queued Seal blocks any
	// nested shared lease acquisition.
	if !encrypted && !s.isEncrypted(libraryID) {
		return os.Open(path) //nolint:gosec // authenticated store-owned media path
	}
	if s.content == nil {
		return nil, errors.New("encrypted content source is not wired")
	}
	if s.sealPending != nil && s.sealPending(libraryID) {
		return nil, encryptedBuildRevoked()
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
	if s.sealPending == nil {
		return s.openEncryptedReader(ctx, libraryID, path, objectClass, immutableObjectID)
	}

	// Watch before opening: the decrypt lease is already held when the
	// ciphertext header and final frame are first read.
	ctx, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	poll := s.pipePoll
	if poll <= 0 {
		poll = encderiv.DefaultPollInterval
	}
	go func() {
		defer close(done)
		ticker := time.NewTicker(poll)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if s.sealPending(libraryID) {
					cancel(encryptedBuildRevoked())
					return
				}
			}
		}
	}()
	src, err := s.openEncryptedReader(ctx, libraryID, path, objectClass, immutableObjectID)
	if cause := context.Cause(ctx); cause != nil {
		if src != nil {
			_ = src.Close()
		}
		err = cause
	}
	if err != nil {
		cancel(nil)
		<-done
		return nil, err
	}
	return &packContentReader{ReadSeekCloser: src, ctx: ctx, cancel: cancel, done: done}, nil
}

func encryptedBuildRevoked() error {
	return fmt.Errorf("offline pack seal stopped: %w", encderiv.ErrRevoked)
}

func (s *Service) openEncryptedReader(ctx context.Context, libraryID store.LibraryID, path, objectClass, immutableObjectID string) (io.ReadSeekCloser, error) {
	reader, err := s.content.OpenDecryptReader(ctx, string(libraryID), path, objectClass, immutableObjectID)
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

type packContentReader struct {
	io.ReadSeekCloser
	ctx    context.Context
	cancel context.CancelCauseFunc
	done   <-chan struct{}
}

func (r *packContentReader) Read(p []byte) (int, error) {
	if err := context.Cause(r.ctx); err != nil {
		return 0, err
	}
	n, err := r.ReadSeekCloser.Read(p)
	if cause := context.Cause(r.ctx); cause != nil {
		return 0, cause
	}
	return n, err
}

func (r *packContentReader) Close() error {
	cause := context.Cause(r.ctx)
	r.cancel(nil)
	<-r.done
	return errors.Join(cause, r.ReadSeekCloser.Close())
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
