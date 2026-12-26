package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/beamfall/core/internal/tagwrite"
)

// tagDamagedReason starts the message for the tags that a write leaves alone,
// because the catalog lost some of their characters.
const tagDamagedReason = "the catalog text is damaged, so the file keeps its own: "

const errTagTargetChanged = ValidationError("tag target changed since writeback")

// errSameContents refuses a file that would become equal to another item's.
const errSameContents = ValidationError("another cataloged file already has the same contents")

// ErrEmbeddedTagWritesOff refuses a tag write that would change a media file.
const ErrEmbeddedTagWritesOff = ValidationError("this release does not write tags into media files, only into separate files beside them, and there is none to write here")

// errEmbeddedTagUndoOff refuses the undo of a write that an earlier build made
// to a media file. That undo writes to the file too, and rebuilds a Matroska.
const errEmbeddedTagUndoOff = ValidationError("this release does not write into media files, so the tags in this file stay as written")

// EmbeddedTagWrites reports whether a tag write may change a media file itself.
func (s *Store) EmbeddedTagWrites() bool { return s.embeddedTagWrites.Load() }

// AllowEmbeddedTagWritesForTest turns on writes that no release makes yet, so
// their tests keep running. It panics outside a test binary.
func (s *Store) AllowEmbeddedTagWritesForTest() {
	if flag.Lookup("test.v") == nil {
		panic("store: embedded tag writes are for tests only")
	}
	s.embeddedTagWrites.Store(true)
}

// refuseEmbeddedTagWrite refuses target when a write to it would change the
// media file at mediaPath, or any file that is not a known kind of sidecar.
func (s *Store) refuseEmbeddedTagWrite(mediaPath, target string) error {
	if s.embeddedTagWrites.Load() {
		return nil
	}
	_, redirected, err := tagwrite.ResolveWriteTarget(filepath.Base(target), tagwrite.WriteOptions{})
	if err == nil && (redirected || target != mediaPath && strings.HasSuffix(tagwriteFormatFamily(filepath.Ext(target)), "-sidecar")) {
		return nil
	}
	return ErrEmbeddedTagWritesOff
}

// writeFileTags is the only way to tagwrite.WriteTags, so nothing passes the
// check above.
func (s *Store) writeFileTags(ctx context.Context, mediaPath, target string, req tagwrite.TagWriteRequest) (*tagwrite.TagWriteResult, error) {
	if err := s.refuseEmbeddedTagWrite(mediaPath, target); err != nil {
		return nil, err
	}
	return tagwrite.WriteTags(ctx, req)
}

// openTagParent pins the library first, then descends through the descriptor.
// A catalog path may use the configured spelling or its canonical spelling.
func openTagParent(ctx context.Context, q rowsQueryer, library LibraryID, source string) (*os.Root, error) {
	roots, err := libraryRootsSQL(ctx, q, library)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(source) || filepath.Clean(source) != source || strings.Contains(filepath.Base(source), `\`) {
		return nil, errManagedPathIdentity
	}
	for _, configured := range roots {
		canonical, err := canonicalExistingPath(configured)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		base := canonical
		if pathWithinRoot(configured, source) {
			base = configured
		}
		rel, err := filepath.Rel(base, source)
		if err != nil || !filepath.IsLocal(rel) || rel == "." {
			continue
		}
		root, err := openManagedDir(canonical)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		if err := managedParentsAreDirectories(root, rel); err != nil {
			return nil, err
		}
		parent, err := root.OpenRoot(filepath.Dir(rel))
		if err != nil {
			return nil, err
		}
		if _, err := tagwrite.StatIdentity(parent, filepath.Base(rel)); err != nil {
			_ = parent.Close()
			return nil, err
		}
		return parent, nil
	}
	return nil, ValidationError("tag target is outside the library roots")
}

// Match scan.OSHash without reopening a mutable absolute path. Small files
// contribute twice, including their final zero-padded little-endian word.
func tagOSHash(f *os.File, size int64) (string, error) {
	window := min(size, int64(64<<10))
	buf := make([]byte, (window+7)&^7)
	sum := uint64(size) //nolint:gosec // G115: a file size is never negative.
	for _, offset := range []int64{0, size - window} {
		if _, err := f.ReadAt(buf[:window], offset); err != nil {
			return "", err
		}
		for i := 0; i < len(buf); i += 8 {
			sum += binary.LittleEndian.Uint64(buf[i:])
		}
	}
	return fmt.Sprintf("%016x", sum), nil
}

func rekeyWrittenFile(ctx context.Context, tx *sql.Tx, root *os.Root, name, oldFP string, tags map[string][]string, now time.Time) (string, error) {
	f, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	fp, err := SampleMediaFileContentAt(ctx, f, info.Size())
	if err != nil {
		return "", err
	}
	hash, err := tagOSHash(f, info.Size())
	if err != nil {
		return "", err
	}
	current, err := root.Lstat(name)
	if err != nil {
		return "", err
	}
	if !os.SameFile(info, current) || info.Size() != current.Size() || !info.ModTime().Equal(current.ModTime()) {
		return "", tagwrite.ErrConcurrentModification
	}
	return fp, RekeyMediaFileFingerprintTx(ctx, tx, RekeyMediaFileFingerprintParams{
		OldFingerprint: oldFP, NewFingerprint: fp, OSHash: hash, SizeBytes: info.Size(),
		LastTagHash: hashCatalogTagMap(tags), LastTagSyncAt: now,
	})
}

// tagFileHash is the SHA-256 of a whole file, as a sample can miss an edit.
func tagFileHash(root *os.Root, name string) (string, error) {
	f, err := openTagFile(root, name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func tagFileSample(ctx context.Context, root *os.Root, name string) (string, error) {
	f, err := openTagFile(root, name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	return SampleMediaFileContentAt(ctx, f, info.Size())
}

// openTagFile opens a regular file that no link stands in for.
func openTagFile(root *os.Root, name string) (*os.File, error) {
	if _, err := tagwrite.StatIdentity(root, name); err != nil {
		return nil, err
	}
	return root.Open(name)
}

// undoTagWrite puts the tags of one file back. It returns the fields that keep
// the written value, because only damaged text is known of the one before.
func (s *Store) undoTagWrite(ctx context.Context, tx *sql.Tx, item opBatchPathItem, state pathItemWriteTagsState, journal *tagwrite.Journal, now time.Time) (kept []string, err error) {
	if err := s.rejectEncryptedFileManagementTx(ctx, tx, state.LibraryID); err != nil {
		return nil, err
	}
	name, redirected, err := tagwrite.ResolveWriteTarget(filepath.Base(item.SourcePath), tagwrite.WriteOptions{})
	if state.Companion {
		name = item.TargetPath
		redirected = false
		if filepath.Base(name) != name || strings.Contains(name, `\`) || !strings.HasSuffix(tagwriteFormatFamily(filepath.Ext(name)), "-sidecar") {
			return nil, ValidationError("invalid companion undo target")
		}
	}
	if err != nil || name != item.TargetPath || redirected != state.RedirectedToSidecar || state.Prior == nil || (state.SidecarCreated && !redirected) {
		return nil, ValidationError("invalid tag undo target")
	}
	target := filepath.Join(filepath.Dir(item.SourcePath), name)
	if !redirected && s.refuseEmbeddedTagWrite(item.SourcePath, target) != nil {
		return nil, errEmbeddedTagUndoOff
	}
	root, err := openTagParent(ctx, tx, state.LibraryID, item.SourcePath)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var currentFP string
	if err := tx.QueryRowContext(ctx, `SELECT f.content_fingerprint FROM media_file f JOIN media m ON m.id=f.media_id
		WHERE f.path=? AND f.missing_at_ms IS NULL AND m.library_id=? AND m.trashed_at_ms IS NULL`, item.SourcePath, state.LibraryID).Scan(&currentFP); errors.Is(err, sql.ErrNoRows) {
		return nil, errTagTargetChanged
	} else if err != nil {
		return nil, err
	}
	if currentFP != state.NewFingerprint {
		return nil, errTagTargetChanged
	}
	// The catalog learns of an edit from outside at the next scan only.
	unchanged := true
	switch {
	case state.TargetHash != "":
		hash, err := tagFileHash(root, name)
		if err != nil {
			return nil, err
		}
		unchanged = hash == state.TargetHash
	case !redirected && !state.Companion: // journaled before embedded tags had a hash
		fp, err := tagFileSample(ctx, root, name)
		if err != nil {
			return nil, err
		}
		unchanged = fp == state.NewFingerprint
	}
	if !unchanged {
		return nil, errTagTargetChanged
	}
	if state.SidecarCreated {
		return nil, journal.Remove(root, name)
	}
	restore := buildTagRestoreMap(state.Prior.Tags, state.WrittenKeys)
	opts := tagwrite.WriteOptions{Journal: journal, PreserveTimestamps: true, AllowClear: true, Restore: state.Prior.Raw}
	if strings.HasSuffix(tagwriteFormatFamily(filepath.Ext(name)), "-sidecar") {
		id, err := tagwrite.StatIdentity(root, name)
		if err != nil {
			return nil, err
		}
		if _, err := tagwrite.AtomicWriteFile(root, name, state.Prior.RawSidecar, &id, opts); err != nil {
			return nil, err
		}
	} else {
		for key, vals := range restore {
			if !state.Prior.HoldsRaw(key) && tagwrite.DamagedText(vals) {
				kept = append(kept, key)
				delete(restore, key)
			}
		}
		slices.Sort(kept)
		if _, err := s.writeFileTags(ctx, item.SourcePath, target, tagwrite.TagWriteRequest{
			Root: root, RelPath: name, Tags: restore, Options: opts,
		}); err != nil {
			return nil, err
		}
	}
	if !redirected && !state.Companion {
		_, err = rekeyWrittenFile(ctx, tx, root, name, currentFP, state.Prior.Tags, now)
	}
	return kept, err
}
