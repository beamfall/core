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

type freshFixture struct {
	bucket *memBucket
	svc    *Service
	key    BackupKey
	pub    PublicWrapKey
	dir    string
}

func newFreshFixture(t *testing.T) freshFixture {
	t.Helper()
	key := mintTestKey(t)
	pub, err := key.PublicWrapKey()
	if err != nil {
		t.Fatal(err)
	}
	bucket := newMemBucket()
	dir := filepath.Join(t.TempDir(), "receipts")
	svc := NewService(bucket).WithFreshness(FreshnessConfig{Store: FileReceiptStore{Dir: dir}, Recipient: pub})
	return freshFixture{bucket: bucket, svc: svc, key: key, pub: pub, dir: dir}
}

func (f freshFixture) backup(t *testing.T, id, payload string) {
	t.Helper()
	if err := f.svc.BackupObjectWithPublicKey(context.Background(), f.pub, id, bytes.NewReader([]byte(payload))); err != nil {
		t.Fatalf("backup: %v", err)
	}
}

func (f freshFixture) restore(id string) (string, error) {
	var out bytes.Buffer
	err := f.svc.Restore(context.Background(), f.key, id, &out)
	return out.String(), err
}

func TestFreshnessCheckedRestoreAcceptsCurrentGeneration(t *testing.T) {
	f := newFreshFixture(t)
	f.backup(t, "lib/snap", "one")
	f.backup(t, "lib/snap", "two")
	got, err := f.restore("lib/snap")
	if err != nil || got != "two" {
		t.Fatalf("restore = %q, %v", got, err)
	}
}

func TestFreshnessRefusesOlderValidV4Object(t *testing.T) {
	f := newFreshFixture(t)
	f.backup(t, "lib/snap", "old")
	old := f.bucket.rawBytes("lib/snap")
	f.backup(t, "lib/snap", "new")
	f.bucket.objects[bucketKey("lib/snap")] = old // attacker swaps in the older valid envelope
	var out bytes.Buffer
	err := f.svc.Restore(context.Background(), f.key, "lib/snap", &out)
	if !errors.Is(err, ErrFreshnessMismatch) {
		t.Fatalf("restore error = %v, want ErrFreshnessMismatch", err)
	}
	if out.Len() != 0 {
		t.Fatalf("plaintext released before the freshness check: %q", out.String())
	}
}

func TestFreshnessRefusesLegacyEnvelopeAfterUpgrade(t *testing.T) {
	f := newFreshFixture(t)
	f.backup(t, "lib/snap", "v4 payload")
	legacy := NewService(newMemBucket())
	if err := legacy.backupWithPublicKey(context.Background(), f.pub, "lib/snap", bytes.NewReader([]byte("v3 payload")), bbk1VersionV3); err != nil {
		t.Fatal(err)
	}
	f.bucket.objects[bucketKey("lib/snap")] = legacy.bucket.(*memBucket).rawBytes("lib/snap")
	if _, err := f.restore("lib/snap"); !errors.Is(err, ErrFreshnessMismatch) {
		t.Fatalf("restore error = %v, want ErrFreshnessMismatch", err)
	}
}

func TestFreshnessTamperedReceiptIsNotReportedAsRollback(t *testing.T) {
	f := newFreshFixture(t)
	f.backup(t, "lib/snap", "x")
	path := FileReceiptStore{Dir: f.dir}.path("lib/snap")
	data, err := os.ReadFile(path) //nolint:gosec // test-owned temp path
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.Replace(data, []byte(`"generation":1`), []byte(`"generation":9`), 1)
	if err := os.WriteFile(path, data, 0o600); err != nil { //nolint:gosec // test-owned temp path
		t.Fatal(err)
	}
	if _, err := f.restore("lib/snap"); !errors.Is(err, ErrReceiptTampered) {
		t.Fatalf("restore error = %v, want ErrReceiptTampered", err)
	}
}

func TestFreshnessLostReceiptFailsClosedThenHistoricalAndAdopt(t *testing.T) {
	f := newFreshFixture(t)
	f.backup(t, "lib/snap", "payload")
	if err := os.RemoveAll(f.dir); err != nil {
		t.Fatal(err)
	}
	if _, err := f.restore("lib/snap"); !errors.Is(err, ErrReceiptMissing) {
		t.Fatalf("restore error = %v, want ErrReceiptMissing", err)
	}
	var out bytes.Buffer
	mode, err := f.svc.RestoreHistorical(context.Background(), f.key, "lib/snap", &out)
	if err != nil || mode != FreshnessUnchecked || out.String() != "payload" {
		t.Fatalf("historical restore = %q, %v, %q", mode, err, out.String())
	}
	if err := f.svc.AdoptCurrent(context.Background(), f.key, "lib/snap"); err != nil {
		t.Fatalf("adopt: %v", err)
	}
	if got, err := f.restore("lib/snap"); err != nil || got != "payload" {
		t.Fatalf("restore after adopt = %q, %v", got, err)
	}
}

func TestFreshnessFailedUploadKeepsReceipt(t *testing.T) {
	f := newFreshFixture(t)
	f.backup(t, "lib/snap", "good")
	failing := NewService(failingBucket{f.bucket}).WithFreshness(*f.svc.fresh)
	err := failing.BackupObjectWithPublicKey(context.Background(), f.pub, "lib/snap", bytes.NewReader([]byte("lost")))
	if err == nil {
		t.Fatal("backup against a failing bucket succeeded")
	}
	if got, err := f.restore("lib/snap"); err != nil || got != "good" {
		t.Fatalf("restore after failed upload = %q, %v", got, err)
	}
}

type failingBucket struct{ *memBucket }

func (failingBucket) Put(_ context.Context, _ string, r io.Reader) error {
	_, _ = io.Copy(io.Discard, r)
	return errors.New("bucket unavailable")
}

func TestReplicatorRefusesRolledBackManifest(t *testing.T) {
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
	if _, err := rep.loadManifest(ctx); err != nil {
		t.Fatalf("current manifest rejected: %v", err)
	}
	bucket.objects[rep.manifestKey()] = old
	if _, err := rep.loadManifest(ctx); !errors.Is(err, ErrFreshnessMismatch) {
		t.Fatalf("rolled-back manifest error = %v, want ErrFreshnessMismatch", err)
	}
}

func FuzzOpenReceipt(f *testing.F) {
	key := mintTestKey(f)
	pub, err := key.PublicWrapKey()
	if err != nil {
		f.Fatal(err)
	}
	valid, err := sealReceipt(pub, Receipt{BackupID: "backup:fuzz", Generation: 1})
	if err != nil {
		f.Fatal(err)
	}
	f.Add(valid)
	f.Add([]byte("BFR1"))
	f.Add([]byte("{}"))
	f.Fuzz(func(t *testing.T, raw []byte) {
		got, err := openReceipt(pub, "backup:fuzz", raw)
		if err != nil {
			return
		}
		if got.BackupID != "backup:fuzz" || got.Version != receiptVersion {
			t.Fatalf("opened a receipt that does not match its binding: %+v", got)
		}
	})
}

func TestFreshnessConcurrentBackupsOfOneIDKeepReceiptAndObjectConsistent(t *testing.T) {
	f := newFreshFixture(t)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f.backup(t, "lib/snap", "payload")
		}()
	}
	wg.Wait()
	if got, err := f.restore("lib/snap"); err != nil || got != "payload" {
		t.Fatalf("checked restore after concurrent backups = %q, %v", got, err)
	}
}
