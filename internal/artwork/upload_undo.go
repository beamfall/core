package artwork

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/beamfall/core/internal/store"
)

// pinUndoPrefix names a durable undo record for an upload original that is
// about to be created (CORE-3751). It sits in the Media's artwork directory
// beside the slot files so a purge of the Media takes it too.
const (
	pinUndoPrefix = ".pin-undo-"
	pinUndoSuffix = ".json"
)

// pinUndo records an upload original the operation created. Recovery removes
// that original again only when no candidate references it, so an original
// the operation did not create, or one a candidate row now names, is kept.
type pinUndo struct {
	Op        string `json:"op"`
	SourceURL string `json:"sourceUrl"`
}

// writePinUndo records and fsyncs the undo record, and the directory entry,
// before the original it covers is created. It returns the record's path.
func writePinUndo(mediaDir, sourceURL string) (string, error) {
	op, err := newPublicationID()
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(pinUndo{Op: op, SourceURL: sourceURL})
	if err != nil {
		return "", err
	}
	path := filepath.Join(mediaDir, pinUndoPrefix+op+pinUndoSuffix)
	if err := writeSyncedFile(path, raw); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, syncDir(mediaDir)
}

// settlePinUndo unlinks a settled undo record and fsyncs the directory.
func settlePinUndo(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return syncDir(filepath.Dir(path))
}

func writeSyncedFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- path is built under the server-owned artwork directory
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// RecoverUploadUndo settles undo records an interrupted upload keep left
// behind. liveCandidateIDs is the set of candidate row IDs in the catalog. A
// recorded original that no candidate row names in any slot is an orphan and
// is removed; one a row names is kept. Either way the record is then unlinked.
// The caller must own the data directory (server.lock), because a live keep
// holds a record that a concurrent recovery would otherwise settle early.
// It returns how many orphan originals it removed.
func (s *Service) RecoverUploadUndo(liveCandidateIDs []string) (int, error) {
	live := make(map[string]struct{}, len(liveCandidateIDs))
	for _, id := range liveCandidateIDs {
		live[id] = struct{}{}
	}
	records, err := filepath.Glob(filepath.Join(s.dir, "*", pinUndoPrefix+"*"+pinUndoSuffix))
	if err != nil {
		return 0, err
	}
	removed := 0
	var joined error
	for _, path := range records {
		mediaID := store.MediaID(filepath.Base(filepath.Dir(path)))
		raw, err := os.ReadFile(path) // #nosec G304 -- path came from a glob of the artwork directory
		if err != nil {
			joined = errors.Join(joined, err)
			continue
		}
		var record pinUndo
		if err := json.Unmarshal(raw, &record); err != nil || !strings.HasPrefix(record.SourceURL, UploadedSourcePrefix) {
			// Unreadable records are not guessed at: the original stays.
			joined = errors.Join(joined, fmt.Errorf("pin undo record %s is unreadable", filepath.Base(path)))
			continue
		}
		if !uploadReferenced(live, mediaID, record.SourceURL) {
			if original := s.uploadedCandidatePath(mediaID, record.SourceURL); original != "" {
				switch err := os.Remove(original); {
				case err == nil:
					removed++
				case !errors.Is(err, os.ErrNotExist):
					joined = errors.Join(joined, err)
					continue
				}
			}
		}
		if err := settlePinUndo(path); err != nil {
			joined = errors.Join(joined, err)
		}
	}
	return removed, joined
}

func uploadReferenced(live map[string]struct{}, mediaID store.MediaID, sourceURL string) bool {
	for _, slot := range KnownSlots {
		if _, ok := live[store.ArtworkCandidateID(mediaID, slot, sourceURL)]; ok {
			return true
		}
	}
	return false
}
