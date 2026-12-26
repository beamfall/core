package config

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/privatetoken"
	"golang.org/x/sys/windows"
)

func assertStreamKeyPrivate(t *testing.T, dataDir string) {
	t.Helper()
	if _, err := readStreamTokenKey(filepath.Join(dataDir, "stream-token.key")); err != nil {
		t.Fatal("created key failed owner and protected ACL checks")
	}
}

func TestWindowsStreamKeyRejectsPublicAccess(t *testing.T) {
	dir := t.TempDir()
	if _, err := loadOrCreateStreamTokenKey(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "stream-token.key")
	before, err := privatetoken.ReadStreamKey(path)
	if err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")(A;;FR;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateStreamTokenKey(dir); !errors.Is(err, privatetoken.ErrPrivateToken) {
		t.Fatal("unsafe stream key not refused")
	}
	after, err := os.ReadFile(path) // #nosec G304 -- disposable test directory
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("existing stream key was changed")
	}
}
