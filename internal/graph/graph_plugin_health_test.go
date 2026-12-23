package graph

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestPluginHealthRecoveryAlert(t *testing.T) {
	st := storetest.OpenAt(t, storetest.MigratedDataDir(t))
	if err := st.SetAdminPassword(context.Background(), "correct horse battery", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "boot-recovery.json"), []byte(`{"schema_version":1,"alert":"rollback"}`), 0600); err != nil {
		t.Fatal(err)
	}
	inv, err := plugin.OpenInventory(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := newTestHandlerWithStore(st)
	h.SetAddonManager(plugin.NewAddonManager(dir, inv, plugin.PluginTrustRoots{}))
	const ack = `{"query":"mutation { acknowledgePluginRecovery { recoveryAlert } }"}`
	if _, errs := post(t, h, ack, authorizeManager); len(errs) == 0 {
		t.Fatal("acknowledged without an admin session")
	}
	if _, errs := post(t, h, `{"query":"mutation V($password:String!){ verifyAdminSession(password:$password){ active } }","variables":{"password":"correct horse battery"}}`, authorizeManager); len(errs) != 0 {
		t.Fatal(errs)
	}
	for _, want := range []string{"rollback", ""} {
		data, errs := post(t, h, `{"query":"query { pluginHealth { recoveryAlert } }"}`, authorizeManager)
		if len(errs) != 0 {
			t.Fatal(errs)
		}
		var health PluginHealthInfo
		mustUnmarshal(t, data["pluginHealth"], &health)
		if health.RecoveryAlert != want {
			t.Fatalf("alert = %q, want %q", health.RecoveryAlert, want)
		}
		if want != "" {
			if _, errs := post(t, h, ack, authorizeManager); len(errs) != 0 {
				t.Fatal(errs)
			}
		}
	}
}
