//go:build linux || darwin

package encderiv

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// unixRunFixture is a live run whose encoder output is the Unix socket
// directory (CORE-3940).
type unixRunFixture struct {
	run     *LiveRun
	session *LiveSession
	dir     string
}

func startUnixRun(t *testing.T, edit func(*LiveRunConfig)) *unixRunFixture {
	t.Helper()
	session := newTestLiveSession(t)
	source := &countingOpener{data: testPayload(1000)}
	cfg := LiveRunConfig{
		Session: session,
		Rung:    testLiveRung,
		Open:    source.open,
		Size:    1000,
		peer:    acceptPeer,
	}
	if edit != nil {
		edit(&cfg)
	}
	run, err := StartLiveRun(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(run.Revoke)
	dir, ok := strings.CutPrefix(run.OutputURL(), "unix:")
	if !ok {
		t.Fatalf("output = %q, want a unix: directory", run.OutputURL())
	}
	return &unixRunFixture{run: run, session: session, dir: dir}
}

// send connects to the output socket for name, writes body and closes.
func (f *unixRunFixture) send(t *testing.T, name string, body []byte) {
	t.Helper()
	conn, err := net.Dial("unix", filepath.Join(f.dir, name))
	if err != nil {
		t.Fatalf("dial %s: %v", name, err)
	}
	if _, err := conn.Write(body); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
}

func (f *unixRunFixture) published(name string) bool {
	lf, err := f.session.Open(testLiveRung + "/" + name)
	if err != nil {
		return false
	}
	_ = lf.Close()
	return true
}

func (f *unixRunFixture) waitPublished(t *testing.T, name string) {
	t.Helper()
	waitUntil(t, name+" published", func() bool { return f.published(name) })
}

// staged reports whether name sits in the rung directory unpublished.
func (f *unixRunFixture) staged(t *testing.T, name string) bool {
	t.Helper()
	for _, file := range sessionFiles(t, f.session.Dir()) {
		if file == testLiveRung+"/"+name+".part" {
			return true
		}
	}
	return false
}

func (f *unixRunFixture) waitFailed(t *testing.T) error {
	t.Helper()
	select {
	case <-f.run.Failed():
		return f.run.Err()
	case <-time.After(10 * time.Second):
		t.Fatal("the run did not fail")
		return nil
	}
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func testInitSegment() []byte {
	return append(mp4Box("ftyp", []byte("iso6\x00\x00\x00\x00iso6")), mp4Box("moov", make([]byte, 24))...)
}

func testMediaSegment(seq int) []byte {
	b := mp4Box("styp", []byte("msdh\x00\x00\x00\x00msdh"))
	b = append(b, mp4Box("moof", []byte(fmt.Sprintf("moof-%08d", seq)))...)
	return append(b, mp4Box("mdat", fmt.Appendf(nil, "%064d", seq))...)
}

func testPlaylist(through int) []byte {
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n")
	for i := 0; i <= through; i++ {
		fmt.Fprintf(&b, "#EXTINF:4.0,\nseg%05d.m4s\n", i)
	}
	return []byte(b.String())
}

func TestUnixOutputRefusesAnotherUserBySeam(t *testing.T) {
	t.Parallel()
	for name, peerUID := range map[string]func(*net.UnixConn) (int, error){
		"other user": func(*net.UnixConn) (int, error) { return os.Geteuid() + 1, nil },
		"unreadable": func(*net.UnixConn) (int, error) { return 0, errors.New("no credentials") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := startUnixRun(t, func(c *LiveRunConfig) { c.peerUID = peerUID })
			f.send(t, liveInitName, testInitSegment())
			if err := f.waitFailed(t); !errors.Is(err, errForbidden) {
				t.Fatalf("run error = %v, want errForbidden", err)
			}
			// The output stops: no socket accepts another connection.
			waitUntil(t, "sockets closed", func() bool {
				conn, err := net.Dial("unix", filepath.Join(f.dir, "seg00000.m4s"))
				if err == nil {
					_ = conn.Close()
				}
				return err != nil
			})
			f.run.Revoke()
			if f.published(liveInitName) || f.staged(t, liveInitName) {
				t.Fatal("an upload from another user was kept")
			}
		})
	}
}

// TestUnixOutputRefusesUploadOverHTTP: with Unix socket output, a request
// with the token for an upload is not the encoder's and fails the run.
func TestUnixOutputRefusesUploadOverHTTP(t *testing.T) {
	t.Parallel()
	f := startUnixRun(t, nil)
	base := strings.TrimSuffix(f.run.SourceURL(), sourcePath)
	req, err := http.NewRequest(http.MethodPut, base+outPath+"/"+testLiveRung+"/"+liveInitName, bytes.NewReader(testInitSegment()))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := testClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
	if err := f.waitFailed(t); !errors.Is(err, errForbidden) {
		t.Fatalf("run error = %v, want errForbidden", err)
	}
}

// TestUnixOutputRefusesNobodyPeer connects as another real user. Only root
// can start a process as another user, so it skips otherwise.
func TestUnixOutputRefusesNobodyPeer(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to connect as nobody")
	}
	nobody, err := user.Lookup("nobody")
	if err != nil {
		t.Skip(err)
	}
	uid, _ := strconv.ParseUint(nobody.Uid, 10, 32)
	gid, _ := strconv.ParseUint(nobody.Gid, 10, 32)
	f := startUnixRun(t, nil)
	// Let nobody reach the socket, so that only the peer check refuses it.
	if err := os.Chmod(f.dir, 0o711); err != nil { //nolint:gosec // test opens the private directory on purpose
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(f.dir, liveInitName), 0o777); err != nil { //nolint:gosec // as above
		t.Fatal(err)
	}
	cmd := helperClient(t, publicCopy(t), filepath.Join(f.dir, liveInitName), testInitSegment())
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("client as nobody: %v: %s", err, out)
	}
	if err := f.waitFailed(t); !errors.Is(err, errForbidden) {
		t.Fatalf("run error = %v, want errForbidden", err)
	}
	f.run.Revoke()
	if f.published(liveInitName) || f.staged(t, liveInitName) {
		t.Fatal("an upload from nobody was kept")
	}
}

// publicCopy copies the test binary where any user can run it.
func publicCopy(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "bf-client-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o755); err != nil { //nolint:gosec // the copy must be runnable by nobody
		t.Fatal(err)
	}
	self, err := os.ReadFile(os.Args[0]) // #nosec G703 -- the running test binary
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "client")
	if err := os.WriteFile(bin, self, 0o755); err != nil { //nolint:gosec // as above
		t.Fatal(err)
	}
	return bin
}

const (
	helperSocketEnv = "BF_ENCDERIV_UNIX_CLIENT_SOCKET"
	helperBodyEnv   = "BF_ENCDERIV_UNIX_CLIENT_BODY"
)

// helperClient runs the test binary as TestUnixOutputHelperClient, which
// connects to socket, writes body, closes and exits.
func helperClient(t *testing.T, bin, socket string, body []byte) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(bin, "-test.run=^TestUnixOutputHelperClient$", "-test.count=1") // #nosec G204 G702 -- the test binary
	cmd.Env = append(os.Environ(), helperSocketEnv+"="+socket, helperBodyEnv+"="+hex.EncodeToString(body))
	cmd.Dir = filepath.Dir(bin)
	return cmd
}

func TestUnixOutputHelperClient(t *testing.T) {
	socket := os.Getenv(helperSocketEnv)
	if socket == "" {
		t.Skip("runs only as a helper process")
	}
	conn, err := net.Dial("unix", socket) // #nosec G704 -- the socket the parent test bound
	if err != nil {
		t.Fatal(err)
	}
	body, err := hex.DecodeString(os.Getenv(helperBodyEnv))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestUnixOutputPublishesUploadFromExitedClient is the CORE-3940
// regression: the encoder writes its last upload, closes and exits before
// the run accepts the connection. The peer's credentials were taken at
// connect, so the upload is still verified and published.
func TestUnixOutputPublishesUploadFromExitedClient(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	f := startUnixRun(t, func(c *LiveRunConfig) { c.acceptGate = gate })
	for _, name := range []string{liveInitName, "seg00000.m4s", livePlaylistName} {
		var body []byte
		switch name {
		case liveInitName:
			body = testInitSegment()
		case livePlaylistName:
			body = testPlaylist(0)
		default:
			body = testMediaSegment(0)
		}
		if out, err := helperClient(t, os.Args[0], filepath.Join(f.dir, name), body).CombinedOutput(); err != nil {
			t.Fatalf("client for %s: %v: %s", name, err, out)
		}
	}
	// Every client has exited; only now does the run accept. The playlist
	// (which core discards) confirms the segment.
	close(gate)
	for _, name := range []string{liveInitName, "seg00000.m4s"} {
		f.waitPublished(t, name)
	}
	if err := f.run.Err(); err != nil {
		t.Fatalf("run error = %v", err)
	}
}

func TestUnixOutputRefusesTruncatedBoxes(t *testing.T) {
	t.Parallel()
	init := testInitSegment()
	seg := testMediaSegment(0)
	cases := map[string]struct {
		name string
		body []byte
	}{
		"init cut inside a box":      {liveInitName, init[:len(init)-3]},
		"init cut inside a header":   {liveInitName, append(init[:], 0, 0, 0)},
		"init without moov":          {liveInitName, mp4Box("ftyp", []byte("iso6"))},
		"segment cut inside mdat":    {"seg00000.m4s", seg[:len(seg)-1]},
		"segment without mdat":       {"seg00000.m4s", append(mp4Box("styp", nil), mp4Box("moof", nil)...)},
		"segment ending before moof": {"seg00000.m4s", append(mp4Box("mdat", nil), mp4Box("moof", nil)...)},
		"box to end of file":         {"seg00000.m4s", append(mp4Box("moof", nil), 0, 0, 0, 0, 'm', 'd', 'a', 't', 1, 2)},
		"empty segment":              {"seg00000.m4s", nil},
	}
	for label, tc := range cases {
		t.Run(label, func(t *testing.T) {
			t.Parallel()
			f := startUnixRun(t, nil)
			if tc.name != liveInitName {
				f.send(t, liveInitName, init)
			}
			f.send(t, tc.name, tc.body)
			if err := f.waitFailed(t); !errors.Is(err, errUploadFailure) {
				t.Fatalf("run error = %v, want errUploadFailure", err)
			}
			// A playlist that lists the segment does not publish it.
			if conn, err := net.Dial("unix", filepath.Join(f.dir, livePlaylistName)); err == nil {
				_, _ = conn.Write(testPlaylist(0))
				_ = conn.Close()
			}
			f.run.Finish()
			if f.published(tc.name) {
				t.Fatalf("truncated %s was published", tc.name)
			}
			f.run.Revoke()
			if f.staged(t, tc.name) {
				t.Fatalf("truncated %s was left staged", tc.name)
			}
		})
	}
}

func TestUnixOutputRefusesUnterminatedPlaylist(t *testing.T) {
	t.Parallel()
	f := startUnixRun(t, nil)
	f.send(t, liveInitName, testInitSegment())
	f.send(t, "seg00000.m4s", testMediaSegment(0))
	playlist := testPlaylist(0)
	f.send(t, livePlaylistName, playlist[:len(playlist)-1])
	if err := f.waitFailed(t); !errors.Is(err, errUploadFailure) {
		t.Fatalf("run error = %v, want errUploadFailure", err)
	}
	f.run.Finish()
	if f.published(livePlaylistName) || f.published("seg00000.m4s") {
		t.Fatal("an unterminated playlist confirmed or published")
	}
}

// TestUnixOutputConfirmsSegments: a segment is published once the next
// segment's connection arrives or a complete playlist lists it, not before.
func TestUnixOutputConfirmsSegments(t *testing.T) {
	t.Parallel()
	f := startUnixRun(t, nil)
	f.send(t, liveInitName, testInitSegment())
	f.send(t, "seg00000.m4s", testMediaSegment(0))
	waitUntil(t, "seg00000 staged", func() bool { return f.staged(t, "seg00000.m4s") })
	f.waitPublished(t, liveInitName)
	if f.published("seg00000.m4s") {
		t.Fatal("seg00000 was published before anything confirmed it")
	}
	f.send(t, "seg00001.m4s", testMediaSegment(1))
	f.waitPublished(t, "seg00000.m4s")
	waitUntil(t, "seg00001 staged", func() bool { return f.staged(t, "seg00001.m4s") })
	if f.published("seg00001.m4s") {
		t.Fatal("seg00001 was published before anything confirmed it")
	}
	f.send(t, livePlaylistName, testPlaylist(1))
	f.waitPublished(t, "seg00001.m4s")
	f.run.Finish()
	if err := f.run.Err(); err != nil {
		t.Fatalf("run error = %v", err)
	}
}

// TestUnixOutputPublishesSamplelessSegment: past the end of its source
// FFmpeg writes a segment holding only a styp box, and lists it. It is
// whole, so it is published for playback to read as the source end.
func TestUnixOutputPublishesSamplelessSegment(t *testing.T) {
	t.Parallel()
	f := startUnixRun(t, nil)
	f.send(t, liveInitName, testInitSegment())
	f.send(t, "seg00000.m4s", mp4Box("styp", []byte("msdh\x00\x00\x00\x00msdh")))
	f.send(t, livePlaylistName, testPlaylist(0))
	f.waitPublished(t, "seg00000.m4s")
	f.run.Finish()
	if err := f.run.Err(); err != nil {
		t.Fatalf("run error = %v", err)
	}
}

// TestUnixOutputDiscardsUnconfirmedSegmentOnRevoke: the last segment of a
// run that never confirmed it is not published, by Finish or by Revoke, and
// its staged copy is removed.
func TestUnixOutputDiscardsUnconfirmedSegmentOnRevoke(t *testing.T) {
	t.Parallel()
	f := startUnixRun(t, nil)
	f.send(t, liveInitName, testInitSegment())
	f.send(t, "seg00000.m4s", testMediaSegment(0))
	waitUntil(t, "seg00000 staged", func() bool { return f.staged(t, "seg00000.m4s") })
	f.run.Finish()
	if f.published("seg00000.m4s") {
		t.Fatal("Finish published an unconfirmed segment")
	}
	f.run.Revoke()
	if f.published("seg00000.m4s") || f.staged(t, "seg00000.m4s") {
		t.Fatalf("unconfirmed segment kept: %v", sessionFiles(t, f.session.Dir()))
	}
	if _, err := os.Stat(f.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket directory left behind: %v", err)
	}
}

// TestUnixOutputBindsSegmentWindow: segment sockets are bound from the run's
// first segment for unixSegmentWindow segments, and the window moves as
// segments arrive.
func TestUnixOutputBindsSegmentWindow(t *testing.T) {
	t.Parallel()
	const first = 5
	f := startUnixRun(t, func(c *LiveRunConfig) { c.StartSegment = first })
	bound := func(i int) bool {
		_, err := os.Lstat(filepath.Join(f.dir, fmt.Sprintf("seg%05d.m4s", i)))
		return err == nil
	}
	for i := first - 1; i <= first+unixSegmentWindow; i++ {
		if want := i >= first && i < first+unixSegmentWindow; bound(i) != want {
			t.Fatalf("seg%05d bound = %v, want %v", i, !want, want)
		}
	}
	f.send(t, liveInitName, testInitSegment())
	f.send(t, fmt.Sprintf("seg%05d.m4s", first), testMediaSegment(first))
	waitUntil(t, "the window to move", func() bool { return bound(first + unixSegmentWindow) })
	if bound(first + unixSegmentWindow + 1) {
		t.Fatal("the window moved past one segment ahead")
	}
	if _, err := net.Dial("unix", filepath.Join(f.dir, fmt.Sprintf("seg%05d.m4s", first-1))); err == nil {
		t.Fatal("a segment before the run's first was accepted")
	}
	if err := f.run.Err(); err != nil {
		t.Fatalf("run error = %v", err)
	}
}

func TestUnixOutputRefusesOverLimitBody(t *testing.T) {
	t.Parallel()
	f := startUnixRun(t, nil)
	// A well-formed box header that declares more than the limit.
	body := mp4Box("moov", make([]byte, liveInitLimit))
	conn, err := net.Dial("unix", filepath.Join(f.dir, liveInitName))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = conn.Write(body) // the run stops reading at the limit
	_ = conn.Close()
	if err := f.waitFailed(t); !errors.Is(err, errUploadTooLarge) {
		t.Fatalf("run error = %v, want errUploadTooLarge", err)
	}
	f.run.Revoke()
	if f.published(liveInitName) || f.staged(t, liveInitName) {
		t.Fatal("an over-limit upload was kept")
	}
}
