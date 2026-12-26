package privatetoken

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

func ReadForDial(path string) ([]byte, error) {
	data, err := ReadSaved(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrPrivateToken
	}
	if err != nil {
		return nil, err
	}
	token := bytes.TrimSpace(data)
	if len(token) == 0 {
		return nil, errors.New("relay token is empty")
	}
	return token, nil
}

func ReadSaved(path string) ([]byte, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, ErrPrivateToken
	}
	// Open the final component itself and keep the handle through validation
	// and reading. Allow removal of a first-boot temporary hard link.
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, os.ErrNotExist
	}
	if err != nil {
		return nil, ErrPrivateToken
	}
	file := os.NewFile(uintptr(handle), path)
	defer file.Close()
	if !privateToken(handle) {
		return nil, ErrPrivateToken
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, errors.New("token unreadable")
	}
	return data, nil
}

// Match the private-file policy in internal/store. For files Windows maps
// GENERIC_ALL to FILE_ALL_ACCESS when persisting an ACL on NTFS.
func privateToken(handle windows.Handle) bool {
	kind, err := windows.GetFileType(handle)
	if err != nil || kind != windows.FILE_TYPE_DISK {
		return false
	}
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(handle, &info) != nil || info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DEVICE) != 0 {
		return false
	}
	sd, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	return err == nil && privateDescriptor(sd)
}

func privateDescriptor(sd *windows.SECURITY_DESCRIPTOR) bool {
	if sd == nil {
		return false
	}
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		return false
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil {
		return false
	}
	owner := user.User.Sid
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return false
	}
	actualOwner, _, err := sd.Owner()
	if err != nil || actualOwner == nil || (!actualOwner.Equals(owner) && !actualOwner.Equals(system)) {
		return false
	}
	dacl, _, err := sd.DACL()
	want := uint16(2)
	if owner.Equals(system) {
		want = 1
	}
	if err != nil || dacl == nil || dacl.AceCount != want {
		return false
	}
	const fileAllAccess = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1ff
	var seenOwner, seenSystem bool
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil || ace == nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags != 0 || (ace.Mask != fileAllAccess && ace.Mask != windows.GENERIC_ALL) {
			return false
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)) // #nosec G103 -- ACCESS_ALLOWED_ACE stores the SID inline at SidStart
		switch {
		case sid.Equals(owner) && !seenOwner:
			seenOwner = true
		case sid.Equals(system) && !seenSystem:
			seenSystem = true
		default:
			return false
		}
	}
	return seenOwner && (seenSystem || owner.Equals(system))
}

// Set permissions at creation, then verify the resulting handle before
// writing any credential bytes. Never repair ACLs on pre-existing files.
func createToken(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, ErrPrivateToken
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil {
		return nil, ErrPrivateToken
	}
	sid := user.User.Sid.String()
	acl := "(A;;FA;;;" + sid + ")"
	if sid != "S-1-5-18" {
		acl += "(A;;FA;;;SY)"
	}
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P" + acl)
	if err != nil {
		return nil, ErrPrivateToken
	}
	attrs := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE|windows.DELETE, 0, &attrs, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, ErrPrivateToken
	}
	return validateCreatedToken(handle, path)
}

// This handle comes exclusively from CREATE_NEW. Mark only this file for
// deletion before closing it, never a new occupant of its former path.
func validateCreatedToken(handle windows.Handle, path string) (*os.File, error) {
	if !privateToken(handle) {
		remove := byte(1)
		err := windows.SetFileInformationByHandle(handle, windows.FileDispositionInfo, &remove, 1)
		return nil, errors.Join(ErrPrivateToken, err, windows.CloseHandle(handle))
	}
	return os.NewFile(uintptr(handle), path), nil
}

func ReadStreamKey(path string) ([]byte, error) {
	return ReadSaved(path)
}

func CreateStreamTemp(dataDir string) (*os.File, error) {
	return createToken(filepath.Join(dataDir, ".stream-token.key."+rand.Text()))
}
