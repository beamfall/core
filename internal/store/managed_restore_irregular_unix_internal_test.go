//go:build unix

package store

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

// CORE-4770: an entry that is neither a regular file nor a folder (here a FIFO,
// standing in for a Windows junction's ModeIrregular) is refused at validation.
func TestRestoreManagedPathRefusesIrregularEntry(t *testing.T) {
	st, trash, original, _ := restoreRaceFixture(t)
	if err := os.Remove(trash.TrashPath); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(trash.TrashPath, 0o600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	moved := false
	managedRestoreBeforeMove = func() { moved = true }
	t.Cleanup(func() { managedRestoreBeforeMove = nil })
	if err := restoreForRace(st, trash); !errors.Is(err, errManagedPathIdentity) {
		t.Fatalf("restore of a FIFO entry = %v, want errManagedPathIdentity", err)
	}
	if moved {
		t.Fatal("restore reached the move before refusing the FIFO entry, want refusal at validation")
	}
	if _, err := os.Lstat(original); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused restore left something at the Library path: %v", err)
	}
}

// CORE-4770: an irregular entry swapped in after validation is put back, not
// published.
func TestRestoreManagedPathRaceSwappedIrregularEntryNotPublished(t *testing.T) {
	st, trash, original, _ := restoreRaceFixture(t)
	setRestoreBeforeMove(t, func() {
		if err := os.Rename(trash.TrashPath, trash.TrashPath+".real"); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(trash.TrashPath, 0o600); err != nil {
			t.Fatal(err)
		}
	})
	if err := restoreForRace(st, trash); !errors.Is(err, errManagedPathIdentity) {
		t.Fatalf("restore of a swapped-in FIFO = %v, want errManagedPathIdentity", err)
	}
	if _, err := os.Lstat(original); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused restore left something at the Library path: %v", err)
	}
	if info, err := os.Lstat(trash.TrashPath); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("refused restore did not return the FIFO to the trash: %v, %v", info, err)
	}
}
