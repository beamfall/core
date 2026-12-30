package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/beam"
	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/mediahttp"
	"github.com/beamfall/core/internal/pairing"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/playback/sessiontest"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/streamtoken"
)

type testBackupStagingCipher struct{}

func (testBackupStagingCipher) EncryptFile(src, dst, _ string) error {
	data, err := os.ReadFile(src) // #nosec G304 -- test helper under t.TempDir()
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o600) // #nosec G703 -- test helper under t.TempDir()
}

func (testBackupStagingCipher) EncryptMediaObject(_ store.LibraryID, src io.Reader, ciphertextPath, _ string) error {
	data, err := io.ReadAll(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(ciphertextPath), 0o700); err != nil {
		return err
	}
	return os.WriteFile(ciphertextPath, data, 0o600) // #nosec G703 -- test helper under t.TempDir()
}

func (testBackupStagingCipher) OpenMediaObject(_ context.Context, _ store.LibraryID, ciphertextPath, _ string) (io.ReadCloser, error) {
	return os.Open(ciphertextPath) // #nosec G304 -- test helper under t.TempDir()
}

type testEncryptedLibraryCipher struct{}

func (testEncryptedLibraryCipher) SealDBFile(_ context.Context, _ store.LibraryID, srcPath, dstPath string) error {
	data, err := os.ReadFile(srcPath) // #nosec G304 -- test helper under t.TempDir()
	if err != nil {
		return err
	}
	return os.WriteFile(dstPath, data, 0o600) // #nosec G703 -- test helper under t.TempDir()
}

func (testEncryptedLibraryCipher) UnsealDBFile(_ context.Context, _ store.LibraryID, srcPath, dstPath string) error {
	data, err := os.ReadFile(srcPath) // #nosec G304 -- test helper under t.TempDir()
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return os.WriteFile(dstPath, data, 0o600) // #nosec G703 -- test helper under t.TempDir()
}

func testISOBox(typ string, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(out))) // #nosec G115 -- test fixture box is small
	copy(out[4:8], typ)
	copy(out[8:], payload)
	return out
}

func testISOFullBox(typ string, payload []byte) []byte {
	body := make([]byte, 4+len(payload))
	copy(body[4:], payload)
	return testISOBox(typ, body)
}

func testHEIFBytes(brand string, width, height uint32) []byte {
	ftypPayload := make([]byte, 12)
	copy(ftypPayload[0:4], brand)
	copy(ftypPayload[8:12], brand)
	ftyp := testISOBox("ftyp", ftypPayload)

	ispePayload := make([]byte, 8)
	binary.BigEndian.PutUint32(ispePayload[0:4], width)
	binary.BigEndian.PutUint32(ispePayload[4:8], height)
	ispe := testISOFullBox("ispe", ispePayload)
	ipco := testISOBox("ipco", ispe)
	iprp := testISOBox("iprp", ipco)

	hdlrPayload := make([]byte, 12)
	copy(hdlrPayload[4:8], "pict")
	hdlr := testISOFullBox("hdlr", hdlrPayload)

	meta := testISOFullBox("meta", append(hdlr, iprp...))
	mdat := testISOBox("mdat", []byte("pixel-payload"))
	return append(append(ftyp, meta...), mdat...)
}

func testCR3Bytes() []byte {
	ftyp := testISOBox("ftyp", []byte("crx \x00\x00\x00\x01crx isom"))
	moov := testISOBox("moov", testISOBox("mvhd", make([]byte, 16)))
	mdat := testISOBox("mdat", []byte("raw-sensor-bytes"))
	return append(append(ftyp, moov...), mdat...)
}

func testTIFFRawBytes(order binary.ByteOrder, magic uint16, width, height uint32) []byte {
	buf := make([]byte, 8+2+12*2+4)
	if order == binary.LittleEndian {
		copy(buf[0:2], "II")
	} else {
		copy(buf[0:2], "MM")
	}
	order.PutUint16(buf[2:4], magic)
	order.PutUint32(buf[4:8], 8) // IFD0 offset
	ifd := buf[8:]
	order.PutUint16(ifd[0:2], 2) // 2 entries
	// Entry 0: ImageWidth (0x0100), LONG (4), count 1
	order.PutUint16(ifd[2:4], 0x0100)
	order.PutUint16(ifd[4:6], 4)
	order.PutUint32(ifd[6:10], 1)
	order.PutUint32(ifd[10:14], width)
	// Entry 1: ImageLength (0x0101), LONG (4), count 1
	order.PutUint16(ifd[14:16], 0x0101)
	order.PutUint16(ifd[16:18], 4)
	order.PutUint32(ifd[18:22], 1)
	order.PutUint32(ifd[22:26], height)
	// Next IFD = 0
	order.PutUint32(ifd[26:30], 0)
	return buf
}

func TestBackupImageTypeInspectable(t *testing.T) {
	t.Parallel()
	accepted := []string{
		"image/jpeg",
		"image/png",
		"image/gif",
		"image/heic",
		"image/heif",
		"image/x-adobe-dng",
		"image/dng",
		"image/x-canon-cr2",
		"image/x-canon-cr3",
		"image/x-nikon-nef",
		"image/x-nikon-nrw",
		"image/x-sony-arw",
		"image/x-olympus-orf",
		"image/x-panasonic-rw2",
		"image/x-pentax-pef",
		"image/x-samsung-srw",
		"image/x-hasselblad-3fr",
		"image/tiff",
		"video/quicktime",
		"application/octet-stream",
	}
	for _, ct := range accepted {
		if !backupImageTypeInspectable(ct) {
			t.Errorf("backupImageTypeInspectable(%q) = false, want true", ct)
		}
	}
	rejected := []string{"image/webp", "image/svg+xml", "image/bmp", "image/x-unknown"}
	for _, ct := range rejected {
		if backupImageTypeInspectable(ct) {
			t.Errorf("backupImageTypeInspectable(%q) = true, want false", ct)
		}
	}
}

func TestValidateBackupImagePrefixAcceptsHEICHEIFAndRAW(t *testing.T) {
	t.Parallel()
	realHEIC, err := os.ReadFile(filepath.Join("..", "ffmpeg", "testdata", "display-p3.heic"))
	if err != nil {
		t.Fatalf("read display-p3.heic: %v", err)
	}
	cases := map[string][]byte{
		"real display-p3.heic": realHEIC,
		"heic synthetic":       testHEIFBytes("heic", 4032, 3024),
		"heif mif1 synthetic":  testHEIFBytes("mif1", 4032, 3024),
		"dng little-endian":    testTIFFRawBytes(binary.LittleEndian, 42, 6000, 4000),
		"nef big-endian":       testTIFFRawBytes(binary.BigEndian, 42, 6000, 4000),
		"orf RO magic":         testTIFFRawBytes(binary.LittleEndian, 0x4F52, 4608, 3456),
		"rw2 0x0055 magic":     testTIFFRawBytes(binary.LittleEndian, 0x0055, 5184, 3888),
		"cr3":                  testCR3Bytes(),
	}
	for name, data := range cases {
		if err := inspectBackupImage(bytes.NewReader(data)); err != nil {
			t.Errorf("%s rejected unexpectedly: %v", name, err)
		}
	}
}

func TestValidateBackupImagePrefixRejectsHostileImages(t *testing.T) {
	t.Parallel()
	// HEIC with truncated meta box
	truncatedHEIC := testISOBox("ftyp", []byte("heic\x00\x00\x00\x00heic"))

	// HEIC without ispe
	noISPE := append(
		testISOBox("ftyp", []byte("heic\x00\x00\x00\x00heic")),
		testISOFullBox("meta", testISOBox("iprp", testISOBox("ipco", nil)))...,
	)

	// HEIC with non-pict handler
	badHandler := append(
		testISOBox("ftyp", []byte("heic\x00\x00\x00\x00heic")),
		testISOFullBox("meta", append(
			testISOFullBox("hdlr", []byte{0, 0, 0, 0, 'v', 'i', 'd', 'e', 0, 0, 0, 0}),
			testISOBox("iprp", testISOBox("ipco", testISOFullBox("ispe", []byte{0, 0, 0, 100, 0, 0, 0, 100})))...,
		))...,
	)

	// HEIC with malformed box size (< 8)
	badBoxSize := append(
		testISOBox("ftyp", []byte("heic\x00\x00\x00\x00heic")),
		[]byte{0, 0, 0, 4, 'm', 'e', 't', 'a'}...,
	)

	// TIFF with IFD cycle (nextIFD points back to 8)
	cycleTIFF := testTIFFRawBytes(binary.LittleEndian, 42, 100, 100)
	binary.LittleEndian.PutUint32(cycleTIFF[len(cycleTIFF)-4:], 8)

	// TIFF with out-of-bounds IFD0
	oobTIFF := []byte{'I', 'I', 42, 0, 0xFF, 0xFF, 0, 0}

	// CR3 without moov
	cr3NoMoov := testISOBox("ftyp", []byte("crx \x00\x00\x00\x01crx isom"))

	cases := map[string][]byte{
		"empty":              nil,
		"garbage":            []byte("not an image"),
		"truncated heic":     truncatedHEIC,
		"heic missing ispe":  noISPE,
		"heic zero dims":     testHEIFBytes("heic", 0, 100),
		"heic pixel bomb":    testHEIFBytes("heic", 100000, 100000),
		"heic bad box size":  badBoxSize,
		"heic non-pict hdlr": badHandler,
		"cr3 without moov":   cr3NoMoov,
		"tiff ifd cycle":     cycleTIFF,
		"tiff oob ifd0":      oobTIFF,
		"tiff zero dims":     testTIFFRawBytes(binary.LittleEndian, 42, 0, 100),
		"tiff pixel bomb":    testTIFFRawBytes(binary.LittleEndian, 42, 100000, 100000),
	}
	for name, data := range cases {
		err := inspectBackupImage(bytes.NewReader(data))
		var validationErr store.ValidationError
		if !errors.As(err, &validationErr) {
			t.Errorf("%s: err = %v, want store.ValidationError", name, err)
		}
	}
}

func setupRealResumableBackupServer(t *testing.T) (*Server, *store.Store, string) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir(), store.Options{
		SeedDevelopmentData:               true,
		EnableEncryptedLibraryDBLifecycle: true,
	})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	clock := func() time.Time { return time.Unix(0, 0).UTC() }
	authService := auth.NewServiceWithClock(st, clock)
	manifests := manifest.NewService(st, clock, nil)
	tokens := streamtoken.NewService([]byte("test-token-key"), clock)
	tokens.SetRecorder(st)
	tokens.SetPlaybackGrantResolver(st)
	graphHandler := graph.NewHandler(manifests, authService, st, nil)
	srv := New(
		manifests,
		playback.NewService(st, tokens, clock),
		beam.NewService(st, authService, clock),
		pairing.NewService(st, clock),
		testServerGraphHandler{Handler: graphHandler},
		mediahttp.NewHandler(st, authService, tokens, artwork.NewService(st, nil, t.TempDir()), sessiontest.New(t, nil, t.TempDir(), nil)),
		authService,
		st,
	)
	srv.SetV1Store(st)
	srv.SetBackupIngestEncryptor(testBackupStagingCipher{})
	if err := st.SetLibraryBacking(ctx, "library-local", true, true); err != nil {
		t.Fatalf("SetLibraryBacking: %v", err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, "library-local", testEncryptedLibraryCipher{}); err != nil {
		t.Fatalf("UnsealEncryptedLibraryDB: %v", err)
	}
	key := mintKey(t, st, "backup-profile", "profile-default", store.ScopeBackup)
	return srv, st, key
}

func runResumableUpload(t *testing.T, srv *Server, key, contentType string, body []byte, finalizeBody map[string]string) (int, v1BackupUploadResponse) {
	t.Helper()
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])
	createReq, _ := json.Marshal(v1BackupUploadCreateRequest{
		SHA256:      digest,
		Size:        int64(len(body)),
		ContentType: contentType,
	})
	rec := backupUploadRequest(t, srv, http.MethodPost, "/v1/backups/library-local/uploads", key, createReq, nil)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		return rec.Code, v1BackupUploadResponse{}
	}
	var session v1BackupUploadResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &session); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	if session.Complete {
		return rec.Code, session
	}
	grant := session.UploadGrant.Token
	chunkSum := sha256.Sum256(body)
	chunkHeaders := withUploadGrant(grant, map[string]string{
		backupUploadOffsetHeader:      "0",
		backupUploadChunkSHA256Header: hex.EncodeToString(chunkSum[:]),
	})
	putRec := backupUploadRequest(t, srv, http.MethodPut, "/v1/backups/library-local/uploads/"+session.UploadID, "", body, chunkHeaders)
	if putRec.Code != http.StatusOK {
		t.Fatalf("put chunk = %d: %s", putRec.Code, putRec.Body.String())
	}
	finJSON, _ := json.Marshal(finalizeBody)
	finRec := backupUploadRequest(t, srv, http.MethodPost, "/v1/backups/library-local/uploads/"+session.UploadID+"/finalize", "", finJSON, withUploadGrant(grant, nil))
	var finResp v1BackupUploadResponse
	_ = json.Unmarshal(finRec.Body.Bytes(), &finResp)
	return finRec.Code, finResp
}

func TestV1ResumableLivePhotoPairingAndOriginalImages(t *testing.T) {
	srv, st, key := setupRealResumableBackupServer(t)
	ctx := context.Background()

	stillBytes := testHEIFBytes("heic", 4032, 3024)
	motionBytes := append(testISOBox("ftyp", []byte("qt  \x00\x00\x00\x00qt  ")), []byte("motion-clip-A")...)

	// 1. Still-first resumable pairing
	code, stillResp := runResumableUpload(t, srv, key, "image/heic", stillBytes, map[string]string{
		"fileName":   "IMG_0001.HEIC",
		"pairingKey": "pair-still-first",
		"partRole":   "",
	})
	if code != http.StatusOK || !stillResp.Complete || stillResp.MediaID == "" {
		t.Fatalf("still-first finalize = %d %+v", code, stillResp)
	}
	code, motionResp := runResumableUpload(t, srv, key, "video/quicktime", motionBytes, map[string]string{
		"fileName":   "IMG_0001.MOV",
		"codec":      "hevc",
		"pairingKey": "pair-still-first",
		"partRole":   "motion",
	})
	if code != http.StatusOK || !motionResp.Complete || motionResp.MediaID != stillResp.MediaID {
		t.Fatalf("motion-second finalize = %d %+v, want MediaID %s", code, motionResp, stillResp.MediaID)
	}

	parts, err := st.MediaFilesForMedia(ctx, store.MediaID(stillResp.MediaID), store.LibraryFilter{AllowedIDs: []store.LibraryID{"library-local"}, Revealed: true})
	if err != nil || len(parts) != 2 {
		t.Fatalf("MediaFilesForMedia = %+v, %v; want 2 parts", parts, err)
	}
	if parts[0].PartOrdinal != 0 || parts[0].PartRole != "" || parts[1].PartOrdinal != 1 || parts[1].PartRole != store.PartRoleMotion {
		t.Fatalf("paired parts = %+v", parts)
	}
	// Byte-exact original stored without transcoding.
	storedStill, err := os.ReadFile(parts[0].Path)
	if err != nil || !bytes.Equal(storedStill, stillBytes) {
		t.Fatalf("stored still bytes mismatch: err=%v, len=%d vs %d", err, len(storedStill), len(stillBytes))
	}

	// 2. Re-offer already-deduplicated still & motion -> returns same paired MediaID
	code, dedupStill := runResumableUpload(t, srv, key, "image/heic", stillBytes, nil)
	if code != http.StatusOK || !dedupStill.Deduplicated || dedupStill.MediaID != stillResp.MediaID {
		t.Fatalf("dedup still = %d %+v, want MediaID %s", code, dedupStill, stillResp.MediaID)
	}
	code, dedupMotion := runResumableUpload(t, srv, key, "video/quicktime", motionBytes, nil)
	if code != http.StatusOK || !dedupMotion.Deduplicated || dedupMotion.MediaID != stillResp.MediaID {
		t.Fatalf("dedup motion = %d %+v, want MediaID %s", code, dedupMotion, stillResp.MediaID)
	}

	// 3. Motion-first resumable pairing with HEIF still
	motionB := append(testISOBox("ftyp", []byte("qt  \x00\x00\x00\x00qt  ")), []byte("motion-clip-B")...)
	stillB := testHEIFBytes("mif1", 4032, 3024)
	code, mFirst := runResumableUpload(t, srv, key, "video/quicktime", motionB, map[string]string{
		"fileName":   "IMG_0002.MOV",
		"codec":      "hevc",
		"pairingKey": "pair-motion-first",
		"partRole":   "motion",
	})
	if code != http.StatusOK || !mFirst.Complete || mFirst.MediaID == "" {
		t.Fatalf("motion-first finalize = %d %+v", code, mFirst)
	}
	code, sSecond := runResumableUpload(t, srv, key, "image/heif", stillB, map[string]string{
		"fileName":   "IMG_0002.HEIF",
		"pairingKey": "pair-motion-first",
		"partRole":   "",
	})
	if code != http.StatusOK || !sSecond.Complete || sSecond.MediaID != mFirst.MediaID {
		t.Fatalf("still-second finalize = %d %+v, want MediaID %s", code, sSecond, mFirst.MediaID)
	}

	// 4. Supported RAW original (DNG) passes byte-exact without transcoding
	dngBytes := testTIFFRawBytes(binary.LittleEndian, 42, 6000, 4000)
	code, dngResp := runResumableUpload(t, srv, key, "image/x-adobe-dng", dngBytes, map[string]string{
		"fileName": "IMG_0003.DNG",
	})
	if code != http.StatusOK || !dngResp.Complete || dngResp.ContentType != "image/x-adobe-dng" {
		t.Fatalf("dng finalize = %d %+v", code, dngResp)
	}

	// 5. Hostile HEIC rejected at finalize and session discarded
	hostileHEIC := testHEIFBytes("heic", 100000, 100000)
	code, _ = runResumableUpload(t, srv, key, "image/heic", hostileHEIC, map[string]string{
		"fileName": "bomb.heic",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("hostile HEIC finalize = %d, want 400", code)
	}
}
