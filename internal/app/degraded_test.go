package app

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store/storetest"
)

// TestNewBootsDegradedOnCorruptCatalog: a catalog already corrupt at startup
// must not make the server exit (a restart policy would loop). New returns a
// degraded app whose Run listens and answers /health with 503
// database_corrupt, refuses every other request, and stops on cancel
// (CORE-0483).
func TestNewBootsDegradedOnCorruptCatalog(t *testing.T) {
	// Not parallel: it has a wall-clock limit that a loaded machine can miss.
	cfg := testConfig(t)
	cfg.Addr = "127.0.0.1:0"
	cfg.Discovery.Enabled = false
	storetest.CorruptCatalogAtRest(t, cfg.DataDir)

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
