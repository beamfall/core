package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type backupUploadFixture struct {
	t       *testing.T
	ctx     context.Context
	dataDir string
	st      *Store
	library LibraryID
	cipher  wrappingEncryptedLibraryDBCipher
}

func openBackupUploadFixture(t *testing.T, quota int64) *backupUploadFixture {
	t.Helper()
	f := &backupUploadFixture{t: t, ctx: context.Background(), dataDir: migratedDataDir(t), library: "library-local"}
	f.open()
	if err := f.st.SetLibraryBacking(f.ctx, f.library, true, true); err != nil {
		t.Fatalf("SetLibraryBacking: %v", err)
	}
	f.unseal()
	if err := f.st.SetBackupIngestPolicy(f.ctx, BackupIngestPolicy{
		ProfileID: "profile-default", LibraryID: f.library, QuotaBytes: quota, UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("SetBackupIngestPolicy: %v", err)
	}
	return f
}

func (f *backupUploadFixture) open() {
	f.t.Helper()
	st, err := Open(f.ctx, f.dataDir, Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		f.t.Fatal(err)
	}
	f.st = st
	f.t.Cleanup(func() { _ = st.Close() })
}

func (f *backupUploadFixture) unseal() {
	f.t.Helper()
	if err := f.st.UnsealEncryptedLibraryDB(f.ctx, f.library, f.cipher); err != nil {
		f.t.Fatalf("UnsealEncryptedLibraryDB: %v", err)
	}
}

// reopen simulates a process restart: seal, close, open, unseal.
func (f *backupUploadFixture) reopen() {
	f.t.Helper()
	if err := f.st.SealEncryptedLibraryDB(f.ctx, f.library, f.cipher); err != nil {
		f.t.Fatalf("SealEncryptedLibraryDB: %v", err)
	}
	if err := f.st.Close(); err != nil {
		f.t.Fatalf("Close: %v", err)
	}
	f.open()
	f.unseal()
}

func (f *backupUploadFixture) filter() LibraryFilter {
	return LibraryFilter{AllowedIDs: []LibraryID{f.library}, Revealed: true}
}

func (f *backupUploadFixture) create(body []byte, now time.Time) (BackupUploadSession, error) {
	return f.st.CreateBackupUpload(f.ctx, BackupUploadCreate{
		LibraryID: f.library, ProfileID: "profile-default", SHA256: hexSHA256(body),
		SizeBytes: int64(len(body)), ContentType: "image/jpeg", Filter: f.filter(),
	}, now)
}

func (f *backupUploadFixture) put(id string, offset int64, chunk []byte, now time.Time) (BackupUploadSession, error) {
	return f.st.AppendBackupUploadChunk(f.ctx, f.library, "profile-default", id, BackupUploadChunk{
		Encryptor: f.cipher,
		Offset:    offset, Length: int64(len(chunk)), SHA256: hexSHA256(chunk), Body: bytes.NewReader(chunk),
	}, now)
}

func (f *backupUploadFixture) finalize(id string, now time.Time) (BackupUploadSession, error) {
	return f.st.FinalizeBackupUpload(f.ctx, f.library, "profile-default", id, BackupUploadFinalize{
		Title: "Camera upload", Container: "jpg", Class: MediaClassImage, ModTime: now,
		Filter: f.filter(), Encryptor: f.cipher,
	}, now)
}

// partSize sums the byte ranges of the session's staged chunk objects, or
// returns -1 when the session has no staging directory.
func (f *backupUploadFixture) partSize(id string) int64 {
	entries, err := os.ReadDir(f.st.backupUploadStageDir(f.library, id))
	if errors.Is(err, os.ErrNotExist) {
		return -1
	}
	if err != nil {
		f.t.Fatal(err)
	}
	total := int64(0)
	for _, entry := range entries {
		if _, length, ok := parseBackupUploadPartName(entry.Name()); ok {
			total += length
		}
	}
	return total
}

func hexSHA256(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func backupUploadBody(n int) []byte {
	body := make([]byte, n)
	for i := range body {
		body[i] = byte(i*31 + i/7)
	}
	return body
}

type failAfterReader struct {
	data []byte
}

func (r *failAfterReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, errors.New("connection reset")
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func TestBackupUploadInterruptedResumesAcrossReopenAndFinalizes(t *testing.T) {
	f := openBackupUploadFixture(t, 1<<20)
	now := time.Now().UTC()
	body := backupUploadBody(3000)

	session, err := f.create(body, now)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !session.Created || session.CommittedBytes != 0 || session.Complete {
		t.Fatalf("new session = %+v", session)
	}
	if session, err = f.put(session.ID, 0, body[:1000], now); err != nil || session.CommittedBytes != 1000 {
		t.Fatalf("first chunk = %+v, %v", session, err)
	}

	// The connection drops halfway through the second chunk.
	_, err = f.st.AppendBackupUploadChunk(f.ctx, f.library, "profile-default", session.ID, BackupUploadChunk{
		Encryptor: f.cipher,
		Offset:    1000, Length: 1000, SHA256: hexSHA256(body[1000:2000]), Body: &failAfterReader{data: body[1000:1400]},
	}, now)
	if err == nil {
		t.Fatal("interrupted chunk committed")
	}
	if got := f.partSize(session.ID); got != 1000 {
		t.Fatalf("staged bytes after interrupted chunk = %d, want 1000", got)
	}

	// A crash can also leave an unacknowledged chunk past the cursor and the
	// temp file of an interrupted write.
	stageDir := f.st.backupUploadStageDir(f.library, session.ID)
	if err := os.WriteFile(filepath.Join(stageDir, backupUploadPartName(1000, 10)), []byte("torn write"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stageDir, ".interrupted.tmp"), []byte("torn"), 0o600); err != nil {
		t.Fatal(err)
	}

	f.reopen()
	resumed, err := f.create(body, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("re-create: %v", err)
	}
	if resumed.ID != session.ID || resumed.Created || resumed.CommittedBytes != 1000 {
		t.Fatalf("resumed = %+v, want same session at offset 1000", resumed)
	}
	if got := f.partSize(session.ID); got != 1000 {
		t.Fatalf("staged bytes after reopen = %d, want torn tail cut to 1000", got)
	}
	status, err := f.st.BackupUpload(f.ctx, f.library, "profile-default", session.ID, now.Add(time.Minute))
	if err != nil || status.CommittedBytes != 1000 {
		t.Fatalf("status = %+v, %v", status, err)
	}
	if _, err := f.st.BackupUpload(f.ctx, f.library, "profile-other", session.ID, now); !errors.Is(err, ErrBackupUploadNotFound) {
		t.Fatalf("other profile status err = %v, want not found", err)
	}

	if _, err := f.finalize(session.ID, now); !errors.Is(err, ErrBackupUploadIncomplete) {
		t.Fatalf("early finalize err = %v, want incomplete", err)
	}
	if _, err := f.put(session.ID, 1000, body[1000:2500], now); err != nil {
		t.Fatalf("resumed chunk: %v", err)
	}
	if _, err := f.put(session.ID, 2500, body[2500:], now); err != nil {
		t.Fatalf("last chunk: %v", err)
	}
	done, err := f.finalize(session.ID, now)
	if err != nil {
		t.Fatalf("finalize: %v", err)
	}
	if !done.Complete || done.MediaID == "" || done.Deduplicated {
		t.Fatalf("finalized = %+v", done)
	}
	if got := f.partSize(session.ID); got != -1 {
		t.Fatalf("staged bytes survived finalize: %d", got)
	}
	if _, err := os.Stat(f.st.backupIngestCiphertextPath(f.library, hexSHA256(body))); err != nil {
		t.Fatalf("ciphertext missing: %v", err)
	}

	again, err := f.finalize(session.ID, now)
	if err != nil || again.MediaID != done.MediaID {
		t.Fatalf("retried finalize = %+v, %v", again, err)
	}
	if _, err := f.put(session.ID, 0, body[:10], now); !errors.Is(err, ErrBackupUploadOffsetConflict) {
		t.Fatalf("chunk after complete err = %v, want conflict", err)
	}
	reoffered, err := f.create(body, now)
	if err != nil {
		t.Fatalf("re-offer: %v", err)
	}
	if !reoffered.Complete || !reoffered.Deduplicated || reoffered.MediaID != done.MediaID {
		t.Fatalf("re-offered original = %+v, want deduplicated %s", reoffered, done.MediaID)
	}
}

func TestBackupUploadChunkOrderingAndChecksums(t *testing.T) {
	f := openBackupUploadFixture(t, 0)
	now := time.Now().UTC()
	body := backupUploadBody(1000)
	session, err := f.create(body, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.put(session.ID, 0, body[:400], now); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		offset int64
		chunk  []byte
		want   error
	}{
		{"reordered past the cursor", 500, body[500:600], ErrBackupUploadOffsetConflict},
		{"overlapping the cursor", 300, body[300:500], ErrBackupUploadOffsetConflict},
		{"conflicting committed bytes", 0, backupUploadBody(400)[1:], ErrBackupUploadOffsetConflict},
	}
	for _, tc := range cases {
		if _, err := f.put(session.ID, tc.offset, tc.chunk, now); !errors.Is(err, tc.want) {
			t.Fatalf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}

	retried, err := f.put(session.ID, 100, body[100:400], now)
	if err != nil || retried.CommittedBytes != 400 {
		t.Fatalf("identical retry = %+v, %v; want idempotent at 400", retried, err)
	}

	_, err = f.st.AppendBackupUploadChunk(f.ctx, f.library, "profile-default", session.ID, BackupUploadChunk{
		Encryptor: f.cipher,
		Offset:    400, Length: 200, SHA256: hexSHA256(body[:200]), Body: bytes.NewReader(body[400:600]),
	}, now)
	if !errors.Is(err, ErrBackupUploadChecksumMismatch) {
		t.Fatalf("bad chunk sha err = %v, want checksum mismatch", err)
	}
	_, err = f.st.AppendBackupUploadChunk(f.ctx, f.library, "profile-default", session.ID, BackupUploadChunk{
		Encryptor: f.cipher,
		Offset:    400, Length: 300, SHA256: hexSHA256(body[400:600]), Body: bytes.NewReader(body[400:600]),
	}, now)
	var validation ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("short chunk err = %v, want validation", err)
	}
	if _, err := f.put(session.ID, 900, append(body[900:], 0), now); !errors.As(err, &validation) {
		t.Fatalf("chunk past size err = %v, want validation", err)
	}
	// An offset whose end wraps past MaxInt64 must not read as committed.
	if _, err := f.put(session.ID, math.MaxInt64-10, body[:100], now); !errors.As(err, &validation) {
		t.Fatalf("wrapping offset err = %v, want validation", err)
	}
	status, err := f.st.BackupUpload(f.ctx, f.library, "profile-default", session.ID, now)
	if err != nil || status.CommittedBytes != 400 || f.partSize(session.ID) != 400 {
		t.Fatalf("state after rejected chunks = %+v (%d staged), %v", status, f.partSize(session.ID), err)
	}
}

func TestBackupUploadFinalizeRejectsDigestMismatch(t *testing.T) {
	f := openBackupUploadFixture(t, 0)
	now := time.Now().UTC()
	declared := backupUploadBody(500)
	sent := append([]byte{}, declared...)
	sent[250] ^= 0xff

	session, err := f.create(declared, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.put(session.ID, 0, sent, now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.finalize(session.ID, now); !errors.Is(err, ErrBackupUploadDigestMismatch) {
		t.Fatalf("finalize err = %v, want digest mismatch", err)
	}
	if _, err := f.st.BackupUpload(f.ctx, f.library, "profile-default", session.ID, now); !errors.Is(err, ErrBackupUploadNotFound) {
		t.Fatalf("status after mismatch err = %v, want session discarded", err)
	}
	if got := f.partSize(session.ID); got != -1 {
		t.Fatalf("staged bytes survived mismatch: %d", got)
	}
	for _, digest := range []string{hexSHA256(declared), hexSHA256(sent)} {
		if _, err := os.Stat(f.st.backupIngestCiphertextPath(f.library, digest)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("ciphertext for %s exists after mismatch: %v", digest, err)
		}
	}
}

func TestBackupUploadLimitsAndExpiry(t *testing.T) {
	f := openBackupUploadFixture(t, 1000)
	now := time.Now().UTC()

	if _, err := f.st.CreateBackupUpload(f.ctx, BackupUploadCreate{
		LibraryID: f.library, ProfileID: "profile-default", SHA256: hexSHA256(nil),
		SizeBytes: BackupUploadMaxSize + 1, ContentType: "image/jpeg", Filter: f.filter(),
	}, now); !errors.Is(err, ErrBackupUploadTooLarge) {
		t.Fatalf("oversize err = %v", err)
	}
	var validation ValidationError
	for _, req := range []BackupUploadCreate{
		{SHA256: "abc", SizeBytes: 10, ContentType: "image/jpeg"},
		{SHA256: hexSHA256(nil), SizeBytes: 0, ContentType: "image/jpeg"},
		{SHA256: hexSHA256(nil), SizeBytes: 10, ContentType: "jpeg"},
	} {
		req.LibraryID, req.ProfileID, req.Filter = f.library, "profile-default", f.filter()
		if _, err := f.st.CreateBackupUpload(f.ctx, req, now); !errors.As(err, &validation) {
			t.Fatalf("create %+v err = %v, want validation", req, err)
		}
	}

	first, err := f.create(backupUploadBody(600), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.create(backupUploadBody(500), now); !errors.Is(err, ErrBackupIngestQuotaExceeded) {
		t.Fatalf("over-quota reservation err = %v", err)
	}
	if _, err := f.put(first.ID, 0, backupUploadBody(600)[:100], now); err != nil {
		t.Fatal(err)
	}

	if _, err := f.st.BackupUpload(f.ctx, f.library, "profile-default", first.ID, now.Add(BackupUploadTTL)); !errors.Is(err, ErrBackupUploadNotFound) {
		t.Fatalf("expired status err = %v", err)
	}
	if err := f.st.SweepMediaUploads(now.Add(BackupUploadTTL + time.Second)); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if got := f.partSize(first.ID); got != -1 {
		t.Fatalf("expired staged bytes survived sweep: %d", got)
	}
	if _, err := f.create(backupUploadBody(500), now.Add(BackupUploadTTL+time.Second)); err != nil {
		t.Fatalf("create after the abandoned reservation expired: %v", err)
	}

	orphan := f.st.backupUploadStageDir(f.library, "0123456789abcdef0123456789abcdef")
	if err := os.MkdirAll(orphan, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphan, backupUploadPartName(0, 6)), []byte("orphan"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SweepBackupUploads(f.ctx, time.Now().Add(BackupUploadTTL+time.Hour)); err != nil {
		t.Fatalf("orphan sweep: %v", err)
	}
	if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan staged file survived: %v", err)
	}

	if err := f.st.SetBackupIngestPolicy(f.ctx, BackupIngestPolicy{
		ProfileID: "profile-default", LibraryID: f.library, Paused: true, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.create(backupUploadBody(10), now); !errors.Is(err, ErrBackupIngestPaused) {
		t.Fatalf("paused err = %v", err)
	}
}

func TestBackupUploadCapsOpenSessionsPerProfile(t *testing.T) {
	f := openBackupUploadFixture(t, 0)
	now := time.Now().UTC()
	for i := 0; i < BackupUploadMaxOpenPerProfile; i++ {
		if _, err := f.create(backupUploadBody(10+i), now); err != nil {
			t.Fatalf("create %d: %v", i, err)
		}
	}
	if _, err := f.create(backupUploadBody(100), now); !errors.Is(err, ErrBackupUploadTooMany) {
		t.Fatalf("over-cap err = %v", err)
	}
	if _, err := f.create(backupUploadBody(10), now); err != nil {
		t.Fatalf("resuming an existing session under the cap: %v", err)
	}
}

// TestBackupUploadAssetAbove64MiBStreamsAndResumesAcrossReopen sends an
// original larger than the one-shot 64 MiB limit through a reopen, generating
// its bytes on the fly and sealing them with a streaming cipher, and holds the
// whole round trip (stage, finalize, ingest, read back) to a heap growth well
// under the asset's size: no layer buffers the original in memory.
func TestBackupUploadAssetAbove64MiBStreamsAndResumesAcrossReopen(t *testing.T) {
	f := openBackupUploadFixture(t, 0)
	now := time.Now().UTC()
	const size = int64(65<<20 + 3)
	const chunk = int64(16 << 20)
	cipher := streamingBackupCipher{}
	digestHash := sha256.New()
	if _, err := io.Copy(digestHash, &backupPatternReader{end: size}); err != nil {
		t.Fatal(err)
	}
	digest := hex.EncodeToString(digestHash.Sum(nil))
	session, err := f.st.CreateBackupUpload(f.ctx, BackupUploadCreate{
		LibraryID: f.library, ProfileID: "profile-default", SHA256: digest,
		SizeBytes: size, ContentType: "video/quicktime", Filter: f.filter(),
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	put := func(offset int64) int64 {
		t.Helper()
		end := min(offset+chunk, size)
		chunkHash := sha256.New()
		if _, err := io.Copy(chunkHash, &backupPatternReader{off: offset, end: end}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.st.AppendBackupUploadChunk(f.ctx, f.library, "profile-default", session.ID, BackupUploadChunk{
			Encryptor: cipher, Offset: offset, Length: end - offset, Total: size,
			SHA256: hex.EncodeToString(chunkHash.Sum(nil)), Body: &backupPatternReader{off: offset, end: end},
		}, now); err != nil {
			t.Fatalf("chunk at %d: %v", offset, err)
		}
		return end
	}

	peak := watchHeapGrowth(t)
	offset := int64(0)
	for offset < 2*chunk {
		offset = put(offset)
	}
	f.reopen()
	resumed, err := f.st.BackupUpload(f.ctx, f.library, "profile-default", session.ID, now)
	if err != nil || resumed.CommittedBytes != offset {
		t.Fatalf("resumed = %+v, %v; want offset %d", resumed, err, offset)
	}
	for offset < size {
		offset = put(offset)
	}
	done, err := f.st.FinalizeBackupUpload(f.ctx, f.library, "profile-default", session.ID, BackupUploadFinalize{
		Title: "Long video", Container: "mov", Codec: "h264", Class: MediaClassVideo, ModTime: now,
		Filter: f.filter(), Encryptor: cipher,
	}, now)
	if err != nil || !done.Complete || done.MediaID == "" {
		t.Fatalf("finalize = %+v, %v", done, err)
	}
	plain, err := cipher.OpenMediaObject(f.ctx, f.library, f.st.backupIngestCiphertextPath(f.library, digest), "sha256:"+digest)
	if err != nil {
		t.Fatal(err)
	}
	roundTrip := sha256.New()
	n, err := io.Copy(roundTrip, plain)
	_ = plain.Close()
	if err != nil || n != size || hex.EncodeToString(roundTrip.Sum(nil)) != digest {
		t.Fatalf("media object round trip = %d bytes, %v; want the uploaded %d", n, err, size)
	}
	if grown := peak(); grown >= 32<<20 {
		t.Fatalf("heap grew %d MiB while moving a %d MiB original; it was buffered", grown>>20, size>>20)
	}
}

// watchHeapGrowth samples the live heap until the returned func is called and
// reports the largest growth over the starting heap.
func watchHeapGrowth(t *testing.T) func() uint64 {
	t.Helper()
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	base := stats.HeapAlloc
	var peak atomic.Uint64
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		var sample runtime.MemStats
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				runtime.ReadMemStats(&sample)
				if sample.HeapAlloc > base && sample.HeapAlloc-base > peak.Load() {
					peak.Store(sample.HeapAlloc - base)
				}
			}
		}
	}()
	var once sync.Once
	finish := func() uint64 {
		once.Do(func() { close(stop); <-done })
		return peak.Load()
	}
	t.Cleanup(func() { finish() })
	return finish
}

// backupPatternReader yields backupUploadBody's byte pattern for [off, end)
// without materializing it.
type backupPatternReader struct{ off, end int64 }

func (r *backupPatternReader) Read(p []byte) (int, error) {
	if r.off >= r.end {
		return 0, io.EOF
	}
	n := int(min(int64(len(p)), r.end-r.off))
	for i := range n {
		at := r.off + int64(i)
		p[i] = byte((at*31 + at/7) & 0xff)
	}
	r.off += int64(n)
	return n, nil
}

// streamingBackupCipher is wrappingEncryptedLibraryDBCipher's media-object
// format written and read as a stream, so a memory bound measures the store
// rather than the test cipher.
type streamingBackupCipher struct {
	wrappingEncryptedLibraryDBCipher
}

func (streamingBackupCipher) EncryptFile(libraryID, plaintextPath, ciphertextPath string) error {
	src, err := os.Open(plaintextPath) // #nosec G304 -- test reads a file under its own t.TempDir()
	if err != nil {
		return err
	}
	defer src.Close()
	if err := os.MkdirAll(filepath.Dir(ciphertextPath), 0o700); err != nil {
		return err
	}
	out, err := os.OpenFile(ciphertextPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) // #nosec G304 -- test path
	if err != nil {
		return err
	}
	if _, err := out.Write(wrappingEncryptedLibraryPrefix); err != nil {
		_ = out.Close()
		return err
	}
	_, err = io.Copy(out, src)
	return errors.Join(err, out.Close())
}

func (streamingBackupCipher) EncryptMediaObject(libraryID LibraryID, src io.Reader, ciphertextPath, immutableObjectID string) error {
	if err := os.MkdirAll(filepath.Dir(ciphertextPath), 0o700); err != nil {
		return err
	}
	out, err := os.OpenFile(ciphertextPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600) // #nosec G304 -- test path
	if err != nil {
		return err
	}
	if _, err := out.Write(testMediaObjectHeader(libraryID, immutableObjectID)); err != nil {
		_ = out.Close()
		return err
	}
	_, err = io.Copy(out, maskingReader{src})
	return errors.Join(err, out.Close())
}

func (streamingBackupCipher) OpenMediaObject(_ context.Context, libraryID LibraryID, ciphertextPath, immutableObjectID string) (io.ReadCloser, error) {
	file, err := os.Open(ciphertextPath) // #nosec G304 -- test reads a file under its own t.TempDir()
	if err != nil {
		return nil, err
	}
	header := testMediaObjectHeader(libraryID, immutableObjectID)
	got := make([]byte, len(header))
	if _, err := io.ReadFull(file, got); err != nil || !bytes.Equal(got, header) {
		_ = file.Close()
		return nil, errors.New("test cipher: object identity mismatch")
	}
	return struct {
		io.Reader
		io.Closer
	}{maskingReader{file}, file}, nil
}

type maskingReader struct{ src io.Reader }

func (r maskingReader) Read(p []byte) (int, error) {
	n, err := r.src.Read(p)
	for i := range p[:n] {
		p[i] ^= 0xa5
	}
	return n, err
}

// scanningBackupCipher checks the staging tree for plaintext at the moment
// staged bytes are re-sealed as a media object, when every staged copy exists.
type scanningBackupCipher struct {
	wrappingEncryptedLibraryDBCipher
	t      *testing.T
	root   string
	marker []byte
	scans  int
}

func (c *scanningBackupCipher) EncryptMediaObject(libraryID LibraryID, src io.Reader, ciphertextPath, immutableObjectID string) error {
	if !strings.HasPrefix(immutableObjectID, backupStagedObjectPrefix) {
		c.scans++
		assertNoPlaintextUnder(c.t, c.root, c.marker)
	}
	return c.wrappingEncryptedLibraryDBCipher.EncryptMediaObject(libraryID, src, ciphertextPath, immutableObjectID)
}

func assertNoPlaintextUnder(t *testing.T, root string, marker []byte) {
	t.Helper()
	files := 0
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path) // #nosec G304 G122 -- test reads a file under its own t.TempDir()
		if err != nil {
			return err
		}
		files++
		if bytes.Contains(data, marker) {
			t.Errorf("upload plaintext marker found on disk in %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	if files == 0 {
		t.Fatalf("no staged files under %s to inspect", root)
	}
}

func backupUploadMarkedBody() ([]byte, []byte) {
	marker := []byte("CORE-0087-PLAINTEXT-MARKER-5f1c")
	body := backupUploadBody(4096)
	copy(body[100:], marker)
	copy(body[2900:], marker)
	return body, marker
}

// TestBackupUploadStagesNoPlaintext reads every staged file, mid-upload and
// while finalize re-seals the bytes, and finds no uploaded marker bytes.
func TestBackupUploadStagesNoPlaintext(t *testing.T) {
	f := openBackupUploadFixture(t, 0)
	now := time.Now().UTC()
	body, marker := backupUploadMarkedBody()
	session, err := f.create(body, now)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	for _, r := range [][2]int{{0, 1500}, {1500, 3000}} {
		if _, err := f.put(session.ID, int64(r[0]), body[r[0]:r[1]], now); err != nil {
			t.Fatalf("chunk at %d: %v", r[0], err)
		}
	}
	assertNoPlaintextUnder(t, f.st.backupUploadRoot(), marker)
	if _, err := f.put(session.ID, 3000, body[3000:], now); err != nil {
		t.Fatalf("last chunk: %v", err)
	}
	cipher := &scanningBackupCipher{t: t, root: filepath.Join(f.dataDir, "backups"), marker: marker}
	done, err := f.st.FinalizeBackupUpload(f.ctx, f.library, "profile-default", session.ID, BackupUploadFinalize{
		Title: "Camera upload", Container: "jpg", Class: MediaClassImage, ModTime: now,
		Filter: f.filter(), Encryptor: cipher,
	}, now)
	if err != nil || !done.Complete {
		t.Fatalf("finalize = %+v, %v", done, err)
	}
	if cipher.scans != 1 {
		t.Fatalf("media seals = %d, want 1", cipher.scans)
	}
	assertNoPlaintextUnder(t, filepath.Join(f.dataDir, "backups"), marker)
}

// TestBackupIngestStagesNoPlaintext covers the multipart /v1/backups/media
// path: its scratch copy is ciphertext while the media object is sealed.
func TestBackupIngestStagesNoPlaintext(t *testing.T) {
	f := openBackupUploadFixture(t, 0)
	body, marker := backupUploadMarkedBody()
	root := filepath.Join(f.dataDir, "backups")
	cipher := &scanningBackupCipher{t: t, root: root, marker: marker}
	_, err := f.st.BackupIngest(f.ctx, BackupIngestRequest{
		LibraryID: f.library, ProfileID: "profile-default", Title: "Camera upload",
		Container: "jpg", Class: MediaClassImage, SizeBytes: int64(len(body)),
		ModTime: time.Now().UTC(), Filter: f.filter(), Encryptor: cipher,
		PlainReader: bytes.NewReader(body),
	})
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if cipher.scans != 1 {
		t.Fatalf("media seals = %d, want 1", cipher.scans)
	}
	assertNoPlaintextUnder(t, root, marker)
}

// TestBackupStagingFailsClosedWhenKeyUnavailable keeps the cursor and leaves
// no staged bytes when the library key cannot seal them.
func TestBackupStagingFailsClosedWhenKeyUnavailable(t *testing.T) {
	f := openBackupUploadFixture(t, 0)
	now := time.Now().UTC()
	body := backupUploadBody(2048)
	session, err := f.create(body, now)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	_, err = f.st.AppendBackupUploadChunk(f.ctx, f.library, "profile-default", session.ID, BackupUploadChunk{
		Encryptor: sealedBackupStagingCipher{},
		Offset:    0, Length: int64(len(body)), SHA256: hexSHA256(body), Body: bytes.NewReader(body),
	}, now)
	if !errors.Is(err, ErrBackupKeyUnavailable) {
		t.Fatalf("append err = %v, want ErrBackupKeyUnavailable", err)
	}
	got, err := f.st.BackupUpload(f.ctx, f.library, "profile-default", session.ID, now)
	if err != nil || got.CommittedBytes != 0 {
		t.Fatalf("session after sealed append = %+v, %v", got, err)
	}
	stage := f.st.backupUploadStageDir(f.library, session.ID)
	if entries, _ := os.ReadDir(stage); len(entries) != 0 {
		t.Fatalf("staged entries after sealed append: %d", len(entries))
	}
	_, err = f.st.BackupIngest(f.ctx, BackupIngestRequest{
		LibraryID: f.library, ProfileID: "profile-default", Title: "Camera upload",
		Container: "jpg", Class: MediaClassImage, SizeBytes: int64(len(body)),
		ModTime: now, Filter: f.filter(), Encryptor: sealedBackupStagingCipher{},
		PlainReader: bytes.NewReader(body),
	})
	if !errors.Is(err, ErrBackupKeyUnavailable) {
		t.Fatalf("ingest err = %v, want ErrBackupKeyUnavailable", err)
	}
	leftovers, _ := filepath.Glob(filepath.Join(f.st.backupIngestWorkingDir(), ".backup-upload-*"))
	if len(leftovers) != 0 {
		t.Fatalf("multipart scratch left behind: %v", leftovers)
	}
}

// TestBackupUploadFinalizeRejectsSwappedChunks binds each staged chunk to
// its session and range, so swapping two staged files fails finalize.
func TestBackupUploadFinalizeRejectsSwappedChunks(t *testing.T) {
	f := openBackupUploadFixture(t, 0)
	now := time.Now().UTC()
	body := backupUploadBody(2000)
	session, err := f.create(body, now)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	for _, r := range [][2]int{{0, 1000}, {1000, 2000}} {
		if _, err := f.put(session.ID, int64(r[0]), body[r[0]:r[1]], now); err != nil {
			t.Fatalf("chunk at %d: %v", r[0], err)
		}
	}
	stage := f.st.backupUploadStageDir(f.library, session.ID)
	first := filepath.Join(stage, backupUploadPartName(0, 1000))
	second := filepath.Join(stage, backupUploadPartName(1000, 1000))
	a, errA := os.ReadFile(first)  // #nosec G304 -- staged chunk under this test's t.TempDir()
	b, errB := os.ReadFile(second) // #nosec G304 -- staged chunk under this test's t.TempDir()
	if errA != nil || errB != nil {
		t.Fatalf("read staged chunks: %v, %v", errA, errB)
	}
	if err := os.WriteFile(first, b, 0o600); err != nil { // #nosec G703 -- path is a staged chunk under this test's t.TempDir()
		t.Fatal(err)
	}
	if err := os.WriteFile(second, a, 0o600); err != nil { // #nosec G703 -- path is a staged chunk under this test's t.TempDir()
		t.Fatal(err)
	}
	done, err := f.finalize(session.ID, now)
	if err == nil || done.Complete {
		t.Fatalf("finalize over swapped chunks = %+v, %v; want failure", done, err)
	}
}

// TestBackupUploadIsBoundToItsProfileAndRejectsHostileIDs proves another
// profile cannot write, finalize or cancel a session it did not create, and
// that an upload ID can never name a path outside the staging root.
func TestBackupUploadIsBoundToItsProfileAndRejectsHostileIDs(t *testing.T) {
	f := openBackupUploadFixture(t, 0)
	now := time.Now().UTC()
	body := backupUploadBody(2048)
	session, err := f.create(body, now)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := f.put(session.ID, 0, body[:1024], now); err != nil {
		t.Fatalf("owner put: %v", err)
	}
	other := ProfileID("profile-other")
	rest := body[1024:]
	if _, err := f.st.AppendBackupUploadChunk(f.ctx, f.library, other, session.ID, BackupUploadChunk{
		Encryptor: f.cipher, Offset: 1024, Length: int64(len(rest)), SHA256: hexSHA256(rest), Body: bytes.NewReader(rest),
	}, now); !errors.Is(err, ErrBackupUploadNotFound) {
		t.Fatalf("other profile put err = %v, want not found", err)
	}
	if _, err := f.st.FinalizeBackupUpload(f.ctx, f.library, other, session.ID, BackupUploadFinalize{
		Title: "x", Container: "jpg", Class: MediaClassImage, ModTime: now, Filter: f.filter(), Encryptor: f.cipher,
	}, now); !errors.Is(err, ErrBackupUploadNotFound) {
		t.Fatalf("other profile finalize err = %v, want not found", err)
	}
	if err := f.st.CancelBackupUpload(f.ctx, f.library, other, session.ID); !errors.Is(err, ErrBackupUploadNotFound) {
		t.Fatalf("other profile cancel err = %v, want not found", err)
	}
	if got := f.partSize(session.ID); got != 1024 {
		t.Fatalf("staged bytes after foreign calls = %d, want owner's 1024 intact", got)
	}
	for _, id := range []string{"", "..", "../" + session.ID, session.ID + "/..", strings.ToUpper(session.ID),
		"..%2f..%2fcatalog", session.ID[:31] + "/", session.ID + "0"} {
		if _, err := f.st.BackupUpload(f.ctx, f.library, "profile-default", id, now); !errors.Is(err, ErrBackupUploadNotFound) {
			t.Fatalf("status(%q) err = %v, want not found", id, err)
		}
		if _, err := f.put(id, 0, body[:16], now); !errors.Is(err, ErrBackupUploadNotFound) {
			t.Fatalf("put(%q) err = %v, want not found", id, err)
		}
		if err := f.st.CancelBackupUpload(f.ctx, f.library, "profile-default", id); !errors.Is(err, ErrBackupUploadNotFound) {
			t.Fatalf("cancel(%q) err = %v, want not found", id, err)
		}
	}
}

// TestBackupUploadFinalizeKeepsBytesOnTransientInspectFailure discards a
// session only when the gate rejects its content; any other inspect failure
// (the library lease, I/O) leaves the bytes for a retried finalize.
func TestBackupUploadFinalizeKeepsBytesOnTransientInspectFailure(t *testing.T) {
	f := openBackupUploadFixture(t, 0)
	now := time.Now().UTC()
	body := backupUploadBody(3000)
	session, err := f.create(body, now)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := f.put(session.ID, 0, body, now); err != nil {
		t.Fatalf("put: %v", err)
	}
	finalize := func(inspect func(io.Reader) error) (BackupUploadSession, error) {
		return f.st.FinalizeBackupUpload(f.ctx, f.library, "profile-default", session.ID, BackupUploadFinalize{
			Title: "Camera upload", Container: "jpg", Class: MediaClassImage, ModTime: now,
			Filter: f.filter(), Encryptor: f.cipher, Inspect: inspect,
		}, now)
	}
	transient := fmt.Errorf("%w: lease wait", ErrBackupKeyUnavailable)
	if _, err := finalize(func(io.Reader) error { return transient }); !errors.Is(err, ErrBackupKeyUnavailable) {
		t.Fatalf("transient finalize err = %v", err)
	}
	got, err := f.st.BackupUpload(f.ctx, f.library, "profile-default", session.ID, now)
	if err != nil || got.CommittedBytes != int64(len(body)) || got.Complete {
		t.Fatalf("session after transient failure = %+v, %v", got, err)
	}
	if size := f.partSize(session.ID); size != int64(len(body)) {
		t.Fatalf("staged bytes after transient failure = %d", size)
	}
	if _, err := finalize(func(io.Reader) error { return ValidationError("not an image") }); err == nil {
		t.Fatal("rejected content finalized")
	}
	if _, err := f.st.BackupUpload(f.ctx, f.library, "profile-default", session.ID, now); !errors.Is(err, ErrBackupUploadNotFound) {
		t.Fatalf("session after content rejection err = %v, want not found", err)
	}
	if size := f.partSize(session.ID); size != -1 {
		t.Fatalf("staged bytes after content rejection = %d", size)
	}
}

// TestBackupUploadFinalizeSurvivesClientCancel finishes the ingest once
// every byte is committed, even when the finalize request is cancelled.
func TestBackupUploadFinalizeSurvivesClientCancel(t *testing.T) {
	f := openBackupUploadFixture(t, 0)
	now := time.Now().UTC()
	body := backupUploadBody(2500)
	session, err := f.create(body, now)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := f.put(session.ID, 0, body, now); err != nil {
		t.Fatalf("put: %v", err)
	}
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	// The client hangs up once the bytes are being read for the gate.
	hangUp := func(r io.Reader) error {
		cancel()
		_, err := io.Copy(io.Discard, r)
		return err
	}
	done, err := f.st.FinalizeBackupUpload(ctx, f.library, "profile-default", session.ID, BackupUploadFinalize{
		Title: "Camera upload", Container: "jpg", Class: MediaClassImage, ModTime: now,
		Filter: f.filter(), Encryptor: f.cipher, Inspect: hangUp,
	}, now)
	if err != nil || !done.Complete || done.MediaID == "" {
		t.Fatalf("finalize under a cancelled context = %+v, %v", done, err)
	}
}

// TestBackupUploadConcurrentCreatesResumeOneSession has parallel creates for
// one identity agree on a single session rather than conflict.
func TestBackupUploadConcurrentCreatesResumeOneSession(t *testing.T) {
	f := openBackupUploadFixture(t, 0)
	now := time.Now().UTC()
	body := backupUploadBody(1024)
	const n = 8
	ids := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			session, err := f.create(body, now)
			ids[i], errs[i] = session.ID, err
		}()
	}
	wg.Wait()
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("create %d: %v", i, errs[i])
		}
		if ids[i] != ids[0] {
			t.Fatalf("create %d session %q, want %q", i, ids[i], ids[0])
		}
	}
}

func TestBackupUploadFinalizePairsLivePhotoPartsAndRetries(t *testing.T) {
	f := openBackupUploadFixture(t, 0)
	now := time.Now().UTC()

	upload := func(contentType string, body []byte, fin BackupUploadFinalize) BackupUploadSession {
		s, err := f.st.CreateBackupUpload(f.ctx, BackupUploadCreate{
			LibraryID: f.library, ProfileID: "profile-default", SHA256: hexSHA256(body),
			SizeBytes: int64(len(body)), ContentType: contentType, Filter: f.filter(),
		}, now)
		if err != nil {
			t.Fatalf("create: %v", err)
		}
		if s.Complete {
			return s
		}
		if _, err := f.put(s.ID, 0, body, now); err != nil {
			t.Fatalf("put: %v", err)
		}
		fin.ModTime = now
		fin.Filter = f.filter()
		fin.Encryptor = f.cipher
		done, err := f.st.FinalizeBackupUpload(f.ctx, f.library, "profile-default", s.ID, fin, now)
		if err != nil {
			t.Fatalf("finalize: %v", err)
		}
		return done
	}

	stillBytes := []byte("resumable-still-A")
	motionBytes := []byte("resumable-motion-A")
	still := upload("image/heic", stillBytes, BackupUploadFinalize{
		Title: "IMG_1001.HEIC", Container: "heic", Class: MediaClassImage, PairingKey: "asset-resumable-1",
	})
	motion := upload("video/quicktime", motionBytes, BackupUploadFinalize{
		Title: "IMG_1001.MOV", Container: "mov", Codec: "hevc", Class: MediaClassVideo, PairingKey: "asset-resumable-1", PartRole: PartRoleMotion,
	})
	if motion.MediaID != still.MediaID {
		t.Fatalf("motion MediaID = %s, want %s", motion.MediaID, still.MediaID)
	}
	// Retried finalize on the completed session returns the same paired MediaID.
	retried, err := f.st.FinalizeBackupUpload(f.ctx, f.library, "profile-default", motion.ID, BackupUploadFinalize{
		Title: "IMG_1001.MOV", Container: "mov", Codec: "hevc", Class: MediaClassVideo, PairingKey: "asset-resumable-1", PartRole: PartRoleMotion,
		ModTime: now, Filter: f.filter(), Encryptor: f.cipher,
	}, now)
	if err != nil || !retried.Complete || retried.MediaID != still.MediaID {
		t.Fatalf("retried finalize = %+v, %v", retried, err)
	}
	// Re-offering already-deduplicated resources returns the paired MediaID.
	dedupStill := upload("image/heic", stillBytes, BackupUploadFinalize{})
	dedupMotion := upload("video/quicktime", motionBytes, BackupUploadFinalize{})
	if !dedupStill.Deduplicated || dedupStill.MediaID != still.MediaID || !dedupMotion.Deduplicated || dedupMotion.MediaID != still.MediaID {
		t.Fatalf("dedup re-offer = still:%+v motion:%+v, want MediaID %s", dedupStill, dedupMotion, still.MediaID)
	}
	parts, err := f.st.MediaFilesForMedia(f.ctx, still.MediaID, f.filter())
	if err != nil || len(parts) != 2 {
		t.Fatalf("MediaFilesForMedia = %+v, %v; want 2 parts", parts, err)
	}
}

func TestCreateBackupUploadOnceRefusesDedupWithoutSessionLock(t *testing.T) {
	f := openBackupUploadFixture(t, 0)
	now := time.Now().UTC()
	body := []byte("dedup-race-payload")
	digest := hexSHA256(body)
	req := BackupUploadCreate{
		LibraryID: f.library, ProfileID: "profile-default", SHA256: digest,
		SizeBytes: int64(len(body)), ContentType: "image/jpeg", Filter: f.filter(),
	}

	// Simulate the race: the first createBackupUploadOnce call observes
	// priorID == "", and before it acquires backupUploadCreateMu another caller
	// creates an open upload session, stages partial bytes, holds that session's
	// lock, and the same bytes are ingested into the custodial library.
	var (
		hookRan  bool
		open     BackupUploadSession
		stageDir string
		unlock   func()
	)
	prevHook := backupUploadBeforeCreateLock
	t.Cleanup(func() {
		backupUploadBeforeCreateLock = prevHook
		if unlock != nil {
			unlock()
		}
	})
	backupUploadBeforeCreateLock = func() {
		if hookRan {
			return
		}
		hookRan = true
		var err error
		open, err = f.st.CreateBackupUpload(f.ctx, req, now)
		if err != nil {
			t.Errorf("concurrent create open session: %v", err)
			return
		}
		if _, err := f.put(open.ID, 0, body[:4], now); err != nil {
			t.Errorf("concurrent put partial chunk: %v", err)
			return
		}
		stageDir = f.st.backupUploadStageDir(f.library, open.ID)
		if _, err := f.st.BackupIngest(f.ctx, BackupIngestRequest{
			LibraryID: f.library, ProfileID: "profile-default",
			Title: "IMG_RACE.JPG", Container: "jpg", Class: MediaClassImage,
			SizeBytes: int64(len(body)), PlainReader: bytes.NewReader(body),
			ModTime: now, Filter: f.filter(), Encryptor: f.cipher,
		}); err != nil {
			t.Errorf("concurrent BackupIngest: %v", err)
			return
		}
		// Hold open's session lock so the racing call must NOT mutate open or
		// remove stageDir while this lock is held.
		unlock = lockMediaUpload(backupUploadLockKey(open.ID))
	}

	// Direct createBackupUploadOnce must refuse with errBackupUploadIdentityMoved
	// rather than calling markBackupUploadDeduplicatedLocked without open's lock.
	_, err := f.st.createBackupUploadOnce(f.ctx, req, digest, "image/jpeg", now)
	if !errors.Is(err, errBackupUploadIdentityMoved) {
		t.Fatalf("createBackupUploadOnce = %v, want %v", err, errBackupUploadIdentityMoved)
	}
	if _, statErr := os.Stat(stageDir); statErr != nil {
		t.Fatalf("staging dir removed without holding session lock: %v", statErr)
	}
	// Release the session lock; the outer retry (CreateBackupUpload) now
	// acquires open's lock and completes deduplication cleanly.
	unlock()
	unlock = nil
	got, err := f.st.CreateBackupUpload(f.ctx, req, now)
	if err != nil {
		t.Fatalf("CreateBackupUpload retry: %v", err)
	}
	if !got.Deduplicated || !got.Complete || got.MediaID == "" {
		t.Fatalf("got = %+v, want completed deduplicated session", got)
	}
}
