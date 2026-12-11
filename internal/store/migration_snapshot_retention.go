package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const (
	migrationSnapshotSoakBoots = 3
	migrationSnapshotKeep      = 2
	migrationSoakStateFile     = ".soak.json"
)

// preMigrationSnapshotDir holds pre-migration session snapshots: plaintext
// catalog and events copies taken before a schema migration. It sits outside
// <dataDir>/backups because operators copy that tree off-host (CORE-0595).
func preMigrationSnapshotDir(dataDir string) string {
	return filepath.Join(dataDir, ".pre-migration")
}

// legacyPreMigrationSnapshotDir is where snapshots were written before
// CORE-0595. Snapshots there stay in place as rollback material: restore
// hints, resume and retention still read them, but nothing new lands there.
func legacyPreMigrationSnapshotDir(dataDir string) string {
	return filepath.Join(dataDir, "backups", "pre-migration")
}

type migrationSoakState struct {
	SessionID       string `json:"sessionId"`
	SuccessfulBoots int    `json:"successfulBoots"`
}

type migrationSnapshotEntry struct {
	path      string
	manifest  migrationSessionManifest
	createdAt time.Time
}

// RecordSuccessfulServerBoot advances snapshot retention once the server has
// bound its listener. The caller must hold the data directory's server lock.
func (s *Store) RecordSuccessfulServerBoot() error {
	return recordSuccessfulMigrationBoot(s.dataDir)
}

func recordSuccessfulMigrationBoot(dataDir string) error {
	backupDir := preMigrationSnapshotDir(dataDir)
	snapshots, err := allMigrationSnapshots(dataDir)
	if err != nil || len(snapshots) == 0 {
		return err
	}
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return err
	}
	latest := snapshots[len(snapshots)-1]
	statePath := filepath.Join(backupDir, migrationSoakStateFile)
	state := migrationSoakState{}
	raw, err := os.ReadFile(statePath) //nolint:gosec // fixed state path under dataDir
	if err == nil {
		_ = json.Unmarshal(raw, &state)
	} else if !os.IsNotExist(err) {
		return err
	}
	if state.SessionID != latest.manifest.SessionID {
		state = migrationSoakState{SessionID: latest.manifest.SessionID}
	}
	state.SuccessfulBoots++
	raw, err = json.Marshal(state)
	if err != nil {
		return err
	}
	if err := writeFileSync0600(statePath, append(raw, '\n')); err != nil {
		return err
	}
	if state.SuccessfulBoots < migrationSnapshotSoakBoots {
		return nil
	}
	pruned := map[string]bool{}
	for len(snapshots) > migrationSnapshotKeep {
		oldest := snapshots[0]
		if oldest.manifest.SessionID == latest.manifest.SessionID {
			return errors.New("migration snapshot retention selected newest session")
		}
		if err := os.RemoveAll(oldest.path); err != nil {
			return err
		}
		pruned[filepath.Dir(oldest.path)] = true
		snapshots = snapshots[1:]
	}
	if pruned[legacyPreMigrationSnapshotDir(dataDir)] {
		if err := syncDir(legacyPreMigrationSnapshotDir(dataDir)); err != nil {
			return err
		}
	}
	return syncDir(backupDir)
}

// allMigrationSnapshots lists the session snapshots in the legacy and the
// current location together, oldest first. A missing directory adds nothing.
func allMigrationSnapshots(dataDir string) ([]migrationSnapshotEntry, error) {
	var all []migrationSnapshotEntry
	for _, dir := range []string{legacyPreMigrationSnapshotDir(dataDir), preMigrationSnapshotDir(dataDir)} {
		snapshots, err := migrationSnapshots(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		all = append(all, snapshots...)
	}
	sort.SliceStable(all, func(i, j int) bool {
		return all[i].createdAt.Before(all[j].createdAt)
	})
	return all, nil
}

func migrationSnapshots(backupDir string) ([]migrationSnapshotEntry, error) {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return nil, err
	}
	snapshots := []migrationSnapshotEntry{}
	for _, entry := range entries {
		if !entry.IsDir() || !stringsHasSessionPrefix(entry.Name()) {
			continue
		}
		path := filepath.Join(backupDir, entry.Name())
		raw, err := os.ReadFile(filepath.Join(path, backupManifestBasename)) //nolint:gosec // fixed manifest under backupDir
		if err != nil {
			continue
		}
		var manifest migrationSessionManifest
		if err := json.Unmarshal(raw, &manifest); err != nil {
			continue
		}
		if manifest.Type != migrationSnapshotType || entry.Name() != "session-"+manifest.SessionID {
			continue
		}
		createdAt, err := time.Parse(time.RFC3339Nano, manifest.CreatedAt)
		if err != nil {
			continue
		}
		snapshots = append(snapshots, migrationSnapshotEntry{path: path, manifest: manifest, createdAt: createdAt})
	}
	sort.Slice(snapshots, func(i, j int) bool {
		return snapshots[i].createdAt.Before(snapshots[j].createdAt)
	})
	return snapshots, nil
}

func stringsHasSessionPrefix(name string) bool {
	return len(name) > len("session-") && name[:len("session-")] == "session-"
}
