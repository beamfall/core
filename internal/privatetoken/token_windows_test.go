package privatetoken

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsRelayTokenIndeterminateSecurity(t *testing.T) {
	if privateToken(windows.InvalidHandle) || privateDescriptor(nil) {
		t.Fatal("indeterminate security accepted")
	}
	for _, sddl := range []string{"O:SYD:PNO_ACCESS_CONTROL", "O:SYD:P", "O:SYD:(A;;FA;;;SY)", "O:SYD:P(A;ID;FA;;;SY)"} {
		sd, err := windows.SecurityDescriptorFromString(sddl)
		if err != nil {
			t.Fatal(err)
		}
		if privateDescriptor(sd) {
			t.Fatal("null, empty or inheriting DACL accepted")
		}
	}
}

func TestWindowsRejectedCreateRemovesOnlyNewFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".stream-token.key.fixture")
	name, err := tokenPath(path)
	if err != nil {
		t.Fatal(err)
	}
	// A normal inherited DACL is not a protected credential DACL.
	handle, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE|windows.DELETE, 0, nil, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if privateToken(handle) {
		_ = windows.CloseHandle(handle)
		t.Fatal("fixture unexpectedly private")
	}
	if f, err := validateCreatedToken(handle, path); f != nil || !errors.Is(err, ErrPrivateToken) {
		t.Fatal("accepted unsafe creation")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rejected new file left behind")
	}
	if err := Write(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := Write(path, []byte("second")); err == nil {
		t.Fatal("replaced existing credential")
	}
	data, err := ReadStreamKey(path)
	if err != nil || string(data) != "first" {
		t.Fatal("existing credential changed")
	}
}

func TestWindowsTokenLongPaths(t *testing.T) {
	dir := filepath.Join(t.TempDir(), strings.Repeat("directory\\", 35))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "relay-token")
	if len(path) <= windows.MAX_PATH {
		t.Fatal("fixture needs an extended-length path")
	}
	if err := Write(path, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	if data, err := ReadForDial(path); err != nil || string(data) != "fixture" {
		t.Fatal("long credential path did not round trip")
	}
	f, err := CreateStreamTemp(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadStreamKey(f.Name()); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsTokenPathNamespaces(t *testing.T) {
	for _, pair := range [][2]string{
		{`C:\dir\file`, `\\?\C:\dir\file`},
		{`\\server\share\file`, `\\?\UNC\server\share\file`},
	} {
		for _, path := range pair {
			name, err := tokenPath(path)
			if err != nil || windows.UTF16PtrToString(name) != pair[1] {
				t.Fatal("invalid extended-length path conversion")
			}
		}
	}
	for _, path := range []string{`\\.\PhysicalDrive0`, `\\?\GLOBALROOT\Device\HarddiskVolume1\file`, `\??\C:\file`} {
		if _, err := tokenPath(path); err == nil {
			t.Fatal("unexpected device path accepted")
		}
	}
}
