package privatetoken

import (
	"golang.org/x/sys/windows"
	"testing"
)

func TestWindowsRelayTokenIndeterminateSecurity(t *testing.T) {
	if privateToken(windows.InvalidHandle) || privateDescriptor(nil) {
		t.Fatal("indeterminate security accepted")
	}
	for _, sddl := range []string{"O:SYD:PNO_ACCESS_CONTROL", "O:SYD:P", "O:SYD:(A;;FA;;;SY)"} {
		sd, err := windows.SecurityDescriptorFromString(sddl)
		if err != nil {
			t.Fatal(err)
		}
		if privateDescriptor(sd) {
			t.Fatal("null, empty or inheriting DACL accepted")
		}
	}
}
