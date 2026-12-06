//go:build windows

package lanorigin

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

const privateDirectoryInheritance = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE

// secureRootDirectory replaces inherited access with an owner/SYSTEM-only,
// protected DACL and verifies it through the opened directory handle before
// the directory can be used by the store.
func secureRootDirectory(root *os.Root, name string) error {
	file, err := root.Open(name)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.IsDir() {
		return ErrStoreUnavailable
	}
	return setAndValidatePrivateDACL(root, name, file, privateDirectoryInheritance)
}

func secureRootFile(root *os.Root, name string, file *os.File) error {
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return ErrStoreUnavailable
	}
	return setAndValidatePrivateDACL(root, name, file, 0)
}

func validatePrivateFile(file *os.File) error {
	return validatePrivateDACL(windows.Handle(file.Fd()), 0)
}

func setAndValidatePrivateDACL(root *os.Root, name string, reference *os.File, inheritance uint32) error {
	secured, err := openSecurityHandle(root, name, reference)
	if err != nil {
		return err
	}
	defer secured.Close()
	owner, system, err := privateSIDs()
	if err != nil {
		return err
	}
	entries := make([]windows.EXPLICIT_ACCESS, 0, 2)
	var pinner runtime.Pinner
	pinner.Pin(owner)
	defer pinner.Unpin()
	entries = append(entries, privateAccessEntry(owner, inheritance, windows.TRUSTEE_IS_USER))
	if !owner.Equals(system) {
		pinner.Pin(system)
		entries = append(entries, privateAccessEntry(system, inheritance, windows.TRUSTEE_IS_WELL_KNOWN_GROUP))
	}
	dacl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		return err
	}
	if err := windows.SetSecurityInfo(
		windows.Handle(secured.Fd()),
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	); err != nil {
		return err
	}
	runtime.KeepAlive(entries)
	return validatePrivateDACL(windows.Handle(secured.Fd()), inheritance)
}

func privateAccessEntry(sid *windows.SID, inheritance uint32, trusteeType windows.TRUSTEE_TYPE) windows.EXPLICIT_ACCESS {
	return windows.EXPLICIT_ACCESS{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       inheritance,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  trusteeType,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}
}

func validatePrivateDACL(handle windows.Handle, inheritance uint32) error {
	owner, system, err := privateSIDs()
	if err != nil {
		return err
	}
	sd, err := windows.GetSecurityInfo(
		handle,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil || sd == nil {
		return ErrStoreCorrupt
	}
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		return ErrStoreCorrupt
	}
	actualOwner, _, err := sd.Owner()
	if err != nil || actualOwner == nil || (!actualOwner.Equals(owner) && !actualOwner.Equals(system)) {
		return ErrStoreCorrupt
	}
	dacl, _, err := sd.DACL()
	wantCount := uint16(2)
	if owner.Equals(system) {
		wantCount = 1
	}
	if err != nil || dacl == nil || dacl.AceCount != wantCount {
		return ErrStoreCorrupt
	}
	seenOwner := false
	seenSystem := false
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil || ace == nil ||
			ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE ||
			uint32(ace.Header.AceFlags) != inheritance ||
			ace.Mask != windows.GENERIC_ALL {
			return ErrStoreCorrupt
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		switch {
		case sid.Equals(owner) && !seenOwner:
			seenOwner = true
		case sid.Equals(system) && !seenSystem:
			seenSystem = true
		default:
			return ErrStoreCorrupt
		}
	}
	if !seenOwner || (!owner.Equals(system) && !seenSystem) {
		return ErrStoreCorrupt
	}
	return nil
}

func privateSIDs() (*windows.SID, *windows.SID, error) {
	owner, err := currentProcessOwnerSID()
	if err != nil {
		return nil, nil, ErrStoreUnavailable
	}
	system, err := windows.StringToSid("S-1-5-18")
	if err != nil {
		return nil, nil, ErrStoreUnavailable
	}
	return owner, system, nil
}

type tokenOwner struct {
	SID *windows.SID
}

// currentProcessOwnerSID returns the token's default owner rather than merely
// its user SID. Elevated Windows tokens may legitimately use an owner-capable
// group as the default owner for new filesystem objects.
func currentProcessOwnerSID() (*windows.SID, error) {
	token := windows.GetCurrentProcessToken()
	var size uint32
	err := windows.GetTokenInformation(token, windows.TokenOwner, nil, 0, &size)
	if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) || size < uint32(unsafe.Sizeof(tokenOwner{})) {
		return nil, ErrStoreUnavailable
	}
	buffer := make([]byte, size)
	if err := windows.GetTokenInformation(token, windows.TokenOwner, &buffer[0], size, &size); err != nil {
		return nil, ErrStoreUnavailable
	}
	owner := (*tokenOwner)(unsafe.Pointer(&buffer[0])).SID
	if owner == nil || !owner.IsValid() {
		return nil, ErrStoreUnavailable
	}
	copy, err := owner.Copy()
	if err != nil {
		return nil, ErrStoreUnavailable
	}
	return copy, nil
}

// openSecurityHandle obtains READ_CONTROL/WRITE_DAC without giving up the
// os.Root identity boundary. The absolute handle is accepted only when it is
// the same object as the already-opened root-relative reference.
func openSecurityHandle(root *os.Root, name string, reference *os.File) (*os.File, error) {
	path := filepath.Join(root.Name(), name)
	pointer, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(
		pointer,
		windows.READ_CONTROL|windows.WRITE_DAC,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return nil, err
	}
	secured := os.NewFile(uintptr(handle), path)
	if secured == nil {
		_ = windows.CloseHandle(handle)
		return nil, ErrStoreUnavailable
	}
	referenceInfo, referenceErr := reference.Stat()
	securedInfo, securedErr := secured.Stat()
	if referenceErr != nil || securedErr != nil || !os.SameFile(referenceInfo, securedInfo) {
		_ = secured.Close()
		return nil, ErrStoreUnavailable
	}
	return secured, nil
}

// publishRootFile uses the strongest Windows same-volume atomic publication
// barrier. Both names and their directory are identity-checked against the
// os.Root handles first; protected directory ACLs prevent an untrusted local
// user from replacing the checked directory before MoveFileEx executes.
func publishRootFile(root *os.Root, source, destination string) error {
	if err := validateNamedRootIdentity(root, source, true); err != nil {
		return err
	}
	if err := validateNamedRootIdentity(root, destination, false); err != nil {
		return err
	}
	if err := validateNamedRootIdentity(root, ".", true); err != nil {
		return err
	}
	from, err := windows.UTF16PtrFromString(filepath.Join(root.Name(), source))
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(filepath.Join(root.Name(), destination))
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

func validateNamedRootIdentity(root *os.Root, name string, required bool) error {
	reference, err := root.Open(name)
	if errors.Is(err, os.ErrNotExist) && !required {
		_, pathErr := os.Lstat(filepath.Join(root.Name(), name))
		if errors.Is(pathErr, os.ErrNotExist) {
			return nil
		}
		return ErrStoreUnavailable
	}
	if err != nil {
		return err
	}
	defer reference.Close()
	pathFile, err := os.Open(filepath.Join(root.Name(), name))
	if err != nil {
		return err
	}
	defer pathFile.Close()
	referenceInfo, referenceErr := reference.Stat()
	pathInfo, pathErr := pathFile.Stat()
	if referenceErr != nil || pathErr != nil || !os.SameFile(referenceInfo, pathInfo) {
		return ErrStoreUnavailable
	}
	return nil
}

// MoveFileEx with MOVEFILE_WRITE_THROUGH is the Windows durability barrier.
// File.Sync on the read-only directory handle returned by os.Root is rejected
// by Windows, so attempting a POSIX directory fsync would make the store
// unusable after a successful publication.
func syncRoot(*os.Root) error { return nil }
