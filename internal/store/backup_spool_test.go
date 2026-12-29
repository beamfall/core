package store

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestBackupSpoolRoundTripsAndKeepsNoPlaintext(t *testing.T) {
	t.Parallel()
	for _, n := range []int{0, 1, backupSpoolFrame - 1, backupSpoolFrame, 3*backupSpoolFrame + 17} {
		body, marker := backupUploadBody(n), []byte(nil)
		if n > 64 {
			marker = []byte("CORE-0087-SPOOL-MARKER")
			copy(body[n/2:], marker)
		}
		path := filepath.Join(t.TempDir(), ".spool")
		spool, err := writeBackupSpool(path, bytes.NewReader(body))
		if err != nil {
			t.Fatalf("n=%d write: %v", n, err)
		}
		if spool.size != int64(n) {
			t.Fatalf("n=%d size = %d", n, spool.size)
		}
		if marker != nil {
			raw, err := os.ReadFile(path) // #nosec G304 -- test reads its own t.TempDir() file
			if err != nil || bytes.Contains(raw, marker) {
				t.Fatalf("n=%d spool holds plaintext (err %v)", n, err)
			}
		}
		r, err := spool.open()
		if err != nil {
			t.Fatalf("n=%d open: %v", n, err)
		}
		got, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil || !bytes.Equal(got, body) {
			t.Fatalf("n=%d read back %d bytes, err %v", n, len(got), err)
		}
		spool.remove()
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("n=%d spool not removed: %v", n, err)
		}
	}
}

func TestBackupSpoolRejectsTamperingAndTruncation(t *testing.T) {
	t.Parallel()
	body := backupUploadBody(2*backupSpoolFrame + 100)
	cases := map[string]func(raw []byte) []byte{
		"flipped byte":     func(raw []byte) []byte { raw[len(raw)/2] ^= 1; return raw },
		"dropped terminal": func(raw []byte) []byte { return raw[:len(raw)-(4+16)] },
		"cut mid frame":    func(raw []byte) []byte { return raw[:backupSpoolFrame/2] },
		"trailing bytes":   func(raw []byte) []byte { return append(raw, 0) },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), ".spool")
			spool, err := writeBackupSpool(path, bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			defer spool.remove()
			raw, err := os.ReadFile(path) // #nosec G304 -- test reads its own t.TempDir() file
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, mutate(raw), 0o600); err != nil {
				t.Fatal(err)
			}
			r, err := spool.open()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			if _, err := io.ReadAll(r); !errors.Is(err, errBackupSpoolCorrupt) {
				t.Fatalf("read err = %v, want errBackupSpoolCorrupt", err)
			}
		})
	}
}
