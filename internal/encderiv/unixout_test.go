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
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
	return &unixRunFixture{run: run, session: cfg.Session, dir: dir}
}

// plainUnixRun is startUnixRun on a plaintext session, whose output takes
// the unknown-duration index.m3u8.
func plainUnixRun(t *testing.T) *unixRunFixture {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, testLiveRung), 0o700); err != nil {
		t.Fatal(err)
	}
	session, err := NewPlainLiveSession(dir)
	if err != nil {
		t.Fatal(err)
	}
	return startUnixRun(t, func(c *LiveRunConfig) { c.Session = session })
}

// content reads a published plaintext file, "" when there is none.
func (f *unixRunFixture) content(name string) string {
	b, err := os.ReadFile(filepath.Join(f.session.Dir(), testLiveRung, name)) // #nosec G304 -- test-owned temporary directory
	if err != nil {
		return ""
	}
	return string(b)
}

// indexStaged reports whether an index.m3u8 upload sits staged.
func (f *unixRunFixture) indexStaged(t *testing.T) bool {
	t.Helper()
	for _, file := range sessionFiles(t, f.session.Dir()) {
		if strings.HasPrefix(file, testLiveRung+"/."+liveIndexName+"-") {
			return true
		}
	}
	return false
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

// waitListening waits until the output listens on segment k's socket. The
// socket file appears at bind, a moment before listen, so a dial that only
// waited for the file can be refused; bindThroughLocked advances next once
// the listener is up.
func (f *unixRunFixture) waitListening(t *testing.T, k int) {
	t.Helper()
	o := f.run.ep.out
	waitUntil(t, segmentName(k)+" listening", func() bool {
		o.mu.Lock()
		up := k < o.next
		o.mu.Unlock()
		return up || f.run.Err() != nil
	})
}

// sendRefused uploads to a socket whose peer check refuses the connection.
// The run may close the socket before the body is written, so a write or close
// error is the refusal racing the client, not a test failure (CORE-1577:
// "write: broken pipe" under load); the caller asserts the refusal itself.
func (f *unixRunFixture) sendRefused(t *testing.T, name string, body []byte) {
	t.Helper()
	conn, err := net.Dial("unix", filepath.Join(f.dir, name))
	if err != nil {
		t.Fatalf("dial %s: %v", name, err)
	}
	_, _ = conn.Write(body)
	_ = conn.Close()
}

func (f *unixRunFixture) published(name string) bool {
	if f.session.plaintext {
		_, err := os.Lstat(filepath.Join(f.session.Dir(), testLiveRung, name))
		return err == nil
	}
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
			f.sendRefused(t, liveInitName, testInitSegment())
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

// TestUnixOutputSlowStorageAppliesBackpressure is the CORE-3963 regression:
// FFmpeg finishes each socket write into the kernel buffer and moves on, so
// with slow storage more completed uploads wait than there are upload slots.
// They must wait for a slot, not revoke the run.
func TestUnixOutputSlowStorageAppliesBackpressure(t *testing.T) {
	t.Parallel()
	const segments = liveUploadConcurrency + 2
	storage := make(chan struct{})
	var release sync.Once
	restore := func() { release.Do(func() { close(storage) }) }
	var blocked atomic.Int32
	f := startUnixRun(t, func(c *LiveRunConfig) {
		c.AdmitUpload = func(int64) error {
			select {
			case <-storage:
			default:
				blocked.Add(1)
				<-storage
				blocked.Add(-1)
			}
			return nil
		}
	})
	// Registered after the run's Revoke, so it runs first: a handler held in
	// storage would keep Revoke waiting.
	t.Cleanup(restore)
	f.send(t, liveInitName, testInitSegment())
	for i := range segments {
		f.send(t, fmt.Sprintf("seg%05d.m4s", i), testMediaSegment(i))
	}
	waitUntil(t, "every upload slot held by slow storage", func() bool {
		return blocked.Load() == liveUploadConcurrency
	})
	select {
	case <-f.run.Failed():
		t.Fatalf("slow storage failed the run: %v", f.run.Err())
	case <-time.After(200 * time.Millisecond):
	}
	if n := blocked.Load(); n > liveUploadConcurrency {
		t.Fatalf("%d uploads stored at once, want at most %d", n, liveUploadConcurrency)
	}
	restore()
	f.send(t, livePlaylistName, testPlaylist(segments-1))
	for i := range segments {
		f.waitPublished(t, fmt.Sprintf("seg%05d.m4s", i))
	}
	f.run.Finish()
	if err := f.run.Err(); err != nil {
		t.Fatalf("run error = %v", err)
	}
}

// TestUnixOutputSlotWaitOutlastsIdleWhileStorageProgresses: an upload
// queued behind slow storage can wait longer than the idle timeout, and
// still completes while storage keeps freeing slots (CORE-3963).
func TestUnixOutputSlotWaitOutlastsIdleWhileStorageProgresses(t *testing.T) {
	if testing.Short() {
		t.Skip("waits on real time")
	}
	t.Parallel()
	const (
		idle = time.Second
		// Each upload takes two storage writes and storage grants one
		// write per idle/6, so a slot frees about every idle/3. The last
		// segment waits for the eight uploads ahead of it, over twice the
		// idle timeout.
		segments = 2*liveUploadConcurrency + 3
	)
	permits := make(chan struct{})
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		tick := time.NewTicker(idle / 6)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				select {
				case permits <- struct{}{}:
				case <-stop:
					return
				case <-tick.C:
				}
			}
		}
	}()
	f := startUnixRun(t, func(c *LiveRunConfig) {
		c.IdleTimeout = idle
		c.AdmitUpload = func(int64) error {
			select {
			case <-permits:
			case <-stop:
			}
			return nil
		}
	})
	start := time.Now()
	f.send(t, liveInitName, testInitSegment())
	for i := range segments {
		name := fmt.Sprintf("seg%05d.m4s", i)
		// Sockets are bound a window ahead of the newest admitted segment.
		f.waitListening(t, i)
		f.send(t, name, testMediaSegment(i))
	}
	f.send(t, livePlaylistName, testPlaylist(segments-1))
	for i := range segments {
		name := fmt.Sprintf("seg%05d.m4s", i)
		waitUntil(t, name+" published", func() bool { return f.published(name) || f.run.Err() != nil })
		if err := f.run.Err(); err != nil {
			t.Fatalf("run error = %v", err)
		}
	}
	if elapsed := time.Since(start); elapsed <= 2*idle {
		t.Fatalf("uploads stored in %v, want a queue longer than twice the %v idle timeout", elapsed, idle)
	}
	f.run.Finish()
	if err := f.run.Err(); err != nil {
		t.Fatalf("run error = %v", err)
	}
}

// TestUnixOutputSlotWaitExpiresWhenStorageStalls: storage that frees no
// upload slot for the idle timeout expires the run, as a stalled upload
// does, instead of holding the waiting connections forever (CORE-3963).
func TestUnixOutputSlotWaitExpiresWhenStorageStalls(t *testing.T) {
	t.Parallel()
	const idle = 500 * time.Millisecond
	storage := make(chan struct{})
	var release sync.Once
	restore := func() { release.Do(func() { close(storage) }) }
	var blocked atomic.Int32
	f := startUnixRun(t, func(c *LiveRunConfig) {
		c.IdleTimeout = idle
		c.AdmitUpload = func(int64) error {
			blocked.Add(1)
			defer blocked.Add(-1)
			<-storage
			return nil
		}
	})
	// Registered after the run's Revoke, so it runs first: a handler held in
	// storage would keep Revoke waiting.
	t.Cleanup(restore)
	f.send(t, liveInitName, testInitSegment())
	for i := range liveUploadConcurrency + 2 {
		f.send(t, fmt.Sprintf("seg%05d.m4s", i), testMediaSegment(i))
	}
	select {
	case <-f.run.Failed():
	case <-time.After(30 * time.Second):
		t.Fatal("a stalled slot wait never ended the run")
	}
	if err := f.run.Err(); !errors.Is(err, ErrExpired) {
		t.Fatalf("run error = %v, want ErrExpired", err)
	}
	if n := blocked.Load(); n > liveUploadConcurrency {
		t.Fatalf("%d uploads stored at once, want at most %d", n, liveUploadConcurrency)
	}
	restore()
	waitUntil(t, "stalled uploads released", func() bool { return blocked.Load() == 0 })
}

// stalledStorage is an AdmitUpload that holds every write until restore,
// counting the writes it holds.
type stalledStorage struct {
	gate    chan struct{}
	once    sync.Once
	blocked atomic.Int32
}

func newStalledStorage() *stalledStorage {
	return &stalledStorage{gate: make(chan struct{})}
}

func (s *stalledStorage) admit(int64) error {
	s.blocked.Add(1)
	defer s.blocked.Add(-1)
	<-s.gate
	return nil
}

func (s *stalledStorage) restore() { s.once.Do(func() { close(s.gate) }) }

// fillSlots sends init.mp4 and segments 0..segments-1 behind stalled
// storage and waits until every slot is held and the rest wait for one.
func (f *unixRunFixture) fillSlots(t *testing.T, storage *stalledStorage, segments int) {
	t.Helper()
	f.send(t, liveInitName, testInitSegment())
	for i := range segments {
		f.send(t, fmt.Sprintf("seg%05d.m4s", i), testMediaSegment(i))
	}
	waiters := 1 + segments - liveUploadConcurrency
	waitUntil(t, "every slot held and the rest waiting", func() bool {
		return storage.blocked.Load() == liveUploadConcurrency && goroutinesIn(slotWaitFrame) == waiters
	})
}

const slotWaitFrame = "encderiv.(*unixOutput).acquireSlot("

// goroutinesIn counts the goroutines whose stack holds frame. Tests that
// use it do not run in parallel, so every such goroutine is their run's.
func goroutinesIn(frame string) int {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	count := 0
	for _, g := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(g, frame) {
			count++
		}
	}
	return count
}

// TestUnixOutputSlotWaitEndsAtTokenDeadline: an upload waiting for a slot
// never outlives the token. The deadline expires the run even though the
// idle timeout is far off (CORE-3963).
func TestUnixOutputSlotWaitEndsAtTokenDeadline(t *testing.T) {
	storage := newStalledStorage()
	start := time.Now()
	const ttl = 2 * time.Second
	f := startUnixRun(t, func(c *LiveRunConfig) {
		c.TTL = ttl
		c.IdleTimeout = time.Hour
		c.AdmitUpload = storage.admit
	})
	// Registered after the run's Revoke, so it runs first: a handler held in
	// storage would keep Revoke waiting.
	t.Cleanup(storage.restore)
	f.fillSlots(t, storage, liveUploadConcurrency+1)
	select {
	case <-f.run.Failed():
	case <-time.After(30 * time.Second):
		t.Fatal("a slot wait outlived the token deadline")
	}
	if elapsed := time.Since(start); elapsed < ttl {
		t.Fatalf("run failed after %v, before the %v deadline", elapsed, ttl)
	}
	if err := f.run.Err(); !errors.Is(err, ErrExpired) {
		t.Fatalf("run error = %v, want ErrExpired", err)
	}
	waitUntil(t, "slot waiters gone", func() bool { return goroutinesIn(slotWaitFrame) == 0 })
}

// TestUnixOutputAbortReleasesSlotWaiters: aborting the run ends every slot
// wait at once, even while storage still holds the slots, and the handlers
// all exit once storage lets go: no goroutine leaks and Revoke does not
// deadlock on a waiter (CORE-3963).
func TestUnixOutputAbortReleasesSlotWaiters(t *testing.T) {
	storage := newStalledStorage()
	f := startUnixRun(t, func(c *LiveRunConfig) { c.AdmitUpload = storage.admit })
	t.Cleanup(storage.restore)
	f.fillSlots(t, storage, liveUploadConcurrency+2)
	f.run.Abort()
	waitUntil(t, "slot waiters released by Abort", func() bool { return goroutinesIn(slotWaitFrame) == 0 })
	if n := storage.blocked.Load(); n != liveUploadConcurrency {
		t.Fatalf("%d writes held in storage after Abort, want %d", n, liveUploadConcurrency)
	}
	storage.restore()
	revoked := make(chan struct{})
	go func() {
		f.run.Revoke()
		close(revoked)
	}()
	select {
	case <-revoked:
	case <-time.After(10 * time.Second):
		t.Fatal("Revoke deadlocked after Abort")
	}
	// serve signals loops.Done in a deferred call, so Revoke's Wait can return
	// while a serve goroutine is still unwinding: wait for the frames to go
	// rather than counting once. A goroutine that never exits still fails.
	waitUntil(t, "unixOutput goroutines to exit after Revoke", func() bool {
		return goroutinesIn("encderiv.(*unixOutput).") == 0
	})
	if err := f.run.Err(); errors.Is(err, errUploadConcurrency) {
		t.Fatalf("run error = %v", err)
	}
}

// TestUnixOutputSlotsUnderChurn runs many uploads through the slots with
// slow storage: never more than the limit store at once, every segment is
// published, and the run finishes cleanly (CORE-3963).
func TestUnixOutputSlotsUnderChurn(t *testing.T) {
	t.Parallel()
	const segments = 3 * unixSegmentWindow
	var active, peak atomic.Int32
	f := startUnixRun(t, func(c *LiveRunConfig) {
		c.AdmitUpload = func(int64) error {
			n := active.Add(1)
			defer active.Add(-1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(2 * time.Millisecond)
			return nil
		}
	})
	f.send(t, liveInitName, testInitSegment())
	for i := range segments {
		name := fmt.Sprintf("seg%05d.m4s", i)
		// Sockets are bound a window ahead of the newest admitted segment.
		f.waitListening(t, i)
		if err := f.run.Err(); err != nil {
			t.Fatalf("run error = %v", err)
		}
		f.send(t, name, testMediaSegment(i))
	}
	f.send(t, livePlaylistName, testPlaylist(segments-1))
	for i := range segments {
		f.waitPublished(t, fmt.Sprintf("seg%05d.m4s", i))
	}
	f.run.Finish()
	if err := f.run.Err(); err != nil {
		t.Fatalf("run error = %v", err)
	}
	if p := peak.Load(); p > liveUploadConcurrency {
		t.Fatalf("%d uploads stored at once, want at most %d", p, liveUploadConcurrency)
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

// TestUnixOutputPublishesPlaylistOnNextSegment: a playlist is held until the
// encoder moves on to a segment it does not list, which shows it finished
// writing the playlist.
func TestUnixOutputPublishesPlaylistOnNextSegment(t *testing.T) {
	t.Parallel()
	f := plainUnixRun(t)
	f.send(t, liveInitName, testInitSegment())
	f.send(t, "seg00000.m4s", testMediaSegment(0))
	f.send(t, liveIndexName, testPlaylist(0))
	waitUntil(t, "index.m3u8 staged", func() bool { return f.indexStaged(t) })
	f.waitPublished(t, "seg00000.m4s")
	if f.published(liveIndexName) {
		t.Fatal("index.m3u8 was published before the encoder moved on")
	}
	f.send(t, "seg00001.m4s", testMediaSegment(1))
	f.waitPublished(t, liveIndexName)
	if got := f.content(liveIndexName); got != string(testPlaylist(0)) {
		t.Fatalf("index.m3u8 = %q", got)
	}
	if err := f.run.Err(); err != nil {
		t.Fatalf("run error = %v", err)
	}
}

// TestUnixOutputDiscardsCutPlaylistAtFinish: an encoder killed while writing
// its playlist can leave one cut on a line boundary. Cut mid-entry it is
// discarded at once; cut between entries it has no #EXT-X-ENDLIST at
// Finish, so it is discarded then. Either way the last good playlist stays.
func TestUnixOutputDiscardsCutPlaylistAtFinish(t *testing.T) {
	t.Parallel()
	full := testPlaylist(1)
	for name, cut := range map[string][]byte{
		"mid-entry":     full[:len(full)-len("seg00001.m4s\n")], // ends "#EXTINF:4.0,\n"
		"between-entry": full,                                   // lists seg00001 but no ENDLIST
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := plainUnixRun(t)
			f.send(t, liveInitName, testInitSegment())
			f.send(t, "seg00000.m4s", testMediaSegment(0))
			f.send(t, liveIndexName, testPlaylist(0))
			f.send(t, "seg00001.m4s", testMediaSegment(1))
			f.waitPublished(t, liveIndexName)
			f.send(t, liveIndexName, cut)
			f.run.Finish()
			if got := f.content(liveIndexName); got != string(testPlaylist(0)) {
				t.Fatalf("index.m3u8 = %q, want the last confirmed playlist", got)
			}
			// Only the between-entry cut lists, and so confirms, seg00001.
			if got, want := f.published("seg00001.m4s"), name == "between-entry"; got != want {
				t.Fatalf("seg00001 published = %v, want %v", got, want)
			}
			if err := f.run.Err(); err != nil {
				t.Fatalf("run error = %v", err)
			}
			f.run.Revoke()
			if f.indexStaged(t) {
				t.Fatalf("cut playlist left staged: %v", sessionFiles(t, f.session.Dir()))
			}
		})
	}
}

// TestUnixOutputPublishesEndlistPlaylistAtFinish: FFmpeg's last playlist
// ends with #EXT-X-ENDLIST, so Finish publishes it, and the segment it
// lists, with nothing after them.
func TestUnixOutputPublishesEndlistPlaylistAtFinish(t *testing.T) {
	t.Parallel()
	f := plainUnixRun(t)
	f.send(t, liveInitName, testInitSegment())
	f.send(t, "seg00000.m4s", testMediaSegment(0))
	final := string(testPlaylist(0)) + "#EXT-X-ENDLIST\n"
	f.send(t, liveIndexName, []byte(final))
	f.run.Finish()
	if got := f.content(liveIndexName); got != final {
		t.Fatalf("index.m3u8 = %q, want the final playlist", got)
	}
	if !f.published("seg00000.m4s") {
		t.Fatal("the final playlist's segment was not published")
	}
	if err := f.run.Err(); err != nil {
		t.Fatalf("run error = %v", err)
	}
}

// TestUnixOutputPlaylistWaitsForListedSegments: a confirmed playlist is not
// published while a segment it lists is still being received, and never if
// that segment fails.
func TestUnixOutputPlaylistWaitsForListedSegments(t *testing.T) {
	t.Parallel()
	for _, completes := range []bool{true, false} {
		t.Run(fmt.Sprintf("segment completes %v", completes), func(t *testing.T) {
			t.Parallel()
			f := plainUnixRun(t)
			f.send(t, liveInitName, testInitSegment())
			seg := testMediaSegment(0)
			conn, err := net.Dial("unix", filepath.Join(f.dir, "seg00000.m4s"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			if _, err := conn.Write(seg[:len(seg)/2]); err != nil {
				t.Fatal(err)
			}
			f.send(t, liveIndexName, testPlaylist(0))
			waitUntil(t, "index.m3u8 staged", func() bool { return f.indexStaged(t) })
			// seg00001 confirms the playlist, which lists seg00000.
			f.send(t, "seg00001.m4s", testMediaSegment(1))
			waitUntil(t, "seg00001 staged", func() bool { return f.staged(t, "seg00001.m4s") })
			if f.published(liveIndexName) {
				t.Fatal("index.m3u8 was published before the segment it lists")
			}
			if completes {
				if _, err := conn.Write(seg[len(seg)/2:]); err != nil {
					t.Fatal(err)
				}
				_ = conn.Close()
				f.waitPublished(t, liveIndexName)
				if !f.published("seg00000.m4s") {
					t.Fatal("index.m3u8 was published without seg00000")
				}
				if err := f.run.Err(); err != nil {
					t.Fatalf("run error = %v", err)
				}
				return
			}
			_ = conn.Close()
			if err := f.waitFailed(t); !errors.Is(err, errUploadFailure) {
				t.Fatalf("run error = %v, want errUploadFailure", err)
			}
			f.run.Finish()
			if f.published(liveIndexName) || f.published("seg00000.m4s") {
				t.Fatal("a playlist listing a failed segment was published")
			}
			f.run.Revoke()
			if f.indexStaged(t) {
				t.Fatalf("playlist left staged: %v", sessionFiles(t, f.session.Dir()))
			}
		})
	}
}

// TestUnixOutputKeepsPassedOverSocketWithPendingConnection: when the window
// moves past a segment whose connection is still waiting to be accepted,
// that socket is not closed under it; the segment is received and
// published.
func TestUnixOutputKeepsPassedOverSocketWithPendingConnection(t *testing.T) {
	t.Parallel()
	gate := make(chan struct{})
	f := startUnixRun(t, func(c *LiveRunConfig) { c.acceptGate = gate })
	f.send(t, liveInitName, testInitSegment())
	f.send(t, "seg00000.m4s", testMediaSegment(0))
	// Segment unixSegmentWindow arrives while seg00000 still waits.
	f.run.ep.out.arrive(unixSegmentWindow)
	close(gate)
	f.waitPublished(t, "seg00000.m4s")
	if err := f.run.Err(); err != nil {
		t.Fatalf("run error = %v", err)
	}
}

// TestUnixOutputFailsOnListedSegmentMissingAtFinish: a segment a playlist
// listed that was never received fails the run instead of going missing
// silently.
func TestUnixOutputFailsOnListedSegmentMissingAtFinish(t *testing.T) {
	t.Parallel()
	f := startUnixRun(t, nil)
	f.send(t, liveInitName, testInitSegment())
	f.send(t, livePlaylistName, testPlaylist(0))
	f.run.Finish()
	if err := f.run.Err(); !errors.Is(err, errUploadFailure) {
		t.Fatalf("run error = %v, want errUploadFailure", err)
	}
}

// TestLiveRunNoSourceStartsNoHTTPServer: a run whose encoder reads its own
// input starts no loopback server when its output is the Unix sockets.
func TestLiveRunNoSourceStartsNoHTTPServer(t *testing.T) {
	t.Parallel()
	f := startUnixRun(t, func(c *LiveRunConfig) { c.Open, c.Size, c.NoSource = nil, 0, true })
	if f.run.SourceURL() != "" || f.run.Port() != 0 || f.run.ep.srv != nil {
		t.Fatalf("source %q port %d: an HTTP server was started", f.run.SourceURL(), f.run.Port())
	}
	f.send(t, liveInitName, testInitSegment())
	f.send(t, "seg00000.m4s", testMediaSegment(0))
	f.send(t, livePlaylistName, append(testPlaylist(0), "#EXT-X-ENDLIST\n"...))
	f.run.Finish()
	if !f.published("seg00000.m4s") {
		t.Fatal("seg00000 was not published")
	}
	if err := f.run.Err(); err != nil {
		t.Fatalf("run error = %v", err)
	}
}

// TestLiveRunNoSourceRefusesSourceOverHTTP: with the HTTP output a NoSource
// run still serves uploads, and a source request fails the run.
func TestLiveRunNoSourceRefusesSourceOverHTTP(t *testing.T) {
	t.Parallel()
	run, err := StartLiveRun(LiveRunConfig{
		Session:    newTestLiveSession(t),
		Rung:       testLiveRung,
		NoSource:   true,
		peer:       acceptPeer,
		httpOutput: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(run.Revoke)
	resp, err := testClient().Get(run.SourceURL())
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent {
		t.Fatalf("source status = %d", resp.StatusCode)
	}
	select {
	case <-run.Failed():
	case <-time.After(10 * time.Second):
		t.Fatal("a source request on a NoSource run did not fail it")
	}
}

// pairUnixRun is startUnixRun with a second rung, testPairRung, uploaded by
// the same encoder (CORE-0025).
const testPairRung = "q"

func pairUnixRun(t *testing.T) (*unixRunFixture, *unixRunFixture) {
	t.Helper()
	f := startUnixRun(t, func(c *LiveRunConfig) {
		if err := os.Mkdir(filepath.Join(c.Session.Dir(), testPairRung), 0o700); err != nil {
			t.Fatal(err)
		}
		c.PairRung = testPairRung
	})
	pairDir, ok := strings.CutPrefix(f.run.PairOutputURL(), "unix:")
	if !ok {
		t.Fatalf("pair output = %q, want a unix: directory", f.run.PairOutputURL())
	}
	return f, &unixRunFixture{run: f.run, session: f.session, dir: pairDir}
}

func (f *unixRunFixture) publishedIn(rung, name string) bool {
	lf, err := f.session.Open(rung + "/" + name)
	if err != nil {
		return false
	}
	_ = lf.Close()
	return true
}

func TestLiveRunPairUploadsBothRungsFromNestedSockets(t *testing.T) {
	t.Parallel()
	f, p := pairUnixRun(t)
	if filepath.Dir(p.dir) != f.dir {
		t.Fatalf("pair socket dir %q is not directly inside %q", p.dir, f.dir)
	}
	for _, out := range []*unixRunFixture{f, p} {
		out.send(t, liveInitName, testInitSegment())
		out.send(t, "seg00000.m4s", testMediaSegment(0))
		out.send(t, "seg00001.m4s", testMediaSegment(1))
		out.send(t, livePlaylistName, testPlaylist(1))
	}
	for _, rung := range []string{testLiveRung, testPairRung} {
		for _, name := range []string{liveInitName, "seg00000.m4s", "seg00001.m4s"} {
			waitUntil(t, rung+"/"+name+" published", func() bool { return f.publishedIn(rung, name) })
		}
	}
	f.run.Finish()
	if err := f.run.Err(); err != nil {
		t.Fatalf("run error = %v", err)
	}
	if _, err := os.Lstat(f.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket dir left after Finish: %v", err)
	}
}

func TestLiveRunPairUploadFailureFailsRunAndNamesPair(t *testing.T) {
	t.Parallel()
	f, p := pairUnixRun(t)
	f.send(t, liveInitName, testInitSegment())
	p.send(t, liveInitName, testInitSegment())
	seg := testMediaSegment(0)
	p.send(t, "seg00000.m4s", seg[:len(seg)-1])
	if err := f.waitFailed(t); !errors.Is(err, errUploadFailure) {
		t.Fatalf("run error = %v, want errUploadFailure", err)
	}
	if err := f.run.PairErr(); !errors.Is(err, errUploadFailure) {
		t.Fatalf("pair error = %v, want errUploadFailure", err)
	}
	f.run.Revoke()
	if _, err := os.Lstat(f.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket dir left after Revoke: %v", err)
	}
}

func TestLiveRunPrimaryFailureLeavesPairErrNil(t *testing.T) {
	t.Parallel()
	f, _ := pairUnixRun(t)
	init := testInitSegment()
	f.send(t, liveInitName, init[:len(init)-3])
	if err := f.waitFailed(t); !errors.Is(err, errUploadFailure) {
		t.Fatalf("run error = %v, want errUploadFailure", err)
	}
	if err := f.run.PairErr(); err != nil {
		t.Fatalf("pair error = %v, want nil", err)
	}
}

func TestLiveRunPairNeedsUnixOutput(t *testing.T) {
	t.Parallel()
	session := newTestLiveSession(t)
	_, err := StartLiveRun(LiveRunConfig{
		Session: session, Rung: testLiveRung, PairRung: testPairRung, NoSource: true,
		peer: acceptPeer, httpOutput: true,
	})
	if !errors.Is(err, ErrLivePairUnsupported) {
		t.Fatalf("StartLiveRun over HTTP with a pair = %v, want ErrLivePairUnsupported", err)
	}
	if _, err := StartLiveRun(LiveRunConfig{Session: session, Rung: testLiveRung, PairRung: testLiveRung, NoSource: true}); err == nil {
		t.Fatal("a pair equal to the rung was accepted")
	}
}

// TestLiveRunSuspendHoldsBothRungs: one encoder uploads both rungs of a
// pair, so stopping it must hold both endpoints' idle timeouts (CORE-0022).
func TestLiveRunSuspendHoldsBothRungs(t *testing.T) {
	t.Parallel()
	f, _ := pairUnixRun(t)
	f.run.Suspend()
	for _, ep := range f.run.endpoints() {
		if held, _ := ep.holdState(); !held {
			t.Fatalf("endpoint %p not held after Suspend", ep)
		}
	}
	f.run.Continue()
	for _, ep := range f.run.endpoints() {
		if held, holds := ep.holdState(); held || holds != 2 {
			t.Fatalf("endpoint %p held=%v holds=%d after Continue, want released after 2 changes", ep, held, holds)
		}
	}
}
