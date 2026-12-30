package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/libencrypt"
	"github.com/beamfall/core/internal/mediahttp"
	"github.com/beamfall/core/internal/playback/sessiontest"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	"github.com/beamfall/core/internal/streamtoken"
)

// encryptedDirectPlayFixture wires the encrypted-Library direct-play route the
// way the composition root does: the SAME adapter value app.New passes to
// SetEncryptedBytes, over a real libencrypt.Manager, plus the same
// Provisioned-and-Sealed predicate. Nothing about the encrypted byte path is
// faked, so a regression in the adapter's interface set is visible here as a
// wrong HTTP status rather than as a silently skipped probe.
type encryptedDirectPlayFixture struct {
	handler     *mediahttp.Handler
	token       string
	plaintext   []byte
	adapter     appLibEncryptDBCipher
	mediaPath   string
	fingerprint string
}

const encryptedDirectPlayLibraryID = store.LibraryID("library-local")

func newEncryptedDirectPlayFixture(t *testing.T, legacy bool) encryptedDirectPlayFixture {
	t.Helper()
	return newEncryptedDirectPlayFixtureWith(t, legacy, []byte("0123456789"))
}

func newEncryptedDirectPlayFixtureWith(t *testing.T, legacy bool, plaintext []byte) encryptedDirectPlayFixture {
	t.Helper()
	const libraryID = encryptedDirectPlayLibraryID
	const mediaID = store.MediaID("media-alpha")
	const sessionID = store.SessionID("session-default")
	ctx := context.Background()

	st := storetest.Open(t)
	// The at-rest regime is active for this Library, which is
	// what routes its media bytes onto the encrypted branch of the byte route.
	if err := st.SetLibraryBacking(ctx, libraryID, false, true); err != nil {
		t.Fatalf("SetLibraryBacking: %v", err)
	}

	secrets := memSecretStore{}
	manager := libencrypt.NewManagerWithParams(secrets, libencrypt.TestArgon2Params)
	if _, err := manager.Provision(string(libraryID), libencrypt.UnsealModeAuto, ""); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if legacy {
		useLegacyDirectPlayKeyBundle(t, secrets)
		// The active format is installed with the DEK at unseal, so reload the
		// rewritten legacy bundle the way a legacy Library boots in production.
		manager.Seal(string(libraryID))
		if sealed := manager.BootUnseal([]string{string(libraryID)}); len(sealed) != 0 {
			t.Fatalf("BootUnseal left %v sealed", sealed)
		}
	}
	adapter := appLibEncryptDBCipher{manager: manager}

	// Ingest order, as in production: the plaintext object is cataloged first —
	// the persisted content fingerprint is the PLAINTEXT identity — and the
	// object is then encrypted in place under that identity as its AAD.
	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, libraryID, []string{root}); err != nil {
		t.Fatalf("SetLibraryRoots: %v", err)
	}
	mediaPath := filepath.Join(root, "media.bin")
	if err := os.WriteFile(mediaPath, plaintext, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.SetPrimaryMediaFile(ctx, mediaID, mediaPath); err != nil {
		t.Fatalf("SetPrimaryMediaFile: %v", err)
	}
	fingerprint, err := store.HashMediaFileContent(mediaPath)
	if err != nil {
		t.Fatal(err)
	}
	ciphertextPath := filepath.Join(t.TempDir(), "media.enc")
	if err := adapter.EncryptObjectFile(string(libraryID), mediaPath, ciphertextPath, fingerprint); err != nil {
		t.Fatalf("EncryptObjectFile: %v", err)
	}
	if err := os.Rename(ciphertextPath, mediaPath); err != nil {
		t.Fatal(err)
	}

	authService := auth.NewService(st)
	now := time.Unix(100, 0).UTC()
	tokens := streamtoken.NewService([]byte("test-token-key"), func() time.Time { return now })
	scope, err := authService.Scope(ctx, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	token, err := tokens.Issue(ctx, streamtoken.Grant{
		Target:    streamtoken.TargetMediaDirect,
		MediaID:   mediaID,
		DeviceID:  scope.DeviceID,
		SessionID: scope.SessionID,
		ProfileID: scope.ProfileID,
		ExpiresAt: now.Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}

	handler := mediahttp.NewHandler(st, authService, tokens, artwork.NewService(st, nil, t.TempDir()), sessiontest.New(t, nil, t.TempDir(), nil))
	// Both wirings are copied verbatim from the composition root (app.New).
	handler.SetSealed(func(id store.LibraryID) bool {
		return manager.Provisioned(string(id)) && manager.Sealed(string(id))
	})
	handler.SetEncryptedBytes(adapter)

	return encryptedDirectPlayFixture{
		handler: handler, token: token, plaintext: plaintext,
		adapter: adapter, mediaPath: mediaPath, fingerprint: fingerprint,
	}
}

// TestEncryptedLibraryDirectPlayServesRangeThroughProductionAdapter is the
// production-wiring proof for COREAPI-AUDIT-0822-2. The direct-play route
// probes its encrypted-bytes dependency for the streaming extension at run
// time; before this ticket only the test fake satisfied it, so the real server
// answered 416 to every Range request on an encrypted Library and no player
// could seek. A 206 with the exact requested plaintext slice can only be
// produced through the streaming branch.
func TestEncryptedLibraryDirectPlayServesRangeThroughProductionAdapter(t *testing.T) {
	t.Parallel()
	checkEncryptedDirectPlayRange(t, newEncryptedDirectPlayFixture(t, false))
}

func checkEncryptedDirectPlayRange(t *testing.T, fixture encryptedDirectPlayFixture) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/media/direct/"+fixture.token, nil)
	req.Header.Set("Range", "bytes=2-5")
	rec := httptest.NewRecorder()

	fixture.handler.Direct(rec, req)

	if rec.Code != http.StatusPartialContent {
		t.Fatalf("status = %d, want %d (a Range request on an encrypted Library must stream): %s", rec.Code, http.StatusPartialContent, rec.Body.String())
	}
	if rec.Body.String() != "2345" {
		t.Fatalf("body = %q, want the decrypted range bytes %q", rec.Body.String(), "2345")
	}
	if got, want := rec.Header().Get("Content-Range"), "bytes 2-5/10"; got != want {
		t.Fatalf("Content-Range = %q, want %q (the range is resolved against the PLAINTEXT length)", got, want)
	}
}

func TestEncryptedLibraryDirectPlayKeepsOpenedCiphertextAfterPathReplacement(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		legacy bool
		magic  string
	}{
		{name: "v1", legacy: true, magic: "BFE1"},
		{name: "v2", magic: "BFE2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newEncryptedDirectPlayFixture(t, tc.legacy)
			checkEncryptedDirectPlayRange(t, fixture)

			// A reopen should succeed under the same identity but return different bytes.
			replacement := filepath.Join(filepath.Dir(fixture.mediaPath), "replacement.enc")
			if err := fixture.adapter.EncryptObject(encryptedDirectPlayLibraryID, strings.NewReader("abcdefghij"), replacement,
				string(libencrypt.ObjectClassMediaBytes), fixture.fingerprint); err != nil {
				t.Fatalf("encrypt replacement: %v", err)
			}

			swapped := false
			fixture.handler.SetEncryptedBytes(swapDirectPlayCiphertext{
				appLibEncryptDBCipher: fixture.adapter,
				beforeDecrypt: func(ciphertext *os.File) {
					var magic [4]byte
					if _, err := ciphertext.ReadAt(magic[:], 0); err != nil || string(magic[:]) != tc.magic {
						t.Fatalf("opened ciphertext magic = %q, err = %v, want %q", magic, err, tc.magic)
					}
					if err := os.Rename(replacement, fixture.mediaPath); err != nil {
						t.Fatalf("replace ciphertext after root-open: %v", err)
					}
					swapped = true
				},
			})
			checkEncryptedDirectPlayRange(t, fixture)
			if !swapped {
				t.Fatal("direct play never handed the root-opened ciphertext to the adapter")
			}
		})
	}
}

type swapDirectPlayCiphertext struct {
	appLibEncryptDBCipher
	beforeDecrypt func(*os.File)
}

func (c swapDirectPlayCiphertext) OpenDecryptFile(libraryID store.LibraryID, ciphertext *os.File, objectClass, immutableObjectID string) (io.ReadSeekCloser, error) {
	c.beforeDecrypt(ciphertext)
	return c.appLibEncryptDBCipher.OpenDecryptFile(libraryID, ciphertext, objectClass, immutableObjectID)
}

// A bundle without an atRestFormat field represents a legacy v1 generation.
func useLegacyDirectPlayKeyBundle(t *testing.T, secrets memSecretStore) {
	t.Helper()
	for ref, raw := range secrets {
		if !strings.HasSuffix(ref, "-bundle") {
			continue
		}
		var envelope map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &envelope); err != nil {
			t.Fatalf("decode key bundle envelope: %v", err)
		}
		var payload string
		if err := json.Unmarshal(envelope["payload"], &payload); err != nil {
			t.Fatalf("decode key bundle payload: %v", err)
		}
		var bundle map[string]json.RawMessage
		if err := json.Unmarshal([]byte(payload), &bundle); err != nil {
			t.Fatalf("decode key bundle: %v", err)
		}
		delete(bundle, "atRestFormat")
		legacy, err := json.Marshal(bundle)
		if err != nil {
			t.Fatalf("encode legacy key bundle: %v", err)
		}
		envelope["payload"], err = json.Marshal(string(legacy))
		if err != nil {
			t.Fatalf("encode legacy key bundle payload: %v", err)
		}
		encoded, err := json.Marshal(envelope)
		if err != nil {
			t.Fatalf("encode legacy key bundle envelope: %v", err)
		}
		secrets[ref] = string(encoded)
		return
	}
	t.Fatal("provisioning did not write a key bundle")
}

// atRestV2ChunkSize mirrors libencrypt's v2 plaintext chunk size, which the
// package keeps unexported; the ranges below are placed against it.
const atRestV2ChunkSize = 64 << 10

// TestEncryptedLibraryDirectPlayRangesCrossChunkBoundaries drives real v2
// ciphertext through the production adapter with ranges that straddle a chunk
// boundary and that end in the short final chunk (CORE-0598). A reader that
// mis-indexes frames, drops a chunk tail, or miscounts the final frame's length
// returns the wrong bytes or the wrong Content-Range here.
func TestEncryptedLibraryDirectPlayRangesCrossChunkBoundaries(t *testing.T) {
	t.Parallel()
	plaintext := make([]byte, 2*atRestV2ChunkSize+1000)
	for i := range plaintext {
		plaintext[i] = byte(i*7 + i/251)
	}
	fixture := newEncryptedDirectPlayFixtureWith(t, false, plaintext)
	size := len(plaintext)

	for _, tc := range []struct {
		name       string
		header     string
		start, end int
	}{
		{name: "straddles first boundary", header: "bytes=65530-65545", start: 65530, end: 65545},
		{name: "spans a whole chunk into the final one", header: "bytes=65535-131080", start: 65535, end: 131080},
		{name: "ends on the final byte", header: fmt.Sprintf("bytes=131000-%d", size-1), start: 131000, end: size - 1},
		{name: "open-ended from inside the final chunk", header: "bytes=131072-", start: 131072, end: size - 1},
		{name: "suffix crossing into the final chunk", header: "bytes=-1500", start: size - 1500, end: size - 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/media/direct/"+fixture.token, nil)
			req.Header.Set("Range", tc.header)
			rec := httptest.NewRecorder()

			fixture.handler.Direct(rec, req)

			if rec.Code != http.StatusPartialContent {
				t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusPartialContent, rec.Body.String())
			}
			if !bytes.Equal(rec.Body.Bytes(), plaintext[tc.start:tc.end+1]) {
				t.Fatalf("body is %d bytes and differs from plaintext[%d:%d]", rec.Body.Len(), tc.start, tc.end+1)
			}
			if got, want := rec.Header().Get("Content-Range"), fmt.Sprintf("bytes %d-%d/%d", tc.start, tc.end, size); got != want {
				t.Fatalf("Content-Range = %q, want %q", got, want)
			}
		})
	}
}

// TestEncryptedLibraryDirectPlayRevalidatesWithLastModified pins the
// conditional-GET arm (CORE-0598): an encrypted whole-object response carries
// Last-Modified from the opened file, as a plaintext one does, so a client
// revalidating with If-Modified-Since gets 304 instead of the object again.
func TestEncryptedLibraryDirectPlayRevalidatesWithLastModified(t *testing.T) {
	t.Parallel()
	fixture := newEncryptedDirectPlayFixture(t, false)
	// Move the file's date away from the catalog row's, so the header can only
	// match if it is read from the opened file.
	opened := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(fixture.mediaPath, opened, opened); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	fixture.handler.Direct(rec, httptest.NewRequest(http.MethodGet, "/api/media/direct/"+fixture.token, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	lastModified := rec.Header().Get("Last-Modified")
	if want := opened.Format(http.TimeFormat); lastModified != want {
		t.Fatalf("Last-Modified = %q, want the opened file's mod time %q", lastModified, want)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/media/direct/"+fixture.token, nil)
	req.Header.Set("If-Modified-Since", lastModified)
	revalidated := httptest.NewRecorder()
	fixture.handler.Direct(revalidated, req)
	if revalidated.Code != http.StatusNotModified {
		t.Fatalf("revalidation status = %d, want %d", revalidated.Code, http.StatusNotModified)
	}
	if revalidated.Body.Len() != 0 {
		t.Fatalf("revalidation body = %d bytes, want none", revalidated.Body.Len())
	}
}

// TestEncryptedLibraryDirectPlayServesWholeObjectThroughProductionAdapter
// pins the no-Range arm of the same wiring: it is served by the streaming
// reader too, so the whole-object buffering fallback is unreachable from the
// direct-play path for media bytes.
func TestEncryptedLibraryDirectPlayServesWholeObjectThroughProductionAdapter(t *testing.T) {
	t.Parallel()
	fixture := newEncryptedDirectPlayFixture(t, false)

	req := httptest.NewRequest(http.MethodGet, "/api/media/direct/"+fixture.token, nil)
	rec := httptest.NewRecorder()

	fixture.handler.Direct(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if rec.Body.String() != string(fixture.plaintext) {
		t.Fatalf("body = %q, want the decrypted object %q", rec.Body.String(), fixture.plaintext)
	}
	if got := rec.Header().Get("Accept-Ranges"); got != "bytes" {
		t.Fatalf("Accept-Ranges = %q, want %q — a seekable reader must advertise range support", got, "bytes")
	}
}

// TestEncryptedByteAdapterRejectsWrongObjectIdentityOnOpen keeps the streaming
// arm bound to the same fail-closed object identity the buffered arm already
// had: ciphertext presented under another object's identity must not open.
func TestEncryptedByteAdapterRejectsWrongObjectIdentityOnOpen(t *testing.T) {
	t.Parallel()
	const libraryID = store.LibraryID("library-local")
	manager := libencrypt.NewManagerWithParams(memSecretStore{}, libencrypt.TestArgon2Params)
	if _, err := manager.Provision(string(libraryID), libencrypt.UnsealModeAuto, ""); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	adapter := appLibEncryptDBCipher{manager: manager}

	plaintextPath := filepath.Join(t.TempDir(), "object.plain")
	if err := os.WriteFile(plaintextPath, []byte("plain media bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	ciphertextPath := filepath.Join(t.TempDir(), "object.enc")
	if err := adapter.EncryptObjectFile(string(libraryID), plaintextPath, ciphertextPath, "sha256:open-reader-object"); err != nil {
		t.Fatalf("EncryptObjectFile: %v", err)
	}

	reader, err := adapter.OpenDecryptReader(libraryID, ciphertextPath, string(libencrypt.ObjectClassMediaBytes), "sha256:open-reader-object")
	if err != nil {
		t.Fatalf("OpenDecryptReader: %v", err)
	}
	_ = reader.Close()

	if _, err := adapter.OpenDecryptReader(libraryID, ciphertextPath, string(libencrypt.ObjectClassMediaBytes), "sha256:some-other-object"); err == nil {
		t.Fatal("OpenDecryptReader with a foreign object identity must fail closed")
	}
	if _, err := adapter.OpenDecryptReader(libraryID, ciphertextPath, "made-up-class", "sha256:open-reader-object"); err == nil {
		t.Fatal("OpenDecryptReader with an unknown object class must fail closed")
	}
}
