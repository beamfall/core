//go:build !beamfall_appstore

package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestRunCapabilitiesCommandReportsDefaultSet(t *testing.T) {
	var out bytes.Buffer
	if err := capabilitiesCommand(nil, &out); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Commit       string   `json:"commit"`
		BuildTags    []string `json:"buildTags"`
		OfferURL     string   `json:"correspondingSourceOfferURL"`
		Capabilities []string `json:"capabilities"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Commit != "" || report.BuildTags != nil || report.OfferURL != "" {
		t.Fatalf("default report leaked version metadata: %#v", report)
	}
	if got, want := strings.Join(report.Capabilities, ","), "conversion,rename"; got != want {
		t.Fatalf("capabilities = %q, want %q", got, want)
	}
}

// TestCapabilitiesCommandReflectsPersistedFlip proves `beamfall capabilities`
// reflects the operator's persisted Workflow toggle (ADR-0124 §5: a flipped
// capability is immediately visible). It persists a conversion-disabled override
// into the store, then runs the CLI against the same data dir and asserts the
// flip is reflected in both the flat list and the per-capability state.
func TestCapabilitiesCommandReflectsPersistedFlip(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("BEAMFALL_DATA_DIR", dataDir)

	st, err := store.Open(context.Background(), dataDir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetCapabilityEnabled(context.Background(), "conversion", false, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	st.Close()

	var out bytes.Buffer
	if err := capabilitiesCommand(nil, &out); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Capabilities     []string `json:"capabilities"`
		CapabilityStates []struct {
			ID      string `json:"id"`
			Enabled bool   `json:"enabled"`
		} `json:"capabilityStates"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("decode capabilities output: %v; body=%s", err, out.String())
	}

	for _, id := range report.Capabilities {
		if id == "conversion" {
			t.Fatalf("capabilities still lists conversion after persisted disable: %v", report.Capabilities)
		}
	}
	var found bool
	for _, s := range report.CapabilityStates {
		if s.ID == "conversion" {
			found = true
			if s.Enabled {
				t.Fatal("capabilityStates conversion enabled = true after persisted flip, want false")
			}
		}
	}
	if !found {
		t.Fatal("capabilityStates omitted conversion entirely")
	}
	// rename remained at its enabled default — the flip targeted only conversion.
	var renameEnabled bool
	for _, id := range report.Capabilities {
		if id == "rename" {
			renameEnabled = true
		}
	}
	if !renameEnabled {
		t.Fatal("rename missing from capabilities — flip leaked beyond conversion")
	}
}

func TestCapabilitiesLeavesPendingMigrationsForTheOwner(t *testing.T) {
	ctx := t.Context()
	dataDir := storetest.MigratedDataDir(t)
	t.Setenv("BEAMFALL_DATA_DIR", dataDir)
	holdServerLockForTest(t, dataDir)
	for _, fixture := range []struct{ path, index, migration string }{
		{"catalog.db", "idx_auth_session_device_id", "0147_auth_session_device_id.sql"},
		{"events.db", "idx_stream_token_ledger_device_session", "0036_stream_token_ledger_device_session.sql"},
	} {
		db, err := sql.Open("sqlite", "file:"+filepath.Join(dataDir, "db", fixture.path)+"?mode=rw")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		var version int
		if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, "DROP INDEX "+fixture.index); err != nil {
			t.Fatal(err)
		}
		result, err := db.ExecContext(ctx, "DELETE FROM schema_migrations WHERE name = ?", fixture.migration)
		if err != nil {
			t.Fatal(err)
		}
		if rows, err := result.RowsAffected(); err != nil || rows != 1 {
			t.Fatalf("prepare pending %s migration: rows=%d err=%v", fixture.path, rows, err)
		}
		if _, err := db.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", version-1)); err != nil {
			t.Fatal(err)
		}
		if fixture.path == "catalog.db" {
			if _, err := db.ExecContext(ctx, `INSERT INTO server_config(key, value, updated_at_ms)
				VALUES ('capability.conversion.enabled', '0', 1)`); err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() {
			var applied bool
			var after int
			if err := db.QueryRow("SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE name = ?)", fixture.migration).Scan(&applied); err != nil {
				t.Error(err)
			}
			if err := db.QueryRow("PRAGMA user_version").Scan(&after); err != nil {
				t.Error(err)
			}
			if applied || after != version-1 {
				t.Errorf("inspection advanced %s: migration applied=%t version=%d, want %d", fixture.path, applied, after, version-1)
			}
		})
	}
	if err := capabilitiesCommand(nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	if enabled, found := workflowOverrides()["conversion"]; !found || enabled {
		t.Fatal("capabilities could not read the persisted override on the older live catalog")
	}
}
