package remoteaccess

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsRelayToken(t *testing.T) {
	dir := t.TempDir()
	drive, err := windows.UTF16PtrFromString(filepath.VolumeName(dir) + "\\")
	if err != nil {
		t.Fatal(err)
	}
	fs := make([]uint16, 256)
	if err := windows.GetVolumeInformation(drive, nil, 0, nil, nil, nil, &fs[0], uint32(len(fs))); err != nil {
		t.Fatal(err)
	}
	t.Logf("fixture volume %s", windows.UTF16ToString(fs))
	c := newConfiguredRelay(t, dir)
	c.dial = func(context.Context, string) (net.Conn, error) {
		t.Fatal("dialed with invalid secret")
		return nil, nil
	}
	const fixture = "test-carrier-secret"
	checkRefusal := func(want string) {
		t.Helper()
		_, err := c.Connect(context.Background())
		state, reason := c.Status()
		if err == nil || state != RelayError || !strings.Contains(reason, want) {
			t.Fatal("expected local token refusal")
		}
		for _, msg := range []string{reason, err.Error()} {
			if strings.Contains(msg, fixture) || strings.Contains(msg, dir) {
				t.Fatal("token or path disclosed")
			}
		}
	}
	checkRefusal("private regular file")
	writeSecret(t, dir, "  ")
	checkRefusal("empty")
	writeSecret(t, dir, "  "+fixture)
	got, err := c.resolveToken()
	if err != nil || !bytes.Equal(got, []byte(fixture)) {
		t.Fatal("private token did not load and trim")
	}
	// Add a readable Everyone grant to the otherwise private file.
	path := filepath.Join(dir, relayTokenFile)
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
	if data, err := os.ReadFile(path); err != nil || !bytes.Contains(data, []byte(fixture)) {
		t.Fatal("fixture no longer readable")
	}
	checkRefusal("private regular file")
}

func TestWindowsRelayTokenIndeterminateSecurity(t *testing.T) {
	if privateRelayToken(windows.InvalidHandle) || privateRelayDescriptor(nil) {
		t.Fatal("indeterminate security accepted")
	}
	for _, sddl := range []string{"O:SYD:PNO_ACCESS_CONTROL", "O:SYD:P", "O:SYD:(A;;FA;;;SY)"} {
		sd, err := windows.SecurityDescriptorFromString(sddl)
		if err != nil {
			t.Fatal(err)
		}
		if privateRelayDescriptor(sd) {
			t.Fatal("null, empty or inheriting DACL accepted")
		}
	}
}

func TestWindowsRelayTokenRejectsReparsePoint(t *testing.T) {
	dir := t.TempDir()
	writeSecret(t, dir, "fixture")
	target := filepath.Join(dir, relayTokenFile)
	link := filepath.Join(t.TempDir(), relayTokenFile)
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := readRelaySecret(link); err == nil {
		t.Fatal("followed a token symlink")
	}
}
