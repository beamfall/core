package app

import (
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"

	"github.com/beamfall/core/internal/encderiv"
	"github.com/beamfall/core/internal/libencrypt"
	"github.com/beamfall/core/internal/store"
)

const (
	// precomputeStageRAMDirEnv names a RAM-backed (tmpfs) directory on which
	// precompute jobs may keep their staging files, which are encrypted under
	// each job's ephemeral key and so hold no plaintext (ADR-0235 §4). Unset
	// (the default) stages on disk.
	precomputeStageRAMDirEnv = "BEAMFALL_PRECOMPUTE_STAGE_RAM_DIR"
	// precomputeStageRAMBytesEnv bounds the bytes the jobs may hold there at
	// once. It is required with the directory: without a bound the opt-in
	// stays off.
	precomputeStageRAMBytesEnv = "BEAMFALL_PRECOMPUTE_STAGE_RAM_BYTES"
)

// sweepEncderivOrphans removes what a crashed or killed server left behind for
// its encrypted-derivative runs: live runs' Unix socket directories (bfo-*).
// It runs at boot, before any session starts. Failures are logged, never
// fatal: an orphan only wastes a little temporary space.
func sweepEncderivOrphans(logger *slog.Logger) {
	runEncderivOrphanSweep(logger, encderiv.SweepSocketDirs)
}

func runEncderivOrphanSweep(logger *slog.Logger, sweep func() (int, error)) {
	if logger == nil {
		logger = slog.Default()
	}
	removed, err := sweep()
	if err != nil {
		logger.Warn("encrypted derivative socket directory sweep failed", "error", err)
	}
	if removed > 0 {
		logger.Info("removed orphaned encrypted derivative socket directories", "count", removed)
	}
}

// newEncryptedPrecomputeGenerator builds the generator, with RAM staging when
// the operator opted in through the environment. A bad setting is logged and
// leaves staging on disk.
func newEncryptedPrecomputeGenerator(logger *slog.Logger, content precomputeContent, runner renditionPipeRunner) encryptedPrecomputeGenerator {
	g := encryptedPrecomputeGenerator{content: content, runner: runner}
	g.ramStage = precomputeRAMStageFromEnv(logger, os.Getenv)
	return g
}

func precomputeRAMStageFromEnv(logger *slog.Logger, getenv func(string) string) *encderiv.RAMStage {
	dir := strings.TrimSpace(getenv(precomputeStageRAMDirEnv))
	if dir == "" {
		return nil
	}
	if logger == nil {
		logger = slog.Default()
	}
	limit, err := strconv.ParseInt(strings.TrimSpace(getenv(precomputeStageRAMBytesEnv)), 10, 64)
	if err != nil || limit <= 0 {
		logger.Warn("precompute RAM staging needs a positive byte budget; staging on disk",
			"dir_env", precomputeStageRAMDirEnv, "bytes_env", precomputeStageRAMBytesEnv)
		return nil
	}
	stage, err := encderiv.NewRAMStage(dir, limit)
	if err != nil {
		logger.Warn("precompute RAM staging is unusable; staging on disk", "error", err)
		return nil
	}
	if err := stage.Sweep(); err != nil {
		logger.Warn("precompute RAM staging sweep failed", "error", err)
	}
	logger.Info("precompute staging on RAM-backed directory", "limit_bytes", limit)
	return stage
}

// EncryptObjectDeferredSync is EncryptObject without the directory sync, for
// a batch the caller finishes with SyncObjectDirs. A manager that cannot defer
// writes with the full sync instead.
func (c appLibEncryptDBCipher) EncryptObjectDeferredSync(libraryID store.LibraryID, src io.Reader, ciphertextPath, objectClass, immutableObjectID string) error {
	deferrer, ok := c.manager.(interface {
		EncryptObjectFromDeferredSync(libraryID string, src io.Reader, ciphertextPath string, obj libencrypt.ObjectContext) error
	})
	if !ok {
		return c.EncryptObject(libraryID, src, ciphertextPath, objectClass, immutableObjectID)
	}
	return deferrer.EncryptObjectFromDeferredSync(string(libraryID), src, ciphertextPath, libencrypt.ObjectContext{
		LibraryID:         string(libraryID),
		ObjectClass:       libencrypt.ObjectClass(objectClass),
		ImmutableObjectID: immutableObjectID,
	})
}

// SyncObjectDirs makes the batch of EncryptObjectDeferredSync writes durable.
func (appLibEncryptDBCipher) SyncObjectDirs(dirs ...string) error {
	return libencrypt.SyncObjectDirs(dirs...)
}
