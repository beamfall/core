package offlinepack

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/encderiv"
	"github.com/beamfall/core/internal/playerspec"
	"github.com/beamfall/core/internal/store"
)

// Revoke moves a pack to the revoked terminal state. The serving layer then
// denies further bytes/key material for it.
func (s *Service) Revoke(ctx context.Context, id store.OfflinePackID, profileID store.ProfileID) (store.OfflinePack, error) {
	pack, err := s.store.RevokeOfflinePack(ctx, id, profileID, s.now())
	if err == nil {
		_ = s.removePackDirs(id)
	}
	return pack, err
}

// ExpireDue runs the eviction/expiry sweep, returning the count expired.
func (s *Service) ExpireDue(ctx context.Context) (int, error) {
	expired, err := s.store.ExpireOfflinePacks(ctx, s.now())
	if err != nil {
		return expired, err
	}
	invalidated, err := s.invalidateOrphanedPacks(ctx)
	if err != nil {
		return expired, err
	}
	return expired + invalidated, s.sweepTerminalPackFiles(ctx)
}

// invalidateOrphanedPacks retires the live packs of a revoked Device or a
// disabled Profile that no revoke path reached, bumping the generation and
// removing the files, so status reads destroy and the bytes are reclaimed.
func (s *Service) invalidateOrphanedPacks(ctx context.Context) (int, error) {
	owed, err := s.store.OfflinePacksOwedInvalidation(ctx)
	if err != nil {
		return 0, err
	}
	var errs []error
	retired := 0
	for _, item := range owed {
		if _, err := s.Invalidate(ctx, item.ID, item.Generation); err != nil {
			if !errors.Is(err, store.ErrOfflinePackNotFound) {
				errs = append(errs, err)
			}
			continue
		}
		retired++
	}
	return retired, errors.Join(errs...)
}

// HandleExpireJob executes the ADR-0013 Offline Pack expiry/eviction sweep.
func (s *Service) HandleExpireJob(ctx context.Context) (int, error) {
	return s.ExpireDue(ctx)
}

// SyncProgress records client reconnect progress against a caller-owned pack.
func (s *Service) SyncProgress(ctx context.Context, id store.OfflinePackID, profileID store.ProfileID, bytesReady, bytesTotal int64) (store.OfflinePack, error) {
	pack, err := s.store.OfflinePackByID(ctx, id, profileID)
	if err != nil {
		return store.OfflinePack{}, err
	}
	if bytesTotal < bytesReady {
		bytesTotal = bytesReady
	}
	return s.store.SetOfflinePackProgress(ctx, pack.ID, bytesReady, bytesTotal, s.now())
}

// Pack returns a caller-owned pack.
func (s *Service) Pack(ctx context.Context, id store.OfflinePackID, profileID store.ProfileID) (store.OfflinePack, error) {
	return s.store.OfflinePackByID(ctx, id, profileID)
}

// Packs lists the caller's packs.
func (s *Service) Packs(ctx context.Context, profileID store.ProfileID) ([]store.OfflinePack, error) {
	return s.store.OfflinePacksForProfile(ctx, profileID)
}

// PackList reads the caller's pending builds, packs and owner's pack
// generation as one snapshot (CORE-3620, C9 and W3).
func (s *Service) PackList(ctx context.Context, profileID store.ProfileID) (store.OfflinePackList, error) {
	return s.store.OfflinePackListForProfile(ctx, profileID)
}

// IssuePackGrant creates or refreshes the distinct Offline Pack credential.
// Sequence allocation is durable and monotonic; clients never mint, extend, or
// re-scope this envelope.
func (s *Service) IssuePackGrant(ctx context.Context, scope auth.Scope, id store.OfflinePackID) (string, error) {
	if s.authority == nil {
		return "", errors.New("offline pack authority is required")
	}
	// Another Device of the same Profile lists this pack (C9) but must not
	// renew it: refuse before the sequence advances, so its read writes
	// nothing to a pack it does not hold (CORE-3620).
	owned, err := s.store.OfflinePackByID(ctx, id, scope.ProfileID)
	if err != nil {
		return "", err
	}
	if owned.DeviceEnrollmentID != string(scope.DeviceID) {
		return "", ErrPackNotServable
	}
	now := s.now().UTC()
	pack, err := s.store.NextOfflinePackGrantSequence(ctx, id, scope.ProfileID, now)
	if err != nil {
		return "", err
	}
	if !s.servable(pack) || pack.DeviceEnrollmentID != string(scope.DeviceID) || !pack.DeviceAttested {
		return "", ErrPackNotServable
	}
	jti, err := NewJTI()
	if err != nil {
		return "", err
	}
	libraryIDs := make([]string, len(pack.LibraryIDs))
	for i := range pack.LibraryIDs {
		libraryIDs[i] = string(pack.LibraryIDs[i])
	}
	expiry := now.Add(GrantLifetime)
	if pack.ExpiresAt != nil && pack.ExpiresAt.Before(expiry) {
		expiry = *pack.ExpiresAt
	}
	return s.authority.SignGrant(GrantClaims{
		V: 1, Iss: s.authority.Issuer(), Aud: OfflinePackAudience, JTI: jti,
		Seq: pack.GrantSequence, PackID: string(pack.ID), ProfileID: string(pack.ProfileID),
		LibraryIDs: libraryIDs, DeviceEnrollmentID: pack.DeviceEnrollmentID,
		DeviceKeyThumbprint: pack.DeviceKeyThumbprint, ManifestRevision: pack.ManifestRevision,
		ManifestSHA256: pack.ManifestSHA256, Rights: []string{OfflinePlayRight},
		Iat: now.Unix(), Nbf: now.Unix(), Exp: expiry.Unix(), Rev: packRevocations(pack),
	})
}

func (s *Service) IssueStatus(ctx context.Context, scope auth.Scope, id store.OfflinePackID) (string, error) {
	if s.authority == nil {
		return "", errors.New("offline pack authority is required")
	}
	pack, err := s.store.OfflinePackByID(ctx, id, scope.ProfileID)
	if err != nil {
		return "", err
	}
	if pack.DeviceEnrollmentID != string(scope.DeviceID) {
		return "", ErrPackNotServable
	}
	state := protocolState(pack.State)
	destroy := state == "revoked" || state == "expired" || packInvalidated(pack)
	return s.authority.SignStatus(StatusClaims{
		V: 1, Iss: s.authority.Issuer(), Aud: OfflinePackAudience,
		PackID: string(pack.ID), DeviceEnrollmentID: pack.DeviceEnrollmentID,
		ManifestRevision: pack.ManifestRevision, ServerTime: s.now().UTC().Unix(),
		State: state, Rev: packRevocations(pack), Destroy: destroy,
	})
}

func (s *Service) Invalidate(ctx context.Context, id store.OfflinePackID, generation store.OfflinePackGeneration) (store.OfflinePack, error) {
	pack, err := s.store.BumpOfflinePackGeneration(ctx, id, generation, s.now())
	if err == nil {
		_ = s.removePackDirs(id)
	}
	return pack, err
}

// InvalidateDevice bumps rev_enrollment on every live pack sealed to deviceID
// and reclaims their on-disk directories through an os.Root (CORE-5052).
func (s *Service) InvalidateDevice(ctx context.Context, deviceID store.DeviceID) error {
	ids, err := s.store.BumpOfflinePackGenerationForDevice(ctx, deviceID, s.now())
	if err != nil {
		return err
	}
	return s.removePackDirs(ids...)
}

// InvalidateProfile bumps rev_profile on every live pack owned by profileID
// and reclaims their on-disk directories through an os.Root (CORE-5052).
func (s *Service) InvalidateProfile(ctx context.Context, profileID store.ProfileID) error {
	ids, err := s.store.BumpOfflinePackGenerationForProfile(ctx, profileID, s.now())
	if err != nil {
		return err
	}
	return s.removePackDirs(ids...)
}

// InvalidateAllBackup bumps rev_backup on every live pack on the server and
// reclaims their on-disk directories through an os.Root (CORE-5052).
func (s *Service) InvalidateAllBackup(ctx context.Context) error {
	ids, err := s.store.BumpOfflinePackGenerationAllBackup(ctx, s.now())
	if err != nil {
		return err
	}
	return s.removePackDirs(ids...)
}

// removePackDirs deletes each pack's directory under s.packRoot using an
// os.Root so symlinks cannot escape the pack root.
func (s *Service) removePackDirs(ids ...store.OfflinePackID) error {
	if s.packRoot == "" || len(ids) == 0 {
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
	var errs []error
	for _, id := range ids {
		if !ValidPackID(id) {
			continue
		}
		if err := root.RemoveAll(string(id)); err != nil {
			errs = append(errs, fmt.Errorf("remove offline pack %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) packDir(id store.OfflinePackID) (string, error) {
	name := string(id)
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name || filepath.IsAbs(name) {
		return "", errors.New("offline pack ID is not a safe path component")
	}
	return filepath.Join(s.packRoot, name), nil
}

// selectedVersionParts returns every Part of the selected Version in Part
// order (CORE-3016): a multi-file book is one Media whose audio files are
// Parts. A Version whose Parts are not contiguous from 0, including one with a
// missing or unavailable Part, is refused so a pack never holds half a book.
func (s *Service) selectedVersionParts(ctx context.Context, id store.MediaID, filter store.LibraryFilter, selected string) ([]store.MediaFile, error) {
	files, err := s.store.MediaFilesForMedia(ctx, id, filter)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(files, func(file store.MediaFile) bool { return file.VersionLabel == selected }) {
		return nil, errNoSelectedVersionFile
	}
	catalogued, err := s.store.MediaVersionPartCount(ctx, id, selected)
	if err != nil {
		return nil, err
	}
	return versionParts(files, selected, catalogued)
}

var errNoSelectedVersionFile = errors.New("offline pack selected Version has no available file")

// versionParts picks the selected Version's Parts from a Media's available
// files and checks them against its catalogued Part count, as
// selectedVersionParts describes. The estimate shares it over a batch read.
func versionParts(files []store.MediaFile, selected string, catalogued int) ([]store.MediaFile, error) {
	var parts []store.MediaFile
	for _, file := range files {
		if file.VersionLabel == selected {
			parts = append(parts, file)
		}
	}
	if len(parts) == 0 {
		return nil, errNoSelectedVersionFile
	}
	if catalogued != len(parts) {
		return nil, errors.New("offline pack selected Version has a missing Part")
	}
	slices.SortStableFunc(parts, func(a, b store.MediaFile) int { return a.PartOrdinal - b.PartOrdinal })
	for i, part := range parts {
		if part.PartOrdinal != i {
			return nil, errors.New("offline pack selected Version must have every Part from 0 without gaps")
		}
	}
	return parts, nil
}

// chapterMarkers returns a Media's chapter Markers (no segment kind) for its
// manifest entry, in start order.
func (s *Service) chapterMarkers(ctx context.Context, id store.MediaID, filter store.LibraryFilter) ([]ManifestMarker, error) {
	markers, err := s.store.MarkersForMedia(ctx, id, filter)
	if err != nil {
		return nil, err
	}
	var chapters []ManifestMarker
	for _, marker := range store.PreferredChapterMarkers(markers) {
		if marker.SegmentKind != "" {
			continue
		}
		chapters = append(chapters, ManifestMarker{
			Title: marker.Title, StartSeconds: marker.StartSeconds, EndSeconds: marker.EndSeconds,
		})
	}
	return chapters, nil
}

type packBuildSource struct {
	mediaID         store.MediaID
	partOrdinal     int
	libraryID       store.LibraryID
	path            string
	selectedVersion string
	size            uint64
	storageSize     int64
	encrypted       bool
	// transcode marks a video item to transcode before hashing; after the
	// transcode, path names the temporary MP4 in the staging directory, or, for
	// an Encrypted Library, staged holds the encrypted derivative instead.
	transcode  bool
	transcoded bool
	staged     *encderiv.Result
	// streams is the source file's stream inventory, read for transcodes.
	streams []store.MediaFileStream
	// duration is the source video's catalog length when a single-file Media
	// records it, used to turn FFmpeg out_time_us into progress %.
	duration time.Duration
	// floor is the least a running transcode is claimed at, from what it has
	// written so far.
	floor uint64
	// markers are the Media's chapter Markers, carried on its Part 0 only.
	markers []ManifestMarker
	// playerSpec is the Media's Player Spec without the user layer, on its
	// Part 0 only, for a client that declared ManifestPlayerSpec.
	playerSpec *playerspec.OfflineSpec
}

func (s *Service) preflightBuildSources(ctx context.Context, scope auth.Scope, ids []store.MediaID, visible map[store.MediaID]store.Media, filter store.LibraryFilter, req BuildPackRequest, quality string) ([]packBuildSource, error) {
	sources := make([]packBuildSource, 0, len(ids))
	var total uint64
	markerTotal, markerTitleBytes := 0, 0
	for _, id := range ids {
		media, ok := visible[id]
		if !ok {
			continue
		}
		if media.Class != store.MediaClassAudio && media.Class != store.MediaClassVideo {
			return nil, errors.New("offline pack supports audio and video Media only")
		}
		transcode := willTranscode(media.Class, quality)
		encrypted := s.isEncrypted(media.LibraryID)
		encryptedTranscode := transcode && encrypted
		if encryptedTranscode && s.pipeTranscode == nil {
			return nil, fmt.Errorf("%w: encrypted-library transcoder is not configured", ErrTranscode)
		}
		if encryptedTranscode && s.pipeProbe == nil {
			return nil, fmt.Errorf("%w: encrypted-library duration probe is not configured", ErrTranscode)
		}
		if encryptedTranscode && s.reauthorize == nil {
			return nil, fmt.Errorf("%w: encrypted-library re-authorization is not configured", ErrTranscode)
		}
		parts, err := s.selectedVersionParts(ctx, id, filter, req.SelectedVersions[id])
		if err != nil {
			return nil, err
		}
		if len(parts) > 1 && !req.ManifestParts {
			return nil, ErrManifestPartsUnsupported
		}
		if len(sources)+len(parts) > MaxManifestItems {
			return nil, errors.New("offline pack exceeds item bound")
		}
		var markers []ManifestMarker
		if req.ManifestParts {
			markers, err = s.chapterMarkers(ctx, id, filter)
			if err != nil {
				return nil, err
			}
		}
		markerTotal += len(markers)
		for _, marker := range markers {
			markerTitleBytes += len(marker.Title)
		}
		if markerTotal > MaxManifestMarkers || markerTitleBytes > MaxManifestMarkerTitleBytes {
			return nil, errors.New("offline pack exceeds chapter Marker bound")
		}
		for _, file := range parts {
			source := packBuildSource{
				mediaID: id, partOrdinal: file.PartOrdinal, libraryID: media.LibraryID, path: file.Path,
				selectedVersion: file.VersionLabel, transcode: transcode, encrypted: encrypted,
			}
			if file.PartOrdinal == 0 {
				source.markers = markers
				if req.ManifestPlayerSpec && s.playerSpecs != nil {
					spec := s.playerSpecs(ctx, scope, media)
					source.playerSpec = &spec
				}
			}
			if transcode {
				if len(parts) == 1 && media.DurationSeconds > 0 {
					source.duration = time.Duration(media.DurationSeconds) * time.Second
				}
				source.streams, err = s.store.MediaFileStreams(ctx, file.ContentFingerprint)
				if err != nil {
					return nil, err
				}
			} else {
				// Fail before any transcode work when original bytes already break
				// a bound; checkBuildBytes re-checks the final set.
				if err := s.reauthorizeBuildSources(ctx, scope, source); err != nil {
					return nil, err
				}
				size, err := s.catalogPlaintextSize(ctx, media.LibraryID, file, encrypted)
				if err != nil {
					return nil, err
				}
				if size > MaxItemSize {
					if media.Class == store.MediaClassVideo {
						return nil, ErrOriginalItemTooLarge
					}
					return nil, ErrItemTooLarge
				}
				if size > s.buildByteBudget-total {
					return nil, ErrBuildBudget
				}
				total += size
				source.size = size
			}
			sources = append(sources, source)
		}
	}
	return sources, nil
}

// transcodeSources replaces each marked source with its transcode in stageDir
// and records the transcoded size. An item in an Encrypted Library is staged
// encrypted instead, under the scope that asked for the pack.
func (s *Service) transcodeSources(ctx context.Context, scope auth.Scope, sources []packBuildSource, stageDir, quality string, progress *buildProgress, reservation *storageReservation) error {
	defer s.clearBuildTranscodeSpeed(progress.packID())
	// running is the bytes already committed: every original plus each
	// transcode as it lands, so a build fails at the item that breaks a bound
	// instead of after every transcode has run.
	var running uint64
	for i := range sources {
		if !sources[i].transcode {
			running += sources[i].size
		}
	}
	for i := range sources {
		if !sources[i].transcode {
			continue
		}
		if sources[i].encrypted || s.isEncrypted(sources[i].libraryID) {
			sources[i].encrypted = true
			staged := filepath.Join(stageDir, fmt.Sprintf("%04d", i)+encderiv.StageSuffix)
			if err := s.transcodeCapped(ctx, reservation, sources, i, quality, staged, running, func(ctx context.Context) error {
				return s.transcodeEncrypted(ctx, scope, &sources[i], stageDir, i, quality)
			}); err != nil {
				return err
			}
			if err := s.admitTranscodedItem(&running, sources[i].size); err != nil {
				return err
			}
			if err := s.growStorage(ctx, reservation, running, sources, quality); err != nil {
				return err
			}
			progress.transcodeStep()
			continue
		}
		if s.transcode == nil {
			return fmt.Errorf("%w: transcoder is not configured", ErrTranscode)
		}
		dst := filepath.Join(stageDir, fmt.Sprintf("%04d.src.mp4", i))
		src, streams, report := sources[i].path, sources[i].streams, progress.transcodeReporter(sources[i].duration)
		var transcodeErr error
		if err := s.transcodeCapped(ctx, reservation, sources, i, quality, dst, running, func(ctx context.Context) error {
			transcodeErr = s.transcode(ctx, src, dst, quality, streams, report)
			return transcodeErr
		}); err != nil {
			_ = os.Remove(dst)
			// A transcoder may flatten a cancellation into its own error. Keep
			// shutdown and preemption visible so the job yields and reruns under
			// the same pack ID instead of failing.
			if ctxErr := ctx.Err(); ctxErr != nil {
				return fmt.Errorf("offline pack transcode interrupted: %w", ctxErr)
			}
			if transcodeErr == nil || errors.Is(err, ErrStorageFull) || errors.Is(err, ErrStorageQuota) {
				return err
			}
			return fmt.Errorf("%w: %w", ErrTranscode, err)
		}
		sources[i].path = dst
		sources[i].transcoded = true
		info, err := os.Stat(dst)
		if err != nil {
			return err
		}
		size := info.Size()
		if size <= 0 {
			return fmt.Errorf("%w produced no bytes", ErrTranscode)
		}
		sources[i].size = uint64(size)
		if err := s.admitTranscodedItem(&running, sources[i].size); err != nil {
			return err
		}
		if err := s.growStorage(ctx, reservation, running, sources, quality); err != nil {
			return err
		}
		progress.transcodeStep()
	}
	return nil
}

// admitTranscodedItem applies the per-item bound and the build byte budget to
// one finished transcode and adds it to the running total, so an oversized
// result stops the build before the remaining items transcode. The staged
// bytes of every item already transcoded are released when the build returns.
func (s *Service) admitTranscodedItem(running *uint64, size uint64) error {
	if size > MaxItemSize {
		return ErrItemTooLarge
	}
	if size > s.buildByteBudget-min(*running, s.buildByteBudget) {
		return ErrBuildBudget
	}
	*running += size
	return nil
}

func (s *Service) isEncrypted(libraryID store.LibraryID) bool {
	if s.sealPending != nil && s.sealPending(libraryID) {
		return true
	}
	return s.encrypted != nil && s.encrypted(libraryID)
}

// transcodeEncrypted transcodes one item of an Encrypted Library without
// plaintext leaving the protected plane (ADR-0235): the transcoder reads the
// decrypted source from a token-gated loopback endpoint and its output is
// staged encrypted under a per-item key. The output must cover the length the
// duration probe measures from those same bytes first. The build re-checks the
// scope's authorization throughout, and a Seal or a lost grant ends the
// transcode.
func (s *Service) transcodeEncrypted(ctx context.Context, scope auth.Scope, source *packBuildSource, stageDir string, index int, quality string) error {
	if s.pipeTranscode == nil {
		return fmt.Errorf("%w: encrypted-library transcoder is not configured", ErrTranscode)
	}
	if s.pipeProbe == nil {
		return fmt.Errorf("%w: encrypted-library duration probe is not configured", ErrTranscode)
	}
	absStageDir, err := filepath.Abs(stageDir)
	if err != nil {
		return err
	}
	plaintextSize, err := s.encryptedPlaintextSize(ctx, source.libraryID, source.path)
	if err != nil {
		return err
	}
	size, err := uint64ToInt64(plaintextSize)
	if err != nil {
		return err
	}
	mediaID, libraryID, path, streams := source.mediaID, source.libraryID, source.path, source.streams
	result, err := encderiv.Run(ctx, encderiv.Job{
		Open:          func() (io.ReadSeekCloser, error) { return s.openBuildContent(ctx, libraryID, path, true) },
		Size:          size,
		StageDir:      absStageDir,
		StageName:     fmt.Sprintf("%04d", index),
		MaxBytes:      int64(MaxItemSize),
		TTL:           encderiv.OfflinePackTTL,
		ProbeDuration: s.pipeProbe,
		PollInterval:  s.pipePoll,
		Revoked: func(ctx context.Context) error {
			return s.buildRevoked(ctx, scope, mediaID, libraryID)
		},
		Transcode: func(ctx context.Context, in encderiv.Input, stdout io.Writer) error {
			return s.pipeTranscode(ctx, in, stdout, quality, streams)
		},
	})
	if err != nil {
		switch {
		case ctx.Err() != nil:
			return fmt.Errorf("offline pack transcode interrupted: %w", ctx.Err())
		case errors.Is(err, encderiv.ErrTooLarge):
			return ErrItemTooLarge
		case errors.Is(err, encderiv.ErrRevoked):
			return fmt.Errorf("offline pack transcode stopped: %w", err)
		default:
			return fmt.Errorf("%w: %w", ErrTranscode, err)
		}
	}
	source.staged = result
	source.transcoded = true
	source.size = uint64(result.Size()) //nolint:gosec // Result sizes are non-negative
	return nil
}

// buildRevoked reports why a build may no longer read an item of an Encrypted
// Library: the Library is Sealed, or the scope rebuilt from the requesting
// Profile's current policy refuses it (the Profile is gone, disabled or
// outside its schedule, has lost its grant to the Library, or a tightened
// certification ceiling or other change has taken the Media out of scope).
func (s *Service) buildRevoked(ctx context.Context, scope auth.Scope, mediaID store.MediaID, libraryID store.LibraryID) error {
	_, err := s.authorizeBuildSource(ctx, scope, mediaID, libraryID)
	return err
}

// authorizeBuildSource also returns the expiry of any live Reveal the check used.
func (s *Service) authorizeBuildSource(ctx context.Context, scope auth.Scope, mediaID store.MediaID, libraryID store.LibraryID) (time.Time, error) {
	if s.sealed != nil && s.sealed(libraryID) {
		return time.Time{}, errors.New("library is sealed")
	}
	profile, err := s.store.Profile(ctx, scope.ProfileID)
	if err != nil {
		return time.Time{}, errors.New("profile is unavailable")
	}
	if s.reauthorize == nil {
		return time.Time{}, errors.New("profile re-authorization is not configured")
	}
	current, err := s.reauthorize(ctx, scope, profile)
	if err != nil {
		return time.Time{}, fmt.Errorf("profile authorization is withdrawn: %w", err)
	}
	if !current.AllLibraries && !slices.Contains(current.LibraryIDs, libraryID) {
		return time.Time{}, errors.New("profile no longer has the library")
	}
	filter, err := s.filter(ctx, current)
	if err != nil {
		return time.Time{}, errors.New("library scope is unavailable")
	}
	filter.PlaybackGate = true
	visible, err := s.store.VisibleMediaBatch(ctx, []store.MediaID{mediaID}, filter)
	if err != nil {
		return time.Time{}, errors.New("media visibility is unavailable")
	}
	if _, ok := visible[mediaID]; !ok {
		return time.Time{}, errors.New("media is no longer visible")
	}
	if current.Revealed {
		return current.ExpiresAt, nil
	}
	return time.Time{}, nil
}

// packSourceDigest is the SHA-256 of the bytes an item seals. A staged
// derivative's digest was taken over its final layout as it was staged.
func (s *Service) packSourceDigest(ctx context.Context, scope auth.Scope, source packBuildSource) ([sha256.Size]byte, error) {
	var digest [sha256.Size]byte
	if source.staged == nil {
		if err := s.reauthorizeBuildSources(ctx, scope, source); err != nil {
			return digest, err
		}
		return s.hashPackSource(ctx, source)
	}
	if source.staged.Size() != source.storageSize {
		return digest, errors.New("offline pack staged item size differs from its transcode")
	}
	copy(digest[:], source.staged.SHA256())
	return digest, nil
}

// openPackSource opens the bytes an item seals, checking authorization first
// for originals and staged derivatives from Encrypted Libraries.
func (s *Service) openPackSource(ctx context.Context, scope auth.Scope, source packBuildSource) (io.ReadCloser, error) {
	if err := s.reauthorizeBuildSources(ctx, scope, source); err != nil {
		return nil, err
	}
	if source.staged == nil {
		return s.openBuildContent(ctx, source.libraryID, source.path, source.encrypted)
	}
	return source.staged.Open()
}

// reauthorizeBuildSources checks current authorization for each Encrypted
// Library source, including Originals that never stage a derivative.
func (s *Service) reauthorizeBuildSources(ctx context.Context, scope auth.Scope, sources ...packBuildSource) error {
	for _, source := range sources {
		if !source.encrypted && !s.isEncrypted(source.libraryID) {
			continue
		}
		if err := s.buildRevoked(ctx, scope, source.mediaID, source.libraryID); err != nil {
			return fmt.Errorf("offline pack seal stopped: %w: %w", encderiv.ErrRevoked, err)
		}
	}
	return nil
}

// checkBuildBytes applies the per-item bound and the build byte budget to the
// bytes that will be sealed, and fills each source's signed storage size.
func (s *Service) checkBuildBytes(sources []packBuildSource) (uint64, error) {
	var total uint64
	for i := range sources {
		size := sources[i].size
		if size > MaxItemSize {
			return 0, ErrItemTooLarge
		}
		if size > s.buildByteBudget-total {
			return 0, ErrBuildBudget
		}
		storageSize, err := uint64ToInt64(size)
		if err != nil {
			return 0, err
		}
		sources[i].storageSize = storageSize
		total += size
	}
	return total, nil
}

// removeTranscodes deletes the temporary transcodes once they are sealed or
// the build ends without sealing. A staged derivative's Close deletes its
// staging file and zeroes its key.
func removeTranscodes(sources []packBuildSource) {
	for _, source := range sources {
		switch {
		case source.staged != nil:
			_ = source.staged.Close()
		case source.transcoded:
			_ = os.Remove(source.path)
		}
	}
}

func (s *Service) catalogPlaintextSize(ctx context.Context, libraryID store.LibraryID, file store.MediaFile, encrypted bool) (uint64, error) {
	if file.SizeBytes > 0 {
		return uint64(file.SizeBytes), nil
	}
	if encrypted || s.isEncrypted(libraryID) {
		return s.encryptedPlaintextSize(ctx, libraryID, file.Path)
	}
	info, err := os.Stat(file.Path)
	if err != nil {
		return 0, err
	}
	size := info.Size()
	if size < 0 {
		return 0, errors.New("offline pack item has invalid catalog size")
	}
	return uint64(size), nil
}

// encryptedPlaintextSize reads an encrypted item's plaintext length from its
// decrypt reader when the catalog carries no size (a file scanned before
// size_bytes was recorded); stat would report the ciphertext length.
// hashPackSource then decrypts the whole stream, authenticating every chunk,
// and refuses a stream that does not end at this length.
func (s *Service) encryptedPlaintextSize(ctx context.Context, libraryID store.LibraryID, path string) (uint64, error) {
	reader, err := s.openBuildContent(ctx, libraryID, path, true)
	if err != nil {
		return 0, err
	}
	size, seekErr := reader.Seek(0, io.SeekEnd)
	closeErr := reader.Close()
	if seekErr != nil {
		return 0, seekErr
	}
	if closeErr != nil {
		return 0, closeErr
	}
	if size < 0 {
		return 0, errors.New("offline pack item has invalid plaintext size")
	}
	return uint64(size), nil
}

func uint64ToInt64(value uint64) (int64, error) {
	if value > math.MaxInt64 {
		return 0, errors.New("offline pack byte count exceeds signed storage range")
	}
	return int64(value), nil
}

func (s *Service) hashPackSource(ctx context.Context, source packBuildSource) ([sha256.Size]byte, error) {
	var digest [sha256.Size]byte
	reader, err := s.openBuildContent(ctx, source.libraryID, source.path, source.encrypted)
	if err != nil {
		return digest, err
	}
	hash := sha256.New()
	written, readErr := io.Copy(hash, io.LimitReader(reader, source.storageSize+1))
	closeErr := reader.Close()
	if readErr != nil {
		return digest, readErr
	}
	if closeErr != nil {
		return digest, closeErr
	}
	if written != source.storageSize {
		return digest, errors.New("offline pack item size differs from catalog")
	}
	copy(digest[:], hash.Sum(nil))
	return digest, nil
}

func packExpiry(now time.Time, requested *time.Time) (time.Time, error) {
	expiry := now.Add(GrantLifetime)
	if requested != nil {
		expiry = requested.UTC()
	}
	if !expiry.After(now) || expiry.After(now.Add(GrantLifetime)) {
		return time.Time{}, errors.New("offline pack expiry must be within 30 days")
	}
	return expiry, nil
}

// NewPackID returns a fresh random Offline Pack ID.
func NewPackID() (store.OfflinePackID, error) {
	var value [16]byte
	if _, err := io.ReadFull(rand.Reader, value[:]); err != nil {
		return "", err
	}
	return store.OfflinePackID("offline-pack-" + fmt.Sprintf("%x", value[:])), nil
}

// ValidPackID reports whether id has the shape NewPackID produces.
func ValidPackID(id store.OfflinePackID) bool {
	hex, ok := strings.CutPrefix(string(id), "offline-pack-")
	if !ok || len(hex) != 32 {
		return false
	}
	for _, c := range hex {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func packRevocations(pack store.OfflinePack) RevocationGenerations {
	return RevocationGenerations{
		Grant: pack.RevGrant, Enrollment: pack.RevEnrollment, Profile: pack.RevProfile,
		LibraryPolicy: pack.RevLibraryPolicy, Backup: pack.RevBackup,
	}
}

func protocolState(state store.OfflinePackState) string {
	switch state {
	case store.OfflinePackPending:
		return "queued"
	case store.OfflinePackBuilding:
		return "downloading"
	case store.OfflinePackReady:
		return "ready"
	case store.OfflinePackRevoked:
		return "revoked"
	case store.OfflinePackExpired:
		return "expired"
	default:
		return "failed"
	}
}

// servable reports whether a pack's stored state permits byte/material serving.
// Revoked and expired packs are never servable; the eviction sweep may not have
// run yet, so a ready pack whose expiry has passed is also treated as not
// servable here.
// packInvalidated reports whether a revocation generation has advanced past
// its sealed value: the pack's Device was revoked, its Profile disabled, its
// Library policy or backup changed, so it must be destroyed, not served.
func packInvalidated(pack store.OfflinePack) bool {
	return pack.RevGrant > 1 || pack.RevEnrollment > 1 || pack.RevProfile > 1 ||
		pack.RevLibraryPolicy > 1 || pack.RevBackup > 1
}

func (s *Service) servable(pack store.OfflinePack) bool {
	if pack.State != store.OfflinePackReady || packInvalidated(pack) {
		return false
	}
	if pack.ExpiresAt != nil && !pack.ExpiresAt.After(s.now()) {
		return false
	}
	return true
}

func packMediaIDs(items []store.OfflinePackItem) []store.MediaID {
	ids := make([]store.MediaID, 0, len(items))
	seen := make(map[store.MediaID]struct{}, len(items))
	for _, it := range items {
		if _, ok := seen[it.MediaID]; ok {
			continue
		}
		seen[it.MediaID] = struct{}{}
		ids = append(ids, it.MediaID)
	}
	return ids
}

// manifestItemsMatch reports whether items still matches the frozen item list
// signed into manifest. Purging a Media deletes its offline_pack_item rows, so
// a pack whose remaining rows no longer match its manifest has lost a member
// and must fail closed.
func manifestItemsMatch(manifest string, items []store.OfflinePackItem) bool {
	if len(items) == 0 {
		return false
	}
	segments := strings.Split(manifest, ".")
	if len(segments) != 3 {
		return false
	}
	payload, err := decodeCanonicalRawURL(segments[1])
	if err != nil {
		return false
	}
	var claims struct {
		Items []ManifestItem `json:"items"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || len(claims.Items) != len(items) {
		return false
	}
	for i, item := range items {
		if claims.Items[i].MediaID != string(item.MediaID) || claims.Items[i].PartOrdinal != item.PartOrdinal {
			return false
		}
	}
	return true
}

// packMembersVisible reports whether every frozen Media member of the pack is
// currently visible under filter, returning the pack's items and libraries when all members
// pass (CORE-3116).
func (s *Service) packMembersVisible(ctx context.Context, pack store.OfflinePack, filter store.LibraryFilter) ([]store.OfflinePackItem, []store.LibraryID, error) {
	items, err := s.store.OfflinePackItems(ctx, pack.ID)
	if err != nil {
		return nil, nil, err
	}
	if !manifestItemsMatch(pack.Manifest, items) {
		return nil, nil, nil
	}
	ids := packMediaIDs(items)
	visible, err := s.store.VisibleMediaBatch(ctx, ids, filter)
	if err != nil {
		return nil, nil, err
	}
	librarySet := make(map[store.LibraryID]struct{})
	for _, id := range ids {
		media, ok := visible[id]
		if !ok {
			return nil, nil, nil
		}
		librarySet[media.LibraryID] = struct{}{}
	}
	libraries := make([]store.LibraryID, 0, len(librarySet))
	for id := range librarySet {
		libraries = append(libraries, id)
	}
	return items, libraries, nil
}

// packRestricted reports whether any frozen member is in a restricted Library
// for the caller. store.Media carries no restricted flag, so it is derived by
// comparing visibility: a member visible under a REVEALED filter but NOT under
// the caller's actual filter is hidden behind the Reveal contract — i.e.
// restricted. If the caller is already revealed both sets match, so a member
// genuinely in a restricted Library is still flagged via the unrevealed probe.
func (s *Service) packRestricted(ctx context.Context, pack store.OfflinePack, filter store.LibraryFilter) (bool, error) {
	items, err := s.store.OfflinePackItems(ctx, pack.ID)
	if err != nil {
		return false, err
	}
	if len(items) == 0 {
		return false, nil
	}
	ids := packMediaIDs(items)
	revealed := filter
	revealed.Revealed = true
	unrevealed := filter
	unrevealed.Revealed = false
	revealedSet, err := s.store.VisibleMediaBatch(ctx, ids, revealed)
	if err != nil {
		return false, err
	}
	unrevealedSet, err := s.store.VisibleMediaBatch(ctx, ids, unrevealed)
	if err != nil {
		return false, err
	}
	for id := range revealedSet {
		if _, ok := unrevealedSet[id]; !ok {
			return true, nil
		}
	}
	return false, nil
}

// packHasSealedMember reports whether any frozen member of the pack is currently
// in a Sealed Library for the caller (ADR-0098 area 2). It re-derives Sealed
// state live from the encryption seam at serve time, so a member whose Library
// was sealed AFTER the pack was built/granted is detected. The serving layer
// denies such a pack unconditionally (a Sealed Library serves NOTHING — unlike
// restricted, Reveal does not lift it). When no Sealed predicate is wired this
// is always false (nothing sealed). A sealed encrypted Library's rows live on
// its locked plane, so its members resolve to nothing at all; the store cannot
// tell them apart from deleted rows. While any Library the pack may draw from is
// sealed, a member that does not resolve is therefore treated as sealed (fail
// closed): the pack serves again once the Library is unsealed.
func (s *Service) packHasSealedMember(ctx context.Context, pack store.OfflinePack) (bool, error) {
	if s.sealed == nil {
		return false, nil
	}
	// Cheap short-circuit: if NO Library is currently sealed, no member can be
	// (one Library enumeration, no per-item resolve). This is the common case for
	// an encryption-enabled deployment whose Libraries are all unsealed.
	sealedAny := false
	// Reveal+sentinel so the enumeration is COMPLETE (restricted Libraries
	// included): this probe only asks "is anything sealed at all", it is not a
	// visibility decision — the per-member resolve below makes the real call.
	// A pack scoped to named Libraries can only hold members from them.
	inScope := func(store.LibraryID) bool { return true }
	if len(pack.LibraryIDs) > 0 {
		scoped := make(map[store.LibraryID]bool, len(pack.LibraryIDs))
		for _, id := range pack.LibraryIDs {
			scoped[id] = true
		}
		inScope = func(id store.LibraryID) bool { return scoped[id] }
	}
	libraries, err := s.store.Libraries(ctx, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		return false, err
	}
	for _, lib := range libraries {
		if inScope(lib.ID) && s.sealed(lib.ID) {
			sealedAny = true
			break
		}
	}
	if !sealedAny {
		return false, nil
	}
	items, err := s.store.OfflinePackItems(ctx, pack.ID)
	if err != nil {
		return false, err
	}
	if len(items) == 0 {
		return false, nil
	}
	ids := packMediaIDs(items)
	// Resolve member Libraries under a Reveal+sentinel filter so we learn every
	// member's Library (a sealed member's Library would be dropped by a
	// sealed-stamped filter — here we want the raw mapping to test it ourselves).
	base := store.LibraryFilter{AllLibraries: true, Revealed: true}
	rows, err := s.store.VisibleMediaBatch(ctx, ids, base)
	if err != nil {
		return false, err
	}
	for _, id := range ids {
		media, ok := rows[id]
		if !ok || s.sealed(media.LibraryID) {
			return true, nil
		}
	}
	return false, nil
}

// PackHasSealedMember is the exported serve-time Sealed re-check used by the
// HTTP authorize path.
func (s *Service) PackHasSealedMember(ctx context.Context, pack store.OfflinePack) (bool, error) {
	return s.packHasSealedMember(ctx, pack)
}

// explicitMediaResolver is the built-in generic resolver: the target ref is a
// comma-separated list of Media ids; it returns the subset that is visible
// under the filter, preserving the requested order. Domain-agnostic.
type explicitMediaResolver struct {
	store Store
}

func (r explicitMediaResolver) Resolve(ctx context.Context, targetRef string, filter store.LibraryFilter) (ResolvedTarget, error) {
	ids := ParseMediaRefs(targetRef)
	if len(ids) == 0 {
		return ResolvedTarget{}, ErrEmptyTarget
	}
	visible, err := r.store.VisibleMediaBatch(ctx, ids, filter)
	if err != nil {
		return ResolvedTarget{}, err
	}
	ordered := make([]store.MediaID, 0, len(ids))
	for _, id := range ids {
		if _, ok := visible[id]; ok {
			ordered = append(ordered, id)
		}
	}
	return ResolvedTarget{MediaIDs: ordered, Label: "Offline Pack"}, nil
}
