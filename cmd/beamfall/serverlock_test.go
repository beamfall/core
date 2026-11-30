package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/config"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// acquireServerLock takes a raw lock for tests that simulate an owner.
func acquireServerLock(dataDir string) (func(), error) {
	release, _, err := takeServerLock(dataDir, true, true)
	return release, err
}

// holdServerLockForTest holds dataDir's server lock until the test ends, the
// way a running `serve` does.
func holdServerLockForTest(t *testing.T, dataDir string) {
	t.Helper()
	release, err := acquireServerLock(dataDir)
	if err != nil {
		t.Fatalf("acquire server lock: %v", err)
	}
	t.Cleanup(release)
}

func TestRefuseServerLockRefusesHeldLock(t *testing.T) {
	dataDir := t.TempDir()
	holdServerLockForTest(t, dataDir)
	err := refuseServerLock(dataDir)
	if err == nil || !strings.Contains(err.Error(), "server appears to be running") {
		t.Fatalf("refuseServerLock = %v, want server running refusal", err)
	}
	// Every offline command shares this refusal, so it must not name one.
	if strings.Contains(err.Error(), "API token") {
		t.Fatalf("refuseServerLock = %q, names a single command", err)
	}
}

func TestRefuseServerLockIgnoresLeftoverUnlockedFile(t *testing.T) {
	dataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dataDir, serverLockName), []byte("crashed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := refuseServerLock(dataDir); err != nil {
		t.Fatalf("leftover unlocked server.lock refused: %v", err)
	}
	// The probe must not keep the lock.
	holdServerLockForTest(t, dataDir)
}

func TestAcquireServerLockCreatesPrivateFile(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "fresh")
	holdServerLockForTest(t, dataDir)
	info, err := os.Stat(filepath.Join(dataDir, serverLockName))
	if err != nil {
		t.Fatal(err)
	}
	// Windows reports synthesized permission bits, so only Unix modes carry
	// the 0600 guarantee.
	if runtime.GOOS == "windows" {
		return
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("server.lock mode = %v, want no group or other access", perm)
	}
}

// TestServeHoldsServerLock boots the real server the way `serve` does and
// checks that offline commands refuse while it runs and work once it stops.
func TestServeHoldsServerLock(t *testing.T) {
	cfg := config.Default()
	cfg.Addr = "127.0.0.1:0"
	cfg.DataDir = storetest.MigratedDataDir(t)
	cfg.ServerName = "LockE2E"
	cfg.Discovery.Enabled = false
	cfg.SeedProfile = "conformance"
	cfg.AllowConformanceSeed = true
	ctx := t.Context()
	t.Setenv("BEAMFALL_DATA_DIR", cfg.DataDir)
	st := storetest.OpenAt(t, cfg.DataDir)
	if err := st.SetCapabilityEnabled(ctx, "rename", false, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	storetest.PlantProfileDelete(t, cfg.DataDir)

	beamfall, release, err := startServer(ctx, cfg)
	if err != nil {
		t.Fatalf("startServer: %v", err)
	}
	if storetest.ProfileDeletePending(t, cfg.DataDir) {
		_ = beamfall.Close()
		release()
		t.Fatal("startServer returned before completing recovery")
	}
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- beamfall.Run(runCtx) }()
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Run returned error: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("Run did not stop within 10s")
		}
		release()
	}
	t.Cleanup(stop)

	addrCtx, addrCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer addrCancel()
	if beamfall.Addr(addrCtx) == "" {
		t.Fatal("server did not bind a listener within 5s")
	}

	// Simulate a newly interrupted write after startup. The second opener
	// must leave the running server's recovery state alone.
	storetest.PlantProfileDelete(t, cfg.DataDir)
	if err := capabilitiesCommand(nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	if enabled, found := workflowOverrides()["rename"]; !found || enabled {
		t.Fatal("capabilities could not read the persisted override while serve held server.lock")
	}
	if !storetest.ProfileDeletePending(t, cfg.DataDir) {
		t.Fatal("capabilities replayed the pending Profile deletion")
	}

	doc := `{"version":1,"backgroundWorkers":7,"plugins":[]}`
	if _, err := applyOffline(t, cfg.DataDir, doc); err == nil || !strings.Contains(err.Error(), "server appears to be running") {
		t.Fatalf("offline apply-config against a running server = %v, want refusal", err)
	}
	if _, err := lockServeDataDir(cfg.DataDir); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("second serve lock = %v, want already running refusal", err)
	}
	tokenArgs := []string{"--data-dir", cfg.DataDir, "--name", "offline"}
	if err := tokenCreate(ctx, tokenArgs, io.Discard); err != errOfflineServerRunning {
		t.Fatalf("offline token create against a running server = %v, want refusal", err)
	}
	if !storetest.ProfileDeletePending(t, cfg.DataDir) {
		t.Fatal("an offline command ran recovery while serve held the lock")
	}

	stop()
	t.Run("offline owner keeps its lock", func(t *testing.T) {
		_, closeOwner, err := openOfflineStore(ctx, cfg.DataDir, store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer closeOwner()
		if err := refuseServerLock(cfg.DataDir); err != errOfflineServerRunning {
			t.Fatalf("offline store did not retain the lock: %v", err)
		}
		if storetest.ProfileDeletePending(t, cfg.DataDir) {
			t.Fatal("offline store returned before completing recovery")
		}
	})
	storetest.PlantProfileDelete(t, cfg.DataDir)
	if _, err := applyOffline(t, cfg.DataDir, doc); err != nil {
		t.Fatalf("offline apply-config after the server stopped: %v", err)
	}
	if storetest.ProfileDeletePending(t, cfg.DataDir) {
		t.Fatal("offline apply-config skipped recovery")
	}
	storetest.PlantProfileDelete(t, cfg.DataDir)
	if err := tokenCreate(ctx, tokenArgs, io.Discard); err != nil {
		t.Fatalf("offline token create after the server stopped: %v", err)
	}
	if storetest.ProfileDeletePending(t, cfg.DataDir) {
		t.Fatal("offline token create skipped recovery")
	}
}
