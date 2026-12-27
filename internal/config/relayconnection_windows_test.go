package config

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/privatetoken"
	"golang.org/x/sys/windows"
)

func TestWindowsRelayTokenStageAndSave(t *testing.T) {
	dir, c := t.TempDir(), testRelayConnection(t)
	stage, err := StageRelayConnection(dir, c)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Discard()
	_, secretDir := stage.Config()
	check := func(dir string) {
		t.Helper()
		got, err := privatetoken.ReadForDial(filepath.Join(dir, savedRelayTokenFile))
		if err != nil || string(got) != c.Secret {
			t.Fatal("saved relay token did not round trip")
		}
	}
	check(secretDir)
	if err := stage.Commit(); err != nil {
		t.Fatal(err)
	}
	check(filepath.Join(dir, "secrets"))
	if _, found, err := LoadSavedRelay(dir); !found || err != nil {
		t.Fatal("saved relay refused")
	}
	// Keep the same secret and remove only the ACL protection.
	path := filepath.Join(dir, "secrets", savedRelayTokenFile)
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatal("missing DACL")
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.UNPROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	if _, found, err := LoadSavedRelay(dir); !found || !errors.Is(err, privatetoken.ErrPrivateToken) {
		t.Fatal("unsafe saved token accepted")
	}
	if !errors.Is(CheckRelayConnectionReplace(dir, c), ErrRelayConnectionExists) {
		t.Fatal("unsafe token matched current settings")
	}
}
