package relaytest

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// WriteToken provisions a synthetic token with an explicit, protected file ACL.
func WriteToken(dir, token string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sid := user.User.Sid.String()
	acl := "(A;;FA;;;" + sid + ")"
	if sid != "S-1-5-18" {
		acl += "(A;;FA;;;SY)"
	}
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P" + acl)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "relay-token")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, user.User.Sid, nil, dacl, nil)
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(token), 0o600)
}
