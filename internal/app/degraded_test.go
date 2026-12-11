package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

// corruptCatalogAtRest damages a table at the tail of dataDir's catalog while
// no store is open, leaving the header intact so the startup quick_check
// finds it.
func corruptCatalogAtRest(t *testing.T, dataDir string) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, dataDir, store.Options{Logger: discardLogger()})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dataDir, "db", "catalog.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	var pageSize, pages int64
	for _, stmt := range []string{"VACUUM", "PRAGMA journal_mode=DELETE"} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE corruption_probe (id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 400; i++ {
		if _, err := db.ExecContext(ctx, `INSERT INTO corruption_probe(v) VALUES (?)`, strings.Repeat("x", 64)); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0o600) // #nosec G304 -- test temp dir
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(bytes.Repeat([]byte{0xff}, int(info.Size()-pages*pageSize)), pages*pageSize); err != nil {
		t.Fatal(err)
	}
}

// TestNewBootsDegradedOnCorruptCatalog: a catalog already corrupt at startup
// must not make the server exit (a restart policy would loop). New returns a
// degraded app whose Run listens and answers /health with 503
// database_corrupt, refuses every other request, and stops on cancel
// (CORE-0483).
func TestNewBootsDegradedOnCorruptCatalog(t *testing.T) {
	cfg := testConfig(t)
	cfg.Addr = "127.0.0.1:0"
	cfg.Discovery.Enabled = false
	corruptCatalogAtRest(t, cfg.DataDir)

	a, err := New(context.Background(), cfg, discardLogger(), nil)
	if err != nil {
		t.Fatalf("New on a corrupt catalog = %v, want a degraded app", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() { runErr <- a.Run(ctx) }()
	addrCtx, addrCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer addrCancel()
	addr := a.Addr(addrCtx)
	if addr == "" {
		cancel()
		t.Fatalf("degraded Run did not listen: %v", <-runErr)
	}

	resp, err := http.Get("http://" + addr + "/health")
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Ready  bool   `json:"ready"`
		Reason string `json:"reason"`
	}
	decodeErr := json.NewDecoder(resp.Body).Decode(&body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || decodeErr != nil || body.Ready || body.Reason != "database_corrupt" {
		t.Fatalf("/health = %d %+v (%v), want 503 database_corrupt", resp.StatusCode, body, decodeErr)
	}
	resp, err = http.Post("http://"+addr+"/api/graphql", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("POST /api/graphql on a degraded server = %d, want 503", resp.StatusCode)
	}

	cancel()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("degraded Run returned %v, want nil on shutdown", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("degraded Run did not stop on cancel")
	}
}
