package offlinepack

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/encderiv"
	"github.com/beamfall/core/internal/store"
)

func isWithinDir(dir, target string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(target))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func assertStagePath(t *testing.T, packRoot, packDir, path string, packID store.OfflinePackID) string {
	t.Helper()
	if isWithinDir(packDir, path) {
		t.Errorf("staging path %q is inside packDir %q", path, packDir)
	}
	stageDir := filepath.Dir(path)
	if filepath.Clean(filepath.Dir(stageDir)) != filepath.Clean(packRoot) {
		t.Errorf("staging dir %q is not directly under packRoot %q", stageDir, packRoot)
	}
	wantPrefix := ".stage-" + string(packID) + "-"
	if !strings.HasPrefix(filepath.Base(stageDir), wantPrefix) {
		t.Errorf("staging dir %q does not have prefix %q", filepath.Base(stageDir), wantPrefix)
	}
	info, err := os.Stat(stageDir)
	if err != nil {
		t.Errorf("stat staging dir %q: %v", stageDir, err)
	} else if !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Errorf("staging dir %q mode = %v, want dir 0700", stageDir, info.Mode())
	}
	return stageDir
}

func assertNoStageResidue(t *testing.T, packRoot string) {
	t.Helper()
	entries, err := os.ReadDir(packRoot)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		t.Fatalf("ReadDir(%q): %v", packRoot, err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".stage-") {
			t.Errorf("packRoot still contains staging entry %q", entry.Name())
		}
	}
	err = filepath.WalkDir(packRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".stage-") {
				t.Errorf("staging dir %q survived build", path)
			}
			return nil
		}
		name := d.Name()
		if strings.HasSuffix(name, ".src.mp4") || strings.HasSuffix(name, encderiv.StageSuffix) || name == "residue.tmp" {
			t.Errorf("staging residue %q survived build", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(%q): %v", packRoot, err)
	}
}

func TestBuildStagingDirConcurrentAttempts(t *testing.T) {
	svc, authService, st, _ := newFixture(t)
	setFixtureClass(t, st, "media-alpha", store.MediaClassVideo)
	scope := scopeFor(t, authService, "session-default")
	id, err := NewPackID()
	if err != nil {
		t.Fatal(err)
	}
	packDir := filepath.Join(svc.packRoot, string(id))

	var (
		mu       sync.Mutex
		dsts     []string
		modes    []fs.FileMode
		entered  = make(chan struct{}, 2)
		release  = make(chan struct{})
		callSeq  atomic.Int32
		aborted  = make(chan struct{})
		abortOne sync.Once
	)
	transcodeErr := errors.New("simulated concurrent transcode failure")
	svc.SetTranscoder(func(ctx context.Context, _, dst, _ string, _ []store.MediaFileStream, _ func(TranscodeProgress)) error {
		seq := callSeq.Add(1)
		var mode fs.FileMode
		if info, statErr := os.Stat(filepath.Dir(dst)); statErr == nil {
			mode = info.Mode().Perm()
		}
		_ = os.WriteFile(filepath.Join(filepath.Dir(dst), "residue.tmp"), []byte("tmp"), 0o600)
		mu.Lock()
		dsts = append(dsts, dst)
		modes = append(modes, mode)
		mu.Unlock()
		entered <- struct{}{}
		select {
		case <-release:
		case <-aborted:
		case <-ctx.Done():
			return ctx.Err()
		}
		if seq == 1 {
			_ = os.WriteFile(dst, []byte("partial"), 0o600)
			return transcodeErr
		}
		return os.WriteFile(dst, []byte("transcoded-winner"), 0o600)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	type result struct {
		pack store.OfflinePack
		err  error
	}
	results := make(chan result, 2)
	req := BuildPackRequest{
		TargetKind: TargetKindMedia,
		TargetRef:  "media-alpha",
		Quality:    QualityMedium,
		PackID:     id,
	}
	for range 2 {
		go func() {
			pack, buildErr := svc.BuildPack(ctx, scope, req)
			if buildErr != nil {
				abortOne.Do(func() { close(aborted) })
			}
			results <- result{pack: pack, err: buildErr}
		}()
	}

	// Wait until both concurrent builds are inside the transcoder, or abort if
	// one fails before reaching it.
	for range 2 {
		select {
		case <-entered:
		case <-aborted:
		case <-ctx.Done():
			t.Fatal("timed out waiting for concurrent builds to enter transcoder")
		}
	}
	close(release)

	var successes, failures int
	for range 2 {
		res := <-results
		if res.err != nil {
			failures++
		} else {
			successes++
			if res.pack.ID != id {
				t.Errorf("pack ID = %q, want %q", res.pack.ID, id)
			}
		}
	}
	if successes != 1 || failures != 1 {
		t.Fatalf("concurrent builds: successes=%d failures=%d, want 1 and 1", successes, failures)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(dsts) != 2 {
		t.Fatalf("transcoder calls = %d, want 2", len(dsts))
	}
	stage0 := filepath.Dir(dsts[0])
	stage1 := filepath.Dir(dsts[1])
	for i, dst := range dsts {
		if isWithinDir(packDir, dst) {
			t.Errorf("attempt %d dst %q is inside packDir %q", i, dst, packDir)
		}
		dir := filepath.Dir(dst)
		if filepath.Clean(filepath.Dir(dir)) != filepath.Clean(svc.packRoot) {
			t.Errorf("attempt %d staging dir %q is not under packRoot %q", i, dir, svc.packRoot)
		}
		if wantPrefix := ".stage-" + string(id) + "-"; !strings.HasPrefix(filepath.Base(dir), wantPrefix) {
			t.Errorf("attempt %d staging dir %q missing prefix %q", i, filepath.Base(dir), wantPrefix)
		}
		if modes[i] != 0o700 {
			t.Errorf("attempt %d staging dir mode = %o, want 700", i, modes[i])
		}
	}
	if stage0 == stage1 {
		t.Fatalf("concurrent builds of the same PackID shared staging dir %q", stage0)
	}

	if _, err := os.Stat(filepath.Join(packDir, "0000.bfop")); err != nil {
		t.Fatalf("final .bfop missing from packDir: %v", err)
	}
	assertNoStageResidue(t, svc.packRoot)
}

func TestBuildStagingDirSequentialRetryAndCleanup(t *testing.T) {
	svc, authService, st, _ := newFixture(t)
	setFixtureClass(t, st, "media-alpha", store.MediaClassVideo)
	scope := scopeFor(t, authService, "session-default")
	id, err := NewPackID()
	if err != nil {
		t.Fatal(err)
	}
	packDir := filepath.Join(svc.packRoot, string(id))

	var stageDirs []string
	failNext := true
	svc.SetTranscoder(func(_ context.Context, _, dst, _ string, _ []store.MediaFileStream, _ func(TranscodeProgress)) error {
		stageDir := assertStagePath(t, svc.packRoot, packDir, dst, id)
		stageDirs = append(stageDirs, stageDir)
		if writeErr := os.WriteFile(filepath.Join(stageDir, "residue.tmp"), []byte("residue"), 0o600); writeErr != nil {
			return writeErr
		}
		if failNext {
			_ = os.WriteFile(dst, []byte("partial"), 0o600)
			return errors.New("transcoder boom")
		}
		return os.WriteFile(dst, []byte("transcoded-ok"), 0o600)
	})

	req := BuildPackRequest{
		TargetKind: TargetKindMedia,
		TargetRef:  "media-alpha",
		Quality:    QualityMedium,
		PackID:     id,
	}

	// Attempt 1: failing transcode must leave no .stage-* entries and no residue.
	if _, err := svc.BuildPack(context.Background(), scope, req); err == nil {
		t.Fatal("first BuildPack succeeded, want transcode error")
	}
	assertNoStageResidue(t, svc.packRoot)
	if entries, err := os.ReadDir(svc.packRoot); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ReadDir(packRoot): %v", err)
	} else if len(entries) != 0 {
		t.Fatalf("packRoot entries after failed build = %v, want empty", entries)
	}

	// Attempt 2: retry with the same PackID must get a different staging dir,
	// seal final .bfop in packDir, and remove its staging dir on success.
	failNext = false
	pack, err := svc.BuildPack(context.Background(), scope, req)
	if err != nil {
		t.Fatalf("retry BuildPack: %v", err)
	}
	if pack.ID != id {
		t.Fatalf("pack ID = %q, want %q", pack.ID, id)
	}
	if len(stageDirs) != 2 {
		t.Fatalf("recorded %d staging dirs, want 2", len(stageDirs))
	}
	if stageDirs[0] == stageDirs[1] {
		t.Fatalf("retried build reused staging dir %q", stageDirs[0])
	}
	if _, err := os.Stat(filepath.Join(packDir, "0000.bfop")); err != nil {
		t.Fatalf("final .bfop missing from packDir: %v", err)
	}
	assertNoStageResidue(t, svc.packRoot)
	entries, err := os.ReadDir(svc.packRoot)
	if err != nil {
		t.Fatalf("ReadDir(packRoot): %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != string(id) {
		t.Fatalf("packRoot entries after success = %v, want only %q", entries, id)
	}
}

func TestBuildEncryptedTranscodeUsesPerAttemptStagingDir(t *testing.T) {
	fx := newEncryptedVideoFixture(t)
	id, err := NewPackID()
	if err != nil {
		t.Fatal(err)
	}
	packDir := filepath.Join(fx.svc.packRoot, string(id))

	var stageDirs []string
	failNext := true
	fx.svc.SetPipeTranscoder(func(ctx context.Context, in encderiv.Input, stdout io.Writer, _ string, _ []store.MediaFileStream) error {
		src, fetchErr := fetchSource(ctx, in.URL)
		if fetchErr != nil {
			return fetchErr
		}
		out := fragmentedMP4(src, 4)
		half := len(out) / 2
		if _, writeErr := stdout.Write(out[:half]); writeErr != nil {
			return writeErr
		}
		_, stages := scanDisk(t, fx.needles, fx.svc.packRoot)
		if len(stages) != 1 {
			t.Errorf("mid-transcode stage files = %v, want 1", stages)
		} else {
			stageDirs = append(stageDirs, assertStagePath(t, fx.svc.packRoot, packDir, stages[0], id))
		}
		if failNext {
			return errors.New("encrypted transcode failed")
		}
		_, writeErr := stdout.Write(out[half:])
		return writeErr
	})

	req := fx.request(QualityMedium)
	req.PackID = id

	if _, err := fx.svc.BuildPack(context.Background(), fx.scope, req); err == nil {
		t.Fatal("first encrypted BuildPack succeeded, want error")
	}
	assertNoStageResidue(t, fx.svc.packRoot)
	if entries, err := os.ReadDir(fx.svc.packRoot); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ReadDir(packRoot): %v", err)
	} else if len(entries) != 0 {
		t.Fatalf("packRoot entries after failed encrypted build = %v, want empty", entries)
	}

	failNext = false
	pack, err := fx.svc.BuildPack(context.Background(), fx.scope, req)
	if err != nil {
		t.Fatalf("retry encrypted BuildPack: %v", err)
	}
	if pack.ID != id {
		t.Fatalf("pack ID = %q, want %q", pack.ID, id)
	}
	if len(stageDirs) != 2 {
		t.Fatalf("recorded %d encrypted staging dirs, want 2", len(stageDirs))
	}
	if stageDirs[0] == stageDirs[1] {
		t.Fatalf("retried encrypted build reused staging dir %q", stageDirs[0])
	}
	if _, err := os.Stat(filepath.Join(packDir, "0000.bfop")); err != nil {
		t.Fatalf("final .bfop missing from packDir: %v", err)
	}
	assertNoStageResidue(t, fx.svc.packRoot)
}

func TestSweepStagingRemovesCrashedStageDirs(t *testing.T) {
	root := t.TempDir()
	svc := &Service{packRoot: root}
	stale := filepath.Join(root, ".stage-x-123")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, "0000.src.mp4"), []byte("transcode"), 0o600); err != nil {
		t.Fatal(err)
	}
	packID, err := NewPackID()
	if err != nil {
		t.Fatal(err)
	}
	packDir := filepath.Join(root, string(packID))
	if err := os.MkdirAll(packDir, 0o700); err != nil {
		t.Fatal(err)
	}
	kept := filepath.Join(packDir, "0000.bfop")
	if err := os.WriteFile(kept, []byte("pack"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	marker := filepath.Join(outside, "marker")
	if err := os.WriteFile(marker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, ".stage-link")); err != nil {
		t.Fatal(err)
	}
	if err := svc.SweepStaging(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("crashed staging dir survived the sweep: %v", err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Fatalf("valid pack dir was touched: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("sweep followed a symlink out of the pack root: %v", err)
	}
}
