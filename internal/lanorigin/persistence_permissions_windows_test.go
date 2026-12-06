//go:build windows

package lanorigin

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"golang.org/x/sys/windows"
)

func assertPrivatePath(t *testing.T, path string, directory bool) {
	t.Helper()
	pointer, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(
		pointer,
		windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	inheritance := uint32(0)
	if directory {
		inheritance = privateDirectoryInheritance
	}
	if err := validatePrivateDACL(handle, inheritance); err != nil {
		t.Fatalf("%q private DACL: %v", path, err)
	}
}

func secureTestPath(t *testing.T, store *EncryptedStore, name string) {
	t.Helper()
	file, err := store.root.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := secureRootFile(store.root, name, file); err != nil {
		t.Fatal(err)
	}
}

func TestEncryptedStoreRejectsUnprotectedWindowsStateDACL(t *testing.T) {
	dataDir := t.TempDir()
	store := openTestEncryptedStore(t, dataDir, make([]byte, persistKeyBytes))
	if _, err := store.CompareAndSwap(t.Context(), 0, testStoreState(t, 1)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dataDir, persistRootName, persistDirName, persistFileName)
	everyone, err := windows.StringToSid("S-1-1-0")
	if err != nil {
		t.Fatal(err)
	}
	var pinner runtime.Pinner
	pinner.Pin(everyone)
	defer pinner.Unpin()
	entry := privateAccessEntry(everyone, 0, windows.TRUSTEE_IS_WELL_KNOWN_GROUP)
	dacl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{entry}, nil)
	if err != nil {
		t.Fatal(err)
	}
	pointer, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(
		pointer,
		windows.WRITE_DAC,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		_ = windows.CloseHandle(handle)
		t.Fatal(err)
	}
	if err := windows.CloseHandle(handle); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(t.Context()); !errors.Is(err, ErrStoreCorrupt) {
		t.Fatalf("Load with broad DACL = %v", err)
	}
}
