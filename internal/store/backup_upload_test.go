package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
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
	f := &backupUploadFixture{t: t, ctx: context.Background(), dataDir: t.TempDir(), library: "library-local"}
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
		Offset: offset, Length: int64(len(chunk)), SHA256: hexSHA256(chunk), Body: bytes.NewReader(chunk),
	}, now)
}

func (f *backupUploadFixture) finalize(id string, now time.Time) (BackupUploadSession, error) {
	return f.st.FinalizeBackupUpload(f.ctx, f.library, "profile-default", id, BackupUploadFinalize{
		Title: "Camera upload", Container: "jpg", Class: MediaClassImage, ModTime: now,
		Filter: f.filter(), Encryptor: f.cipher,
	}, now)
}

func (f *backupUploadFixture) partSize(id string) int64 {
	info, err := os.Stat(f.st.backupUploadPartPath(f.library, id))
	if errors.Is(err, os.ErrNotExist) {
		return -1
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return info.Size()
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
		Offset: 1000, Length: 1000, SHA256: hexSHA256(body[1000:2000]), Body: &failAfterReader{data: body[1000:1400]},
	}, now)
	if err == nil {
		t.Fatal("interrupted chunk committed")
	}
	if got := f.partSize(session.ID); got != 1000 {
		t.Fatalf("staged bytes after interrupted chunk = %d, want 1000", got)
	}

	// A crash can also leave unacknowledged bytes past the cursor.
	part, err := os.OpenFile(f.st.backupUploadPartPath(f.library, session.ID), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("torn write")); err != nil {
		t.Fatal(err)
	}
	_ = part.Close()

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
		Offset: 400, Length: 200, SHA256: hexSHA256(body[:200]), Body: bytes.NewReader(body[400:600]),
	}, now)
	if !errors.Is(err, ErrBackupUploadChecksumMismatch) {
		t.Fatalf("bad chunk sha err = %v, want checksum mismatch", err)
	}
	_, err = f.st.AppendBackupUploadChunk(f.ctx, f.library, "profile-default", session.ID, BackupUploadChunk{
		Offset: 400, Length: 300, SHA256: hexSHA256(body[400:600]), Body: bytes.NewReader(body[400:600]),
	}, now)
	var validation ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("short chunk err = %v, want validation", err)
	}
	if _, err := f.put(session.ID, 900, append(body[900:], 0), now); !errors.As(err, &validation) {
		t.Fatalf("chunk past size err = %v, want validation", err)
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

	orphan := filepath.Join(f.st.backupUploadLibraryDir(f.library), "0123456789abcdef0123456789abcdef.part")
	if err := os.WriteFile(orphan, []byte("orphan"), 0o600); err != nil {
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

func TestBackupUploadAssetAbove64MiBResumesAcrossReopen(t *testing.T) {
	if testing.Short() {
		t.Skip("stages 65 MiB")
	}
	f := openBackupUploadFixture(t, 0)
	now := time.Now().UTC()
	body := backupUploadBody(65<<20 + 3)
	session, err := f.create(body, now)
	if err != nil {
		t.Fatal(err)
	}
	const chunk = 16 << 20
	offset := int64(0)
	for ; offset < 2*chunk; offset += chunk {
		if _, err := f.put(session.ID, offset, body[offset:offset+chunk], now); err != nil {
			t.Fatalf("chunk at %d: %v", offset, err)
		}
	}
	f.reopen()
	resumed, err := f.st.BackupUpload(f.ctx, f.library, "profile-default", session.ID, now)
	if err != nil || resumed.CommittedBytes != offset {
		t.Fatalf("resumed = %+v, %v; want offset %d", resumed, err, offset)
	}
	for offset < int64(len(body)) {
		end := min(offset+chunk, int64(len(body)))
		if _, err := f.put(session.ID, offset, body[offset:end], now); err != nil {
			t.Fatalf("chunk at %d: %v", offset, err)
		}
		offset = end
	}
	done, err := f.finalize(session.ID, now)
	if err != nil || !done.Complete || done.MediaID == "" {
		t.Fatalf("finalize = %+v, %v", done, err)
	}
	ciphertext, err := os.Open(f.st.backupIngestCiphertextPath(f.library, hexSHA256(body)))
	if err != nil {
		t.Fatal(err)
	}
	defer ciphertext.Close()
	n, err := io.Copy(io.Discard, ciphertext)
	if err != nil || n != int64(len(body)+len(wrappingEncryptedLibraryPrefix)) {
		t.Fatalf("ciphertext size = %d, %v", n, err)
	}
}
