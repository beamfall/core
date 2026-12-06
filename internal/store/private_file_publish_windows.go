//go:build windows

package store

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const privateStagingCreateAttempts = 100

var errPrivateFilePermissions = errors.New("private file permissions unavailable")

// createPrivateStagingFile creates the file with its protected DACL already in
// place. Applying an ACL after os.CreateTemp would leave a window in which an
// inherited, potentially broad DACL could expose encrypted library material.
func createPrivateStagingFile(dir string) (*os.File, string, error) {
	descriptor, err := privateFileSecurityDescriptor()
	if err != nil {
		return nil, "", err
	}
	attributes := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: descriptor,
	}
	for range privateStagingCreateAttempts {
		var suffix [16]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return nil, "", err
		}
		name := filepath.Join(dir, ".encrypted-library-backup-"+hex.EncodeToString(suffix[:])+".tmp")
		normalized, err := normalizeWindowsPath(name)
		if err != nil {
			return nil, "", err
		}
		pointer, err := windows.UTF16PtrFromString(normalized)
		if err != nil {
			return nil, "", err
		}
		handle, err := windows.CreateFile(
			pointer,
			windows.GENERIC_READ|windows.GENERIC_WRITE|windows.READ_CONTROL,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
			&attributes,
			windows.CREATE_NEW,
			windows.FILE_ATTRIBUTE_NORMAL,
			0,
		)
		if errors.Is(err, windows.ERROR_FILE_EXISTS) || errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		file := os.NewFile(uintptr(handle), name)
		if file == nil {
			_ = windows.CloseHandle(handle)
			_ = os.Remove(name)
			return nil, "", errPrivateFilePermissions
		}
		if err := validatePrivateFileDACL(handle); err != nil {
			_ = file.Close()
			_ = os.Remove(name)
			return nil, "", err
		}
		return file, name, nil
	}
	return nil, "", errors.New("private staging file name unavailable")
}

func privateFileSecurityDescriptor() (*windows.SECURITY_DESCRIPTOR, error) {
	owner, system, err := privateFileSIDs()
	if err != nil {
		return nil, err
	}
	entries := make([]windows.EXPLICIT_ACCESS, 0, 2)
	var pinner runtime.Pinner
	pinner.Pin(owner)
	defer pinner.Unpin()
	entries = append(entries, privateFileAccessEntry(owner, windows.TRUSTEE_IS_USER))
	if !owner.Equals(system) {
		pinner.Pin(system)
		entries = append(entries, privateFileAccessEntry(system, windows.TRUSTEE_IS_WELL_KNOWN_GROUP))
	}
	dacl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		return nil, err
	}
	descriptor, err := windows.NewSecurityDescriptor()
	if err != nil {
		return nil, err
	}
	if err := descriptor.SetOwner(owner, false); err != nil {
		return nil, err
	}
	if err := descriptor.SetDACL(dacl, true, false); err != nil {
		return nil, err
	}
	if err := descriptor.SetControl(windows.SE_DACL_PROTECTED, windows.SE_DACL_PROTECTED); err != nil {
		return nil, err
	}
	descriptor, err = descriptor.ToSelfRelative()
	runtime.KeepAlive(entries)
	return descriptor, err
}

func privateFileAccessEntry(sid *windows.SID, trusteeType windows.TRUSTEE_TYPE) windows.EXPLICIT_ACCESS {
	return windows.EXPLICIT_ACCESS{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.GRANT_ACCESS,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  trusteeType,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}
}

func privateFileSIDs() (*windows.SID, *windows.SID, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || user == nil || user.User.Sid == nil {
		return nil, nil, errPrivateFilePermissions
	}
	system, err := windows.StringToSid("S-1-5-18")
	if err != nil {
		return nil, nil, errPrivateFilePermissions
	}
	return user.User.Sid, system, nil
}

func validatePrivateFileDACL(handle windows.Handle) error {
	owner, system, err := privateFileSIDs()
	if err != nil {
		return err
	}
	sd, err := windows.GetSecurityInfo(
		handle,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil || sd == nil {
		return errPrivateFilePermissions
	}
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		return errPrivateFilePermissions
	}
	actualOwner, _, err := sd.Owner()
	if err != nil || actualOwner == nil || (!actualOwner.Equals(owner) && !actualOwner.Equals(system)) {
		return errPrivateFilePermissions
	}
	dacl, _, err := sd.DACL()
	wantCount := uint16(2)
	if owner.Equals(system) {
		wantCount = 1
	}
	if err != nil || dacl == nil || dacl.AceCount != wantCount {
		return errPrivateFilePermissions
	}
	seenOwner := false
	seenSystem := false
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil || ace == nil ||
			ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE ||
			ace.Header.AceFlags != 0 ||
			ace.Mask != windows.GENERIC_ALL {
			return errPrivateFilePermissions
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		switch {
		case sid.Equals(owner) && !seenOwner:
			seenOwner = true
		case sid.Equals(system) && !seenSystem:
			seenSystem = true
		default:
			return errPrivateFilePermissions
		}
	}
	if !seenOwner || (!owner.Equals(system) && !seenSystem) {
		return errPrivateFilePermissions
	}
	return nil
}

// normalizeWindowsPath returns an absolute extended-length path so Win32 file
// publication does not reintroduce MAX_PATH limits. Device namespaces are not
// valid private-file destinations and are rejected rather than reinterpreted.
func normalizeWindowsPath(path string) (string, error) {
	absolute := path
	if filepath.IsAbs(path) {
		absolute = filepath.Clean(path)
	} else {
		var err error
		absolute, err = filepath.Abs(path)
		if err != nil {
			return "", err
		}
	}
	switch {
	case len(absolute) >= len(`\\?\UNC\`) && strings.EqualFold(absolute[:len(`\\?\UNC\`)], `\\?\UNC\`):
		return `\\?\UNC\` + absolute[len(`\\?\UNC\`):], nil
	case strings.HasPrefix(absolute, `\\?\`):
		tail := absolute[len(`\\?\`):]
		if len(tail) < 3 || tail[1] != ':' || (tail[2] != '\\' && tail[2] != '/') {
			return "", errors.New("private file path uses a device namespace")
		}
		return `\\?\` + tail, nil
	case strings.HasPrefix(absolute, `\\.\`), strings.HasPrefix(absolute, `\??\`):
		return "", errors.New("private file path uses a device namespace")
	case strings.HasPrefix(absolute, `\\`):
		return `\\?\UNC\` + strings.TrimPrefix(absolute, `\\`), nil
	default:
		volume := filepath.VolumeName(absolute)
		if len(volume) != 2 || volume[1] != ':' {
			return "", errors.New("private file path is not absolute")
		}
		return `\\?\` + absolute, nil
	}
}

func sameWindowsDirectory(source, destination string) (bool, error) {
	sourceDir, err := normalizeWindowsPath(filepath.Dir(source))
	if err != nil {
		return false, err
	}
	destinationDir, err := normalizeWindowsPath(filepath.Dir(destination))
	if err != nil {
		return false, err
	}
	return strings.EqualFold(sourceDir, destinationDir), nil
}

// publishPrivateFile installs an fsynced private file and asks Windows not to
// return until the move has been flushed to disk. Go opens directories with
// read access, while FlushFileBuffers requires a writable handle, so the POSIX
// directory-fsync sequence is not available through os.File.Sync on Windows.
// MOVEFILE_WRITE_THROUGH is the strongest supported same-volume publication
// barrier and avoids turning a successful rollback copy into an access-denied
// migration failure solely because a directory handle cannot be flushed.
func publishPrivateFile(source, destination string) error {
	sameDir, err := sameWindowsDirectory(source, destination)
	if err != nil {
		return err
	}
	if !sameDir {
		return errors.New("private file publication requires one directory")
	}
	source, err = normalizeWindowsPath(source)
	if err != nil {
		return err
	}
	destination, err = normalizeWindowsPath(destination)
	if err != nil {
		return err
	}
	from, err := windows.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(destination)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

// syncPublishedDirectory is a no-op because publishPrivateFile's write-through
// move is the Windows durability barrier. Attempting os.File.Sync on the
// read-only directory handle would fail even after a successful publication.
func syncPublishedDirectory(string) error {
	return nil
}
