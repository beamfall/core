package backup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// swapAfterFirstGet serves the stored object on the first Get of key and
// replacement on every later Get: a bucket object replaced between two reads
// of one restore (CORE-3964).
type swapAfterFirstGet struct {
	*memBucket
	key         string
	replacement []byte
	mu          sync.Mutex
	gets        int
}

func (b *swapAfterFirstGet) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	rc, err := b.memBucket.Get(ctx, key)
	if key == b.key {
		b.mu.Lock()
		b.gets++
		if b.gets == 1 {
			b.memBucket.mu.Lock()
			b.objects[key] = b.replacement
			b.memBucket.mu.Unlock()
		}
		b.mu.Unlock()
	}
	return rc, err
}

func TestFreshnessCheckedRestoreDecryptsTheBytesItVerified(t *testing.T) {
	f := newFreshFixture(t)
	f.backup(t, "lib/snap", "old")
	old := f.bucket.rawBytes("lib/snap")
	f.backup(t, "lib/snap", "new")
	current := f.bucket.rawBytes("lib/snap")

	t.Run("swap after verification restores the verified bytes", func(t *testing.T) {
		f.bucket.objects[bucketKey("lib/snap")] = current
		swap := &swapAfterFirstGet{memBucket: f.bucket, key: bucketKey("lib/snap"), replacement: old}
		var out bytes.Buffer
		err := NewService(swap).WithFreshness(*f.svc.fresh).Restore(context.Background(), f.key, "lib/snap", &out)
		if err != nil || out.String() != "new" {
			t.Fatalf("restore = %q, %v; want the verified generation %q", out.String(), err, "new")
		}
	})

	t.Run("older object read first fails closed with no plaintext", func(t *testing.T) {
		f.bucket.objects[bucketKey("lib/snap")] = old
		swap := &swapAfterFirstGet{memBucket: f.bucket, key: bucketKey("lib/snap"), replacement: current}
		var out bytes.Buffer
		err := NewService(swap).WithFreshness(*f.svc.fresh).Restore(context.Background(), f.key, "lib/snap", &out)
		if !errors.Is(err, ErrFreshnessMismatch) || out.Len() != 0 {
			t.Fatalf("restore = %q, %v; want ErrFreshnessMismatch and no plaintext", out.String(), err)
		}
	})
}

func TestAdoptCurrentRecordsTheBytesItDecrypted(t *testing.T) {
	f := newFreshFixture(t)
	f.backup(t, "lib/snap", "payload")
	good := f.bucket.rawBytes("lib/snap")
	if err := os.RemoveAll(f.dir); err != nil {
		t.Fatal(err)
	}
	damaged := bytes.Clone(good)
	damaged[len(damaged)-1] ^= 0xff
	swap := &swapAfterFirstGet{memBucket: f.bucket, key: bucketKey("lib/snap"), replacement: damaged}
	if err := NewService(swap).WithFreshness(*f.svc.fresh).AdoptCurrent(context.Background(), f.key, "lib/snap"); err != nil {
		t.Fatalf("adopt: %v", err)
	}
	f.bucket.objects[bucketKey("lib/snap")] = good
	if got, err := f.restore("lib/snap"); err != nil || got != "payload" {
		t.Fatalf("restore after adopt = %q, %v; the receipt must vouch for the decrypted bytes", got, err)
	}
}

func TestReplicatorManifestDecryptsTheBytesItVerified(t *testing.T) {
	key := mintTestKey(t)
	bucket := newMemBucket()
	receipts := FileReceiptStore{Dir: filepath.Join(t.TempDir(), "r")}
	rep, err := NewReplicator(ReplicationOptions{Enabled: true, Bucket: bucket, Key: key, SetID: "set-1", Receipts: receipts})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	m := ReplicationManifest{Version: replicationManifestVersion, SetID: "set-1"}
	if err := rep.sealManifest(ctx, &m); err != nil {
		t.Fatal(err)
	}
	old := bucket.rawBytes(rep.manifestBackupID())
	m2 := m
	m2.Objects = []ReplicationManifestObject{{BackupID: "x"}}
	if err := rep.sealManifest(ctx, &m2); err != nil {
		t.Fatal(err)
	}
	swap := &swapAfterFirstGet{memBucket: bucket, key: rep.manifestKey(), replacement: old}
	swapped, err := NewReplicator(ReplicationOptions{Enabled: true, Bucket: swap, Key: key, SetID: "set-1", Receipts: receipts})
	if err != nil {
		t.Fatal(err)
	}
	got, err := swapped.loadManifest(ctx)
	if err != nil || len(got.Objects) != 1 {
		t.Fatalf("loadManifest = %d objects, %v; want the verified manifest with 1 object", len(got.Objects), err)
	}
}

func TestReplicatorRestoreNeverHandsUnverifiedObjectToHandler(t *testing.T) {
	key := mintTestKey(t)
	bucket := newMemBucket()
	ctx := context.Background()
	rep, err := NewReplicator(ReplicationOptions{Enabled: true, Bucket: bucket, Key: key, SetID: "set-1", MaxAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	first, err := rep.Replicate(ctx, []ReplicationObject{{Name: "catalog", Open: ReplicationBytesSource([]byte("old catalog"))}})
	if err != nil {
		t.Fatal(err)
	}
	object := first.Objects[0]
	old := bucket.rawBytes(object.BackupID)
	delete(bucket.objects, object.ReceiptKey) // force a fresh upload instead of a resume
	if _, err := rep.Replicate(ctx, []ReplicationObject{{Name: "catalog", Open: ReplicationBytesSource([]byte("new catalog"))}}); err != nil {
		t.Fatal(err)
	}

	restoreAll := func(bucket BucketClient) (string, bool, error) {
		rep, err := NewReplicator(ReplicationOptions{Enabled: true, Bucket: bucket, Key: key, SetID: "set-1", MaxAttempts: 1})
		if err != nil {
			t.Fatal(err)
		}
		var delivered []byte
		invoked := false
		err = rep.Restore(ctx, func(_ ReplicationManifestObject, r io.Reader) error {
			invoked = true
			delivered, _ = io.ReadAll(r)
			return nil
		})
		return string(delivered), invoked, err
	}

	t.Run("older valid object never reaches the handler", func(t *testing.T) {
		current := bucket.rawBytes(object.BackupID)
		bucket.objects[object.ObjectKey] = old
		defer func() { bucket.objects[object.ObjectKey] = current }()
		got, invoked, err := restoreAll(bucket)
		if !errors.Is(err, ErrManifestIntegrity) {
			t.Fatalf("restore error = %v; want ErrManifestIntegrity", err)
		}
		if invoked || got != "" {
			t.Fatalf("handler invoked=%v with %q for an object that failed verification", invoked, got)
		}
	})

	t.Run("swap after the staged read restores the verified bytes", func(t *testing.T) {
		current := bucket.rawBytes(object.BackupID)
		defer func() { bucket.objects[object.ObjectKey] = current }()
		got, _, err := restoreAll(&swapAfterFirstGet{memBucket: bucket, key: object.ObjectKey, replacement: old})
		if err != nil || got != "new catalog" {
			t.Fatalf("restore = %q, %v; want the verified %q", got, err, "new catalog")
		}
	})
}
