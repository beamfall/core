package app

import (
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/encderiv"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/store"
)

// batchingContent adds the deferred-sync seam to the production adapter and
// records the order of writes and directory syncs.
type batchingContent struct {
	precomputeContent
	adapter appLibEncryptDBCipher

	mu     sync.Mutex
	events []string
	synced [][]string
}

func (c *batchingContent) record(event string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.events = append(c.events, event)
}

func (c *batchingContent) EncryptObject(libraryID store.LibraryID, src io.Reader, ciphertextPath, objectClass, immutableObjectID string) error {
	if err := c.precomputeContent.EncryptObject(libraryID, src, ciphertextPath, objectClass, immutableObjectID); err != nil {
		return err
	}
	c.record("full:" + filepath.Base(ciphertextPath))
	return nil
}

func (c *batchingContent) EncryptObjectDeferredSync(libraryID store.LibraryID, src io.Reader, ciphertextPath, objectClass, immutableObjectID string) error {
	if err := c.adapter.EncryptObjectDeferredSync(libraryID, src, ciphertextPath, objectClass, immutableObjectID); err != nil {
		return err
	}
	c.record("deferred:" + filepath.Base(ciphertextPath))
	return nil
}

func (c *batchingContent) SyncObjectDirs(dirs ...string) error {
	c.mu.Lock()
	c.synced = append(c.synced, append([]string(nil), dirs...))
	c.events = append(c.events, "sync")
	c.mu.Unlock()
	return c.adapter.SyncObjectDirs(dirs...)
}

// TestEncryptedPrecomputeBatchesDirectorySyncs: members land without a
// directory sync each, the touched directories are synced once, and only then
// is master.m3u8 (the member that publishes the generation) written, with its
// own full sync.
func TestEncryptedPrecomputeBatchesDirectorySyncs(t *testing.T) {
	f := newEncryptedPrecomputeAppFixture(t)
	content := &batchingContent{precomputeContent: f.adapter, adapter: f.adapter}
	n := f.enqueue(t)
	handler := f.handler(f.adapter)
	handler.Encrypted = encryptedPrecomputeGenerator{content: content, runner: f.runner, pollInterval: 10 * time.Millisecond}
	for range n {
		if err := f.runOne(t, handler); err != nil {
			t.Fatalf("Handle: %v", err)
		}
	}

	// Each job is: deferred members, one batch sync, then the master.
	var jobs [][]string
	var current []string
	for _, event := range content.events {
		current = append(current, event)
		if strings.HasPrefix(event, "full:") {
			jobs = append(jobs, current)
			current = nil
		}
	}
	if len(current) != 0 || len(jobs) != n {
		t.Fatalf("events %v: want %d jobs each ending in a full-sync write", content.events, n)
	}
	for _, events := range jobs {
		if last := events[len(events)-1]; last != "full:master.m3u8" {
			t.Fatalf("job ends with %q, want the master written last", last)
		}
		if events[len(events)-2] != "sync" {
			t.Fatalf("job events %v: the directories were not synced before the master", events)
		}
		members := events[:len(events)-2]
		if len(members) < 3 {
			t.Fatalf("job events %v: want init, segments and the index", events)
		}
		for _, event := range members {
			if !strings.HasPrefix(event, "deferred:") {
				t.Fatalf("job events %v: %q was written with a full directory sync", events, event)
			}
		}
	}
	for _, dirs := range content.synced {
		if len(dirs) == 0 {
			t.Fatal("the batch sync named no directory")
		}
		for _, dir := range dirs {
			if rel, err := filepath.Rel(f.cacheRoot, dir); err != nil || !filepath.IsLocal(rel) {
				t.Fatalf("synced %q outside the cache root", dir)
			}
		}
	}
	// The generation still serves, so every deferred member is intact.
	get := f.serve(t, playback.EncryptedPrecomputeRenditionID(f.mediaID, "720p"))
	if got := get("720p/init.mp4"); got.Code != 200 {
		t.Fatalf("init = %d", got.Code)
	}
}

// stageFiles lists the staging files under root.
func stageFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && strings.HasSuffix(path, encderiv.StageSuffix) {
			files = append(files, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// TestEncryptedPrecomputeStagesOnRAMDirWhenOptedIn: with a RAM stage the
// encrypted staging file lives there, never under the cache root, leaves
// nothing behind, and the generation is still served; a stage too small for
// the job falls back to disk.
func TestEncryptedPrecomputeStagesOnRAMDirWhenOptedIn(t *testing.T) {
	for name, tc := range map[string]struct {
		limit   int64
		wantRAM bool
	}{
		"fits":        {limit: 1 << 40, wantRAM: true},
		"over budget": {limit: 1, wantRAM: false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newEncryptedPrecomputeAppFixture(t)
			ramRoot := filepath.Join(t.TempDir(), "ram")
			stage, err := encderiv.NewRAMStage(ramRoot, tc.limit)
			if err != nil {
				t.Fatal(err)
			}
			f.dirs = append(f.dirs, ramRoot)
			var ramSeen, diskSeen int
			f.runner.during = func() {
				ramSeen += len(stageFiles(t, ramRoot))
				diskSeen += len(stageFiles(t, f.cacheRoot))
			}
			n := f.enqueue(t)
			handler := f.handler(f.adapter)
			handler.Encrypted = encryptedPrecomputeGenerator{content: f.adapter, runner: f.runner, pollInterval: 10 * time.Millisecond, ramStage: stage}
			for range n {
				if err := f.runOne(t, handler); err != nil {
					t.Fatalf("Handle: %v", err)
				}
			}
			if tc.wantRAM && (ramSeen == 0 || diskSeen != 0) {
				t.Fatalf("staging files seen mid-job: RAM %d, disk %d; want RAM only", ramSeen, diskSeen)
			}
			if !tc.wantRAM && (ramSeen != 0 || diskSeen == 0) {
				t.Fatalf("staging files seen mid-job: RAM %d, disk %d; want the disk fallback", ramSeen, diskSeen)
			}
			if leftover := stageFiles(t, ramRoot); len(leftover) != 0 {
				t.Fatalf("RAM staging left %v", leftover)
			}
			if entries, _ := os.ReadDir(ramRoot); len(entries) != 0 {
				t.Fatalf("RAM staging left %d directories", len(entries))
			}
			if findings := append(f.walkFindings(), f.plaintextFindings(false)...); len(findings) != 0 {
				t.Fatalf("plaintext on disk: %v", findings)
			}
			get := f.serve(t, playback.EncryptedPrecomputeRenditionID(f.mediaID, "720p"))
			if got := get("720p/init.mp4"); got.Code != 200 {
				t.Fatalf("init = %d", got.Code)
			}
		})
	}
}

func TestPrecomputeRAMStageFromEnv(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	good := filepath.Join(t.TempDir(), "ram")
	for name, tc := range map[string]struct {
		env  map[string]string
		want bool
	}{
		"unset":               {map[string]string{}, false},
		"dir without budget":  {map[string]string{precomputeStageRAMDirEnv: good}, false},
		"bad budget":          {map[string]string{precomputeStageRAMDirEnv: good, precomputeStageRAMBytesEnv: "lots"}, false},
		"non-positive budget": {map[string]string{precomputeStageRAMDirEnv: good, precomputeStageRAMBytesEnv: "0"}, false},
		"relative dir":        {map[string]string{precomputeStageRAMDirEnv: "ram", precomputeStageRAMBytesEnv: "1048576"}, false},
		"opted in":            {map[string]string{precomputeStageRAMDirEnv: good, precomputeStageRAMBytesEnv: strconv.Itoa(1 << 20)}, true},
	} {
		if got := precomputeRAMStageFromEnv(logger, env(tc.env)) != nil; got != tc.want {
			t.Errorf("%s: RAM stage enabled = %v, want %v", name, got, tc.want)
		}
	}
	// The sweep at opt-in removes what a crashed server left in the directory.
	left := filepath.Join(good, "job-crashed")
	if err := os.MkdirAll(left, 0o700); err != nil {
		t.Fatal(err)
	}
	precomputeRAMStageFromEnv(logger, env(map[string]string{precomputeStageRAMDirEnv: good, precomputeStageRAMBytesEnv: "1048576"}))
	if _, err := os.Stat(left); !os.IsNotExist(err) {
		t.Fatalf("leftover job directory survived the startup sweep: %v", err)
	}
}

func TestNewEncryptedPrecomputeGeneratorDefaultsToDiskStaging(t *testing.T) {
	t.Setenv(precomputeStageRAMDirEnv, "")
	g := newEncryptedPrecomputeGenerator(nil, nil, nil)
	if g.ramStage != nil {
		t.Fatal("RAM staging is on without an opt-in")
	}
}

// TestEncderivBootSweepRunsAndNeverBlocksBoot: the boot sweep runs once and a
// failure is logged, not fatal.
func TestEncderivBootSweepRunsAndNeverBlocksBoot(t *testing.T) {
	var logs strings.Builder
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	calls := 0
	runEncderivOrphanSweep(logger, func() (int, error) { calls++; return 3, nil })
	if calls != 1 || !strings.Contains(logs.String(), "count=3") {
		t.Fatalf("calls %d, log %q; want one sweep reporting 3 removed", calls, logs.String())
	}
	logs.Reset()
	runEncderivOrphanSweep(logger, func() (int, error) { return 0, os.ErrPermission })
	if !strings.Contains(logs.String(), "sweep failed") {
		t.Fatalf("log %q; want the failure reported", logs.String())
	}
}
