//go:build windows

package store

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func assertPrivateFileProtection(t testing.TB, path string) {
	t.Helper()
	handle := openPrivateFileSecurityHandle(t, path, windows.READ_CONTROL)
	defer func() { _ = windows.CloseHandle(handle) }()
	if err := validatePrivateFileDACL(handle); err != nil {
		t.Fatalf("private file DACL: %v", err)
	}
}

func TestValidatePrivateFileDACLRejectsBroadDACL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broad-dacl")
	if err := os.WriteFile(path, []byte("ciphertext"), 0o600); err != nil {
		t.Fatal(err)
	}
	handle := openPrivateFileSecurityHandle(t, path, windows.READ_CONTROL|windows.WRITE_DAC)
	defer func() { _ = windows.CloseHandle(handle) }()
	everyone, err := windows.StringToSid("S-1-1-0")
	if err != nil {
		t.Fatal(err)
	}
	var pinner runtime.Pinner
	pinner.Pin(everyone)
	defer pinner.Unpin()
	entry := privateFileAccessEntry(everyone, windows.TRUSTEE_IS_WELL_KNOWN_GROUP)
	entry.AccessPermissions = windows.GENERIC_READ
	dacl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{entry}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetSecurityInfo(
		handle,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	); err != nil {
		t.Fatal(err)
	}
	defer restorePrivateFileDACL(t, handle)
	if err := validatePrivateFileDACL(handle); err == nil {
		t.Fatal("broad Everyone DACL passed private-file validation")
	}
}

func restorePrivateFileDACL(t testing.TB, handle windows.Handle) {
	t.Helper()
	descriptor, err := privateFileSecurityDescriptor()
	if err != nil {
		t.Errorf("restore private DACL descriptor: %v", err)
		return
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		t.Errorf("restore private DACL: %v", err)
		return
	}
	if err := windows.SetSecurityInfo(
		handle,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	); err != nil {
		t.Errorf("restore private DACL: %v", err)
	}
	runtime.KeepAlive(descriptor)
}

func TestNormalizeWindowsPathLongDriveAndUNC(t *testing.T) {
	longTail := strings.Repeat(`segment\`, 40) + "backup.db.enc"
	for _, test := range []struct {
		name string
		path string
		want string
	}{
		{name: "drive", path: `C:\beamfall\` + longTail, want: `\\?\C:\beamfall\` + longTail},
		{name: "UNC", path: `\\server\share\beamfall\` + longTail, want: `\\?\UNC\server\share\beamfall\` + longTail},
		{name: "extended drive", path: `\\?\C:\beamfall\` + longTail, want: `\\?\C:\beamfall\` + longTail},
		{name: "extended UNC", path: `\\?\UNC\server\share\beamfall\` + longTail, want: `\\?\UNC\server\share\beamfall\` + longTail},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := normalizeWindowsPath(test.path)
			if err != nil {
				t.Fatal(err)
			}
			if got != test.want {
				t.Fatalf("normalizeWindowsPath() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestNormalizeWindowsPathRejectsDeviceNamespace(t *testing.T) {
	for _, path := range []string{`\\?\GLOBALROOT\Device\HarddiskVolume1\backup`, `\\.\PhysicalDrive0`} {
		if normalized, err := normalizeWindowsPath(path); err == nil {
			t.Fatalf("normalizeWindowsPath(%q) = %q, want refusal", path, normalized)
		}
	}
}

func TestPublishPrivateFileRefusesCrossDirectoryMove(t *testing.T) {
	sourceDir := t.TempDir()
	destinationDir := t.TempDir()
	source := filepath.Join(sourceDir, "source")
	destination := filepath.Join(destinationDir, "destination")
	if err := os.WriteFile(source, []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte("destination"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := publishPrivateFile(source, destination); err == nil {
		t.Fatal("cross-directory private publication succeeded")
	}
	if got, err := os.ReadFile(source); err != nil || string(got) != "source" { //nolint:gosec // test-owned path beneath t.TempDir.
		t.Fatalf("source after refusal = %q, %v", got, err)
	}
	if got, err := os.ReadFile(destination); err != nil || string(got) != "destination" { //nolint:gosec // test-owned path beneath t.TempDir.
		t.Fatalf("destination after refusal = %q, %v", got, err)
	}
}

func openPrivateFileSecurityHandle(t testing.TB, path string, access uint32) windows.Handle {
	t.Helper()
	normalized, err := normalizeWindowsPath(path)
	if err != nil {
		t.Fatal(err)
	}
	pointer, err := windows.UTF16PtrFromString(normalized)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(
		pointer,
		access,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		t.Fatal(err)
	}
	return handle
}
