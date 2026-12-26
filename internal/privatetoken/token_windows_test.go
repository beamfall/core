package privatetoken

import (
	"errors"
	"os"
	"path/filepath"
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
	name, err := windows.UTF16PtrFromString(path)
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
