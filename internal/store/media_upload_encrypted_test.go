package store_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// plaintextMarker is a byte run no catalog page or sidecar would contain.
var plaintextMarker = []byte("CORE-3813-PLAINTEXT-MARKER-9f2c41d7")

// encryptedUploadFixture opens a store whose data dir the test can scan, with
// one root on library-local, and starts a session there that an interrupted
// chunk leaves part-way staged with the marker on disk.
func encryptedUploadFixture(t *testing.T) (*store.Store, string, store.MediaUpload, store.LibraryFilter) {
	t.Helper()
	ctx := context.Background()
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	if err := st.SetLibraryRoots(ctx, "library-local", []string{t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true}
	now := time.Now()
	body := bytes.Repeat(plaintextMarker, 64)
	upload, err := st.CreateMediaUpload(ctx, "library-local", "clip.mp4", "", int64(len(body))*2, filter, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendMediaUploadChunk(ctx, upload.ID, 0, &failingReader{data: body}, filter, now); err == nil {
		t.Fatal("interrupted chunk reported success")
	}
	if !dirHoldsMarker(t, dataDir) {
		t.Fatal("precondition: the staged bytes should be plaintext before the Library is Encrypted")
	}
	return st, dataDir, upload, filter
}

// dirHoldsMarker reports whether any regular file under dir contains the marker.
func dirHoldsMarker(t *testing.T, dir string) bool {
	t.Helper()
	found := false
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || found || !d.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path) // #nosec G304 G122 -- test walks its own temp dir
		if err != nil {
			return err
		}
		found = bytes.Contains(data, plaintextMarker)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestMediaUploadEncryptingLibraryDiscardsPlaintextStaging(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, dataDir, upload, filter := encryptedUploadFixture(t)
	if err := st.SetLibraryBacking(ctx, "library-local", false, true); err != nil {
		t.Fatal(err)
	}
	if dirHoldsMarker(t, dataDir) {
		t.Fatal("plaintext staging survived the Library turning Encrypted")
	}
	now := time.Now()
	if _, err := st.MediaUploadStatus(ctx, upload.ID, filter, now); !errors.Is(err, store.ErrMediaUploadNotFound) {
		t.Fatalf("status after encryption = %v, want ErrMediaUploadNotFound", err)
	}
	if _, err := st.AppendMediaUploadChunk(ctx, upload.ID, 0, bytes.NewReader(plaintextMarker), filter, now); !errors.Is(err, store.ErrMediaUploadNotFound) {
		t.Fatalf("append after encryption = %v, want ErrMediaUploadNotFound", err)
	}
	if _, err := st.CreateMediaUpload(ctx, "library-local", "next.mp4", "", 8, filter, now); err == nil {
		t.Fatal("a new session opened in an Encrypted Library")
	}
	if dirHoldsMarker(t, dataDir) {
		t.Fatal("an upload call staged plaintext for an Encrypted Library")
	}
}

// A discard the encryption change could not finish (the process died, or a
// remove failed) is caught by the next session access or periodic sweep.
func TestMediaUploadSweepAndAccessDiscardEncryptedLibraryStaging(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, dataDir, upload, filter := encryptedUploadFixture(t)
	staging := filepath.Join(dataDir, "media-upload-staging")
	saved := map[string][]byte{}
	for _, name := range []string{upload.ID + ".part", upload.ID + ".json"} {
		data, err := os.ReadFile(filepath.Join(staging, name)) // #nosec G304 -- test temp dir
		if err != nil {
			t.Fatal(err)
		}
		saved[name] = data
	}
	restore := func() {
		t.Helper()
		for name, data := range saved {
			if err := os.WriteFile(filepath.Join(staging, name), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := st.SetLibraryBacking(ctx, "library-local", false, true); err != nil {
		t.Fatal(err)
	}

	restore()
	if err := st.SweepMediaUploads(time.Now()); err != nil {
		t.Fatal(err)
	}
	if dirHoldsMarker(t, dataDir) {
		t.Fatal("the periodic sweep kept plaintext staging for an Encrypted Library")
	}

	restore()
	if _, err := st.CommitMediaUpload(ctx, upload.ID, "", store.MediaUploadKeepBoth, filter, time.Now()); !errors.Is(err, store.ErrMediaUploadNotFound) {
		t.Fatalf("commit into an Encrypted Library = %v, want ErrMediaUploadNotFound", err)
	}
	if dirHoldsMarker(t, dataDir) {
		t.Fatal("a refused commit kept plaintext staging for an Encrypted Library")
	}
}
