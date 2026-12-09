package playback

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/encderiv"
	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

// fakeEncryptedTranscoder stands in for ffmpeg on an Encrypted Library: each
// start uploads an init segment, its media segments and a playlist through the
// run's loopback endpoint, as the real muxer does, before returning.
type fakeEncryptedTranscoder struct {
	fakeTranscoder
	encMu     sync.Mutex
	encStarts []int
	// segment returns the bytes of media segment n; nil means mediaSegment.
	segment func(n int) []byte
}

func (f *fakeEncryptedTranscoder) StartEncryptedHLSSegments(_ context.Context, ep ffmpeg.EncryptedLiveEndpoint, startSegment, _ int, _ ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	f.encMu.Lock()
	f.encStarts = append(f.encStarts, startSegment)
	segment := f.segment
	f.encMu.Unlock()
	if segment == nil {
		segment = func(int) []byte { return mediaSegment() }
	}
	uploads := []struct {
		name string
		body []byte
	}{{"init.mp4", liveInitSegment()}}
	for i := startSegment; i < startSegment+2; i++ {
		uploads = append(uploads, struct {
			name string
			body []byte
		}{fmt.Sprintf("seg%05d.m4s", i), segment(i)})
	}
	uploads = append(uploads, struct {
		name string
		body []byte
	}{"live.m3u8", livePlaylist(startSegment, startSegment+1)})
	for _, u := range uploads {
		if err := putLive(ep.Output+"/"+u.name, u.body); err != nil {
			return nil, err
		}
	}
	return &ffmpeg.HLSProcess{}, nil
}

func (f *fakeEncryptedTranscoder) encryptedStarts() int {
	f.encMu.Lock()
	defer f.encMu.Unlock()
	return len(f.encStarts)
}

// liveInitSegment is a minimal init segment: ftyp, moov.
func liveInitSegment() []byte {
	return append(mp4Box("ftyp", []byte("iso6")), mp4Box("moov", make([]byte, 8))...)
}

// livePlaylist is the muxer's playlist listing segments first..last. A Unix
// socket output publishes a segment once a later one or a playlist that
// lists it confirms it was written whole.
func livePlaylist(first, last int) []byte {
	b := []byte("#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n")
	for i := first; i <= last; i++ {
		b = fmt.Appendf(b, "#EXTINF:4.0,\nseg%05d.m4s\n", i)
	}
	return b
}

// putLive uploads body as the muxer does: to a unix:<dir> output's socket
// for the file, or with HTTP PUT. Either way it returns once the run has
// handled the upload, as the fakes' callers expect.
func putLive(url string, body []byte) error {
	if rest, ok := strings.CutPrefix(url, "unix:"); ok {
		return sendUnix(rest, bytes.NewReader(body))
	}
	req, err := http.NewRequest(http.MethodPut, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	// A repeat init upload is refused (first writer wins), as with ffmpeg.
	if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusConflict {
		return fmt.Errorf("PUT %s: %s", url[strings.LastIndex(url, "/")+1:], resp.Status)
	}
	return nil
}

// sendUnix writes body to the socket at path, then waits for the run to
// close the connection, which it does once it has handled the upload.
func sendUnix(path string, body io.Reader) error {
	conn, err := net.Dial("unix", path)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := io.Copy(conn, body); err != nil {
		return err
	}
	if err := conn.(*net.UnixConn).CloseWrite(); err != nil {
		return err
	}
	_, err = io.Copy(io.Discard, conn)
	return err
}

// testEncryptedSource is a source whose plaintext the engine never needs: the
// fake transcoder does not read it.
func testEncryptedSource(revoked *atomic.Bool) *EncryptedSource {
	src := &EncryptedSource{
		LibraryID:   "library-sealed",
		Fingerprint: "test-encrypted-source",
		Open: func() (io.ReadSeekCloser, error) {
			return nopReadSeekCloser{bytes.NewReader([]byte("plaintext-source"))}, nil
		},
		Size: int64(len("plaintext-source")),
	}
	if revoked != nil {
		src.Revoked = revoked.Load
	}
	return src
}

type nopReadSeekCloser struct{ *bytes.Reader }

func (nopReadSeekCloser) Close() error { return nil }

func encryptedFilePath(sessions *Sessions, key SessionKey, secure *EncryptedSource, durationSeconds, burnSubtitleIndex int, composed bool, name string) (string, error) {
	return sessions.FilePathShaped(context.Background(), key, "", durationSeconds, 1280, 720, false, false,
		copyEvidenceCaps(), VideoSignal{}, burnSubtitleIndex, ffmpeg.AudioProfile{Codec: "aac", Channels: 2}, nil,
		StreamShape{Encrypted: secure, ComposedPicture: composed}, PriorityNormal, name)
}

func TestT3DirectEncryptedSourcesRequireDistinctVerifiedGenerations(t *testing.T) {
	transcoder := &fakeEncryptedTranscoder{}
	s := newTestSessions(t, transcoder, t.TempDir(), nil)
	key := SessionKey{SessionID: "encrypted-generations"}
	const segment = "720p/seg00000.m4s"
	const firstBytes, secondBytes = "first source", "other source"
	first, second := testEncryptedSource(nil), testEncryptedSource(nil)
	first.Open = func() (io.ReadSeekCloser, error) { return nopReadSeekCloser{bytes.NewReader([]byte(firstBytes))}, nil }
	second.Open = func() (io.ReadSeekCloser, error) { return nopReadSeekCloser{bytes.NewReader([]byte(secondBytes))}, nil }
	first.Size, second.Size = int64(len(firstBytes)), int64(len(secondBytes))
	first.Fingerprint, second.Fingerprint = "", ""
	for _, source := range []*EncryptedSource{first, second} {
		if _, err := encryptedFilePath(s, key, source, 120, -1, false, segment); !errors.Is(err, ErrEncryptedLiveUnavailable) {
			t.Errorf("unverified encrypted request = %v, want unavailable", err)
		}
	}
	if entries, err := os.ReadDir(s.dir); err != nil || len(entries) != 0 || transcoder.encryptedStarts() != 0 {
		t.Fatalf("unverified source left artifacts or started an encoder: %v, %v", entries, err)
	}
	first.Fingerprint, second.Fingerprint = "fingerprint-one", "fingerprint-two"
	a, err := encryptedFilePath(s, key, first, 120, -1, false, segment)
	if err != nil {
		t.Fatal(err)
	}
	b, err := encryptedFilePath(s, key, second, 120, -1, false, segment)
	if err != nil || a == b || transcoder.encryptedStarts() != 2 {
		t.Fatalf("second generation = %q, %v, first = %q, starts = %d", b, err, a, transcoder.encryptedStarts())
	}
}

// readLiveArtifact returns the decrypted bytes of an encrypted session file.
func readLiveArtifact(t *testing.T, sessions *Sessions, key SessionKey, path string) []byte {
	t.Helper()
	artifact, err := testArtifactForPath(sessions, key, path)
	if err != nil {
		t.Fatal(err)
	}
	defer artifact.Release()
	f, err := artifact.OpenEncrypted()
	if err != nil {
		t.Fatalf("OpenLiveArtifact(%s): %v", filepath.Base(path), err)
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestEncryptedLiveSessionKeepsOnlyCiphertext runs a session on an Encrypted
// Library end to end through the engine: every file under the transcode root
// is ciphertext, OpenLiveArtifact decrypts it, and the plain path never runs.
func TestEncryptedLiveSessionKeepsOnlyCiphertext(t *testing.T) {
	t.Parallel()
	transcoder := &fakeEncryptedTranscoder{}
	root := t.TempDir()
	sessions := newTestSessions(t, transcoder, root, nil)
	defer sessions.Close()
	key := SessionKey{SessionID: "session-sealed", MediaID: "media-sealed"}
	secure := testEncryptedSource(nil)

	master, err := encryptedFilePath(sessions, key, secure, 120, -1, false, "master.m3u8")
	if err != nil {
		t.Fatalf("master.m3u8: %v", err)
	}
	if raw := mustRead(t, master); bytes.Contains(raw, []byte("#EXTM3U")) {
		t.Fatal("master playlist stored in plaintext")
	}
	if got := string(readLiveArtifact(t, sessions, key, master)); !strings.Contains(got, "720p/index.m3u8") {
		t.Fatalf("decrypted master lacks the 720p rung:\n%s", got)
	}

	segment, err := encryptedFilePath(sessions, key, secure, 120, -1, false, "720p/seg00000.m4s")
	if err != nil {
		t.Fatalf("segment: %v", err)
	}
	if raw := mustRead(t, segment); bytes.Contains(raw, []byte("media-bytes")) || bytes.Contains(raw, []byte("moof")) {
		t.Fatal("segment stored in plaintext")
	}
	if got := readLiveArtifact(t, sessions, key, segment); !bytes.Equal(got, mediaSegment()) {
		t.Fatalf("decrypted segment = %q, want the uploaded bytes", got)
	}
	variant, err := encryptedFilePath(sessions, key, secure, 120, -1, false, "720p/index.m3u8")
	if err != nil {
		t.Fatalf("variant playlist: %v", err)
	}
	if got := string(readLiveArtifact(t, sessions, key, variant)); !strings.Contains(got, "seg00000.m4s") {
		t.Fatalf("decrypted variant playlist lacks segment 0:\n%s", got)
	}

	if transcoder.encryptedStarts() == 0 {
		t.Fatal("encrypted path never started")
	}
	transcoder.mu.Lock()
	plainStarts := len(transcoder.starts)
	transcoder.mu.Unlock()
	if plainStarts != 0 {
		t.Fatalf("plain transcode started %d times on an encrypted session", plainStarts)
	}

	// No file anywhere under the root carries a plaintext marker: the
	// uploaded playlist was discarded and nothing was stored as uploaded.
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw := mustRead(t, path)
		for _, marker := range []string{"#EXTM3U", "media-bytes", "moof", "ftyp", "plaintext-source"} {
			if bytes.Contains(raw, []byte(marker)) {
				t.Errorf("%s holds plaintext %q", filepath.Base(path), marker)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestEncryptedLiveSessionEndsWhenRevoked proves a revoked source tears the
// session down: the directory goes and its files can no longer be opened.
func TestEncryptedLiveSessionEndsWhenRevoked(t *testing.T) {
	t.Parallel()
	sessions := newTestSessions(t, &fakeEncryptedTranscoder{}, t.TempDir(), nil)
	sessions.revocationPoll = 5 * time.Millisecond
	defer sessions.Close()
	key := SessionKey{SessionID: "session-revoke", MediaID: "media-revoke"}
	var revoked atomic.Bool

	segment, err := encryptedFilePath(sessions, key, testEncryptedSource(&revoked), 120, -1, false, "720p/seg00000.m4s")
	if err != nil {
		t.Fatalf("segment: %v", err)
	}
	dir := filepath.Dir(filepath.Dir(segment))
	revoked.Store(true)
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, statErr := os.Stat(dir)
		artifact, openErr := testArtifactForPath(sessions, key, segment)
		if artifact != nil {
			artifact.Release()
		}
		if errors.Is(statErr, os.ErrNotExist) && errors.Is(openErr, ErrSessionEvicted) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("after revocation: stat err %v, open err %v", statErr, openErr)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestEncryptedLiveSetupRefusesRevocationDuringPlaylistWrite(t *testing.T) {
	for _, tc := range []struct {
		name     string
		artifact string
		poll     time.Duration
	}{
		{name: "playlist", artifact: masterPlaylistName, poll: 5 * time.Millisecond},
		{name: "segment before first poll", artifact: "720p/seg00000.m4s", poll: time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transcoder := &fakeEncryptedTranscoder{}
			s := newTestSessions(t, transcoder, t.TempDir(), nil)
			s.revocationPoll = tc.poll
			var sealed atomic.Bool
			source := testEncryptedSource(nil)
			source.Revoked = sealed.Load
			pollFinished := make(chan (<-chan struct{}), 1)
			if tc.artifact == masterPlaylistName {
				source.Revoked = func() bool {
					if !sealed.Swap(false) {
						return false
					}
					// While the writer is held, releasing the watcher's library
					// operation signals that it finished processing this poll.
					s.mu.Lock()
					if s.libraryChanged == nil {
						s.libraryChanged = make(chan struct{})
					}
					pollFinished <- s.libraryChanged
					s.mu.Unlock()
					return true
				}
			}
			entered, release := scratchLatch(t)
			defer release.open()
			s.writeSetupPlaylist = func(session *hlsSession, rel string, data []byte) error {
				if err := session.writePlaylist(rel, data); err != nil {
					return err
				}
				if rel == masterPlaylistName {
					close(entered)
					<-release.ch
				}
				return nil
			}
			request := make(chan error, 1)
			go func() {
				key := SessionKey{SessionID: "sealed-during-setup", MediaID: "media"}
				_, err := encryptedFilePath(s, key, source, 120, -1, false, tc.artifact)
				request <- err
			}()
			waitScratchSignal(t, entered)
			sealed.Store(true)
			if tc.artifact == masterPlaylistName {
				select {
				case done := <-pollFinished:
					waitScratchSignal(t, done)
				case <-time.After(5 * time.Second):
					t.Fatal("revocation was not checked while the playlist write was blocked")
				}
			}
			release.open()
			if err := waitScratchResult(t, request); !errors.Is(err, ErrSessionEvicted) {
				t.Errorf("artifact request = %v, want ErrSessionEvicted (HTTP 410)", err)
			}
			if starts := transcoder.encryptedStarts(); starts != 0 {
				t.Errorf("encoder starts = %d, want 0", starts)
			}
		})
	}
}

// prepareEncryptedSession isolates publication and reuse from artifact validation.
func prepareEncryptedSession(s *Sessions, key SessionKey, source *EncryptedSource) (*hlsSession, error) {
	binding, err := s.BindLive(key)
	if err != nil {
		return nil, err
	}
	defer binding.Release()
	if err := binding.Attach(store.LibraryID(source.LibraryID), "", nil); err != nil {
		return nil, err
	}
	session, scratch, err := binding.prepare(context.Background(), "", 120, 1280, 720, false, false,
		copyEvidenceCaps(), VideoSignal{}, -1, ffmpeg.AudioProfile{Codec: "aac", Channels: 2}, nil,
		StreamShape{Encrypted: source}, PriorityNormal)
	if scratch != nil {
		s.releaseScratch(scratch)
	}
	return session, err
}

func TestEncryptedLiveSetupRejectsSealAfterRevocationCheck(t *testing.T) {
	s := newTestSessions(t, &fakeEncryptedTranscoder{}, t.TempDir(), nil)
	s.revocationPoll = time.Hour
	key := SessionKey{SessionID: "seal-before-publication", MediaID: "media"}
	token := make(chan struct{})
	source := testEncryptedSource(nil)
	source.Revocation = token
	var writeErr error
	s.writeSetupPlaylist = func(session *hlsSession, rel string, data []byte) error {
		writeErr = session.writePlaylist(rel, data)
		return writeErr
	}
	source.Revoked = func() bool {
		close(token)
		return false
	}
	if _, err := prepareEncryptedSession(s, key, source); !errors.Is(err, ErrSessionEvicted) {
		t.Errorf("publication = %v, want ErrSessionEvicted", err)
	}
	if writeErr != nil {
		t.Fatalf("playlist write fixture: %v", writeErr)
	}
	select {
	case <-token:
	default:
		t.Fatal("setup did not reach the revocation check")
	}
}

func TestEncryptedLiveSealBeforeNextPoll(t *testing.T) {
	s := newTestSessions(t, &fakeEncryptedTranscoder{}, t.TempDir(), nil)
	s.revocationPoll = time.Hour
	key := SessionKey{SessionID: "seal-after-publication", MediaID: "media"}
	token := make(chan struct{})
	source := testEncryptedSource(nil)
	source.Revocation = token
	path, err := encryptedFilePath(s, key, source, 120, -1, false, masterPlaylistName)
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := testArtifactForPath(s, key, path)
	if err != nil {
		t.Fatal(err)
	}
	defer artifact.Release()
	file, err := artifact.OpenEncrypted()
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	close(token)

	t.Run("reuse", func(t *testing.T) {
		if _, err := prepareEncryptedSession(s, key, source); !errors.Is(err, ErrSessionEvicted) {
			t.Errorf("reuse = %v, want ErrSessionEvicted", err)
		}
	})
	t.Run("open", func(t *testing.T) {
		if err := artifact.validate(false); !errors.Is(err, ErrSessionEvicted) {
			t.Errorf("artifact validation = %v, want ErrSessionEvicted", err)
		}
		reopened, err := artifact.OpenEncrypted()
		if reopened != nil {
			_ = reopened.Close()
		}
		if !errors.Is(err, ErrSessionEvicted) {
			t.Errorf("open = %v, want ErrSessionEvicted", err)
		}
	})
	t.Run("read", func(t *testing.T) {
		if n, err := file.Read(make([]byte, 8)); n != 0 || !errors.Is(err, encderiv.ErrLiveSessionClosed) {
			t.Errorf("read = %d bytes, %v, want ErrLiveSessionClosed", n, err)
		}
	})
	t.Run("unseal", func(t *testing.T) {
		fresh := testEncryptedSource(nil)
		fresh.Revocation = make(chan struct{})
		session, err := prepareEncryptedSession(s, key, fresh)
		if err != nil || session == artifact.session {
			t.Fatalf("unsealed source did not get a new session: %v", err)
		}
	})
}

// TestEncryptedLiveSessionRefusesUnsupportedShapes covers ADR-0236 D4.
func TestEncryptedLiveSessionRefusesUnsupportedShapes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		duration int
		burn     int
		composed bool
	}{
		{"burned-in subtitle", 120, 0, false},
		{"composed picture", 120, -1, true},
		{"unknown duration", 0, -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			transcoder := &fakeEncryptedTranscoder{}
			sessions := newTestSessions(t, transcoder, t.TempDir(), nil)
			defer sessions.Close()
			key := SessionKey{SessionID: "session-shape", MediaID: "media-shape"}
			_, err := encryptedFilePath(sessions, key, testEncryptedSource(nil), tc.duration, tc.burn, tc.composed, "master.m3u8")
			if !errors.Is(err, ErrEncryptedLiveUnavailable) {
				t.Fatalf("err = %v, want ErrEncryptedLiveUnavailable", err)
			}
			if transcoder.encryptedStarts() != 0 {
				t.Fatal("refused shape started an encoder")
			}
		})
	}
}

// TestEncryptedLiveSessionNeedsTheEncryptedTranscoder refuses a session when
// the transcoder cannot run the encrypted path, rather than falling back to a
// plaintext transcode.
func TestEncryptedLiveSessionNeedsTheEncryptedTranscoder(t *testing.T) {
	t.Parallel()
	transcoder := &fakeTranscoder{}
	sessions := newTestSessions(t, transcoder, t.TempDir(), nil)
	defer sessions.Close()
	key := SessionKey{SessionID: "session-plain", MediaID: "media-plain"}
	_, err := encryptedFilePath(sessions, key, testEncryptedSource(nil), 120, -1, false, "720p/seg00000.m4s")
	if !errors.Is(err, ErrEncryptedLiveUnavailable) {
		t.Fatalf("err = %v, want ErrEncryptedLiveUnavailable", err)
	}
	transcoder.mu.Lock()
	defer transcoder.mu.Unlock()
	if len(transcoder.starts) != 0 {
		t.Fatal("plain transcode started for an encrypted session")
	}
}

// TestEncryptedLiveSessionDetectsAnEmptySegmentThroughDecryption: the
// past-the-end check reads the decrypted segment, not its ciphertext.
func TestEncryptedLiveSessionDetectsAnEmptySegmentThroughDecryption(t *testing.T) {
	t.Parallel()
	transcoder := &fakeEncryptedTranscoder{segment: func(int) []byte { return emptySegment() }}
	sessions := newTestSessions(t, transcoder, t.TempDir(), nil)
	defer sessions.Close()
	key := SessionKey{SessionID: "session-empty", MediaID: "media-empty"}
	_, err := encryptedFilePath(sessions, key, testEncryptedSource(nil), 120, -1, false, "720p/seg00010.m4s")
	if !errors.Is(err, ErrSourceEnded) {
		t.Fatalf("err = %v, want ErrSourceEnded", err)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- path is beneath a test-owned temporary directory.
	if err != nil {
		t.Fatal(err)
	}
	return data
}
