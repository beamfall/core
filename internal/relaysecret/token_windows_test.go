package relaysecret

import (
	"golang.org/x/sys/windows"
	"testing"
)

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
