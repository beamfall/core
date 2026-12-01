package offlinepack

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/encderiv"
	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/libencrypt"
	"github.com/beamfall/core/internal/store"
)

// These tests pin CORE-1742's second half (ADR-0235): High, Medium and Low
// packs build in an Encrypted Library, the transcode reads its source from the
// token-gated loopback endpoint and its output never reaches disk as plaintext,
// and a Seal or a lost grant ends the build with nothing staged.

// lockedDecryptSource serves plaintext bodies by path; the loopback endpoint
// opens it from its own goroutines. lengths holds each body's playback length
// by digest, as a duration probe would measure it.
type lockedDecryptSource struct {
	mu      sync.Mutex
	bodies  map[string][]byte
	lengths map[string]time.Duration
	opens   int
}

// serve makes body the plaintext at path. A positive length is what the
// fixture's duration probe reports for those bytes; otherwise it reports none.
func (s *lockedDecryptSource) serve(path string, body []byte, length time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bodies[path] = body
	if length > 0 {
		s.lengths[digestOf(body)] = length
	}
}

type bytesReadSeekCloser struct{ *bytes.Reader }

func (bytesReadSeekCloser) Close() error { return nil }

func (s *lockedDecryptSource) OpenDecryptReader(_ context.Context, _ string, path string, _, _ string) (io.ReadSeekCloser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	body, ok := s.bodies[path]
	if !ok {
		return nil, errors.New("unknown decrypt path")
	}
	s.opens++
	return bytesReadSeekCloser{bytes.NewReader(body)}, nil
}

func (s *lockedDecryptSource) openCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.opens
}

// profileStore rewrites the requesting Profile as an administrator's change
// would land mid-build.
type profileStore struct {
	Store
	mu         sync.Mutex
	edit       func(*store.Profile) error
	onProgress func()
	onVisible  func([]store.MediaID, map[store.MediaID]store.Media)
}

func (s *profileStore) VisibleMediaBatch(ctx context.Context, ids []store.MediaID, filter store.LibraryFilter) (map[store.MediaID]store.Media, error) {
	visible, err := s.Store.VisibleMediaBatch(ctx, ids, filter)
	if err == nil && s.onVisible != nil {
		s.onVisible(ids, visible)
	}
	return visible, err
}

func (s *profileStore) Profile(ctx context.Context, id store.ProfileID) (store.Profile, error) {
	profile, err := s.Store.Profile(ctx, id)
	if err != nil {
		return profile, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.edit != nil {
		err = s.edit(&profile)
	}
	return profile, err
}

func (s *profileStore) setEdit(edit func(*store.Profile) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.edit = edit
}

// SetOfflinePackBuildProgress runs onProgress before recording, so a test can
// land a change between the build's phases.
func (s *profileStore) SetOfflinePackBuildProgress(ctx context.Context, id store.OfflinePackID, progress float64, now time.Time) error {
	s.mu.Lock()
	hook := s.onProgress
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	return s.Store.SetOfflinePackBuildProgress(ctx, id, progress, now)
}

// A minimal fragmented MP4 shaped like FFmpeg's
// frag_keyframe+empty_moov+default_base_moof output: ftyp, an empty moov with
// one video trak and its trex, then moof/mdat pairs.

func fmp4Box(typ string, parts ...[]byte) []byte {
	out := make([]byte, 8)
	copy(out[4:], typ)
	for _, part := range parts {
		out = append(out, part...)
	}
	binary.BigEndian.PutUint32(out, uint32(len(out))) //nolint:gosec // test boxes are small
	return out
}

func fmp4FullBox(typ string, version byte, flags uint32, parts ...[]byte) []byte {
	head := binary.BigEndian.AppendUint32(nil, uint32(version)<<24|flags&0xffffff)
	return fmp4Box(typ, append([][]byte{head}, parts...)...)
}

func be32(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }

const (
	fmp4Timescale  = 12288
	fmp4FrameCount = 24
	// fmp4Seconds is the length of the fixture's source body, which the
	// output must cover.
	fmp4Seconds = 120
)

func fragmentedMP4(payload []byte, fragments int) []byte {
	return fragmentedMP4Seconds(payload, fragments, fmp4Seconds)
}

// fragmentedMP4Seconds is fragmentedMP4 running seconds long.
func fragmentedMP4Seconds(payload []byte, fragments, seconds int) []byte {
	frameDuration := seconds * fmp4Timescale / (fragments * fmp4FrameCount)
	trak := fmp4Box("trak",
		fmp4FullBox("tkhd", 0, 3, be32(0), be32(0), be32(1), make([]byte, 68)),
		fmp4Box("mdia",
			fmp4FullBox("mdhd", 0, 0, be32(0), be32(0), be32(fmp4Timescale), be32(0), make([]byte, 4)),
			fmp4FullBox("hdlr", 0, 0, be32(0), []byte("vide"), make([]byte, 13))))
	trex := fmp4FullBox("trex", 0, 0, be32(1), be32(1), be32(0), be32(0), be32(0x01010000))
	out := fmp4Box("ftyp", []byte("iso5"), be32(512), []byte("iso5iso6mp41"))
	out = append(out, fmp4Box("moov", fmp4FullBox("mvhd", 0, 0, make([]byte, 96)), trak, fmp4Box("mvex", trex))...)
	chunk := (len(payload) + fragments - 1) / fragments
	for i := range fragments {
		durations := make([]byte, 0, 4*fmp4FrameCount)
		for range fmp4FrameCount {
			durations = append(durations, be32(uint32(frameDuration))...) //nolint:gosec // small test counts
		}
		traf := fmp4Box("traf",
			fmp4FullBox("tfhd", 0, 0x020000, be32(1)),
			fmp4FullBox("tfdt", 1, 0, binary.BigEndian.AppendUint64(nil, uint64(i*fmp4FrameCount*frameDuration))), //nolint:gosec // small test counts
			fmp4FullBox("trun", 0, 0x001|0x004|0x100, be32(fmp4FrameCount), be32(0), be32(0x02000000), durations))
		out = append(out, fmp4Box("moof", fmp4FullBox("mfhd", 0, 0, be32(uint32(i+1))), traf)...) //nolint:gosec // small test counts
		out = append(out, fmp4Box("mdat", payload[min(i*chunk, len(payload)):min((i+1)*chunk, len(payload))])...)
	}
	return out
}

// firstFragments cuts a fragmented MP4 before its (n+1)th moof, leaving a
// well-formed stream that runs short.
func firstFragments(t *testing.T, b []byte, n int) []byte {
	t.Helper()
	moofs := 0
	for off := 0; off+8 <= len(b); off += int(binary.BigEndian.Uint32(b[off:])) {
		if string(b[off+4:off+8]) != "moof" {
			continue
		}
		if moofs == n {
			return b[:off]
		}
		moofs++
	}
	t.Fatalf("stream has %d fragments, want more than %d", moofs, n)
	return nil
}

// topLevelBoxTypes lists b's top-level box types and the sidx's offset.
func topLevelBoxTypes(t *testing.T, b []byte) (types []string, sidxAt, sidxSize int) {
	t.Helper()
	sidxAt = -1
	for off := 0; off < len(b); {
		if len(b)-off < 8 {
			t.Fatalf("trailing %d bytes after the last box", len(b)-off)
		}
		size := int(binary.BigEndian.Uint32(b[off:]))
		if size < 8 || off+size > len(b) {
			t.Fatalf("box at %d has size %d", off, size)
		}
		typ := string(b[off+4 : off+8])
		if typ == "sidx" {
			sidxAt, sidxSize = off, size
		}
		types = append(types, typ)
		off += size
	}
	return types, sidxAt, sidxSize
}

// plaintextSource is a distinctive Media body and the windows of it that must
// never be found on disk.
func plaintextSource() (body []byte, needles [][]byte) {
	var b bytes.Buffer
	for i := 0; b.Len() < 200_000; i++ {
		fmt.Fprintf(&b, "encrypted-library plaintext frame %06d|", i)
	}
	body = b.Bytes()
	for off := 0; off+64 <= len(body); off += len(body) / 16 {
		needles = append(needles, body[off:off+64])
	}
	return body, needles
}

// scanDisk reports files under dirs that hold any needle, and stage files.
func scanDisk(t *testing.T, needles [][]byte, dirs ...string) (leaks, stages []string) {
	t.Helper()
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if d.IsDir() {
				return nil
			}
			if strings.HasSuffix(path, encderiv.StageSuffix) {
				stages = append(stages, path)
			}
			body, err := os.ReadFile(path) //nolint:gosec // test-owned directories
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			for _, needle := range needles {
				if bytes.Contains(body, needle) {
					leaks = append(leaks, path)
					break
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return leaks, stages
}

// fetchSource reads the encrypted-derivative endpoint the way FFmpeg does,
// from a child process: the endpoint serves only processes the server could
// have spawned (on macOS, its descendants), not the test process itself.
func fetchSource(ctx context.Context, url string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$") // #nosec G204 G702 -- the test binary itself.
	cmd.Env = append(os.Environ(), sourceReaderEnv+"="+url)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("source read: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// sourceReaderEnv makes the test binary a source reader: it fetches the URL
// and writes the body to stdout.
const sourceReaderEnv = "OFFLINEPACK_TEST_SOURCE_READER_URL"

func TestMain(m *testing.M) {
	if url := os.Getenv(sourceReaderEnv); url != "" {
		os.Exit(readSourceAsHelper(url))
	}
	os.Exit(m.Run())
}

func readSourceAsHelper(url string) int {
	client := &http.Client{Transport: &http.Transport{Proxy: nil}}
	resp, err := client.Get(url) // #nosec G107 G704 -- url is the parent test's loopback endpoint.
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "source status %d\n", resp.StatusCode)
		return 3
	}
	if _, err := io.Copy(os.Stdout, resp.Body); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 4
	}
	return 0
}

type encryptedVideoFixture struct {
	svc       *Service
	st        *store.Store
	auth      *auth.Service
	scope     auth.Scope
	profiles  *profileStore
	source    *lockedDecryptSource
	sealed    atomic.Bool
	body      []byte
	needles   [][]byte
	tmpDir    string
	device    *ecdh.PrivateKey
	fileCalls *fakeTranscoder
}

func newEncryptedVideoFixture(t *testing.T) *encryptedVideoFixture {
	t.Helper()
	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)
	svc, authService, st, _ := newFixture(t)
	setFixtureClass(t, st, "media-alpha", store.MediaClassVideo)
	scope := scopeFor(t, authService, "session-default")
	files := fixtureMediaFiles(t, st, scope, "media-alpha")
	body, needles := plaintextSource()
	device, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fx := &encryptedVideoFixture{
		svc: svc, st: st, auth: authService, scope: scope, body: body, needles: needles, tmpDir: tmpDir, device: device,
		source:    &lockedDecryptSource{bodies: map[string][]byte{}, lengths: map[string]time.Duration{}},
		fileCalls: &fakeTranscoder{out: map[string][]byte{}},
	}
	fx.source.serve(files[0].Path, body, fmp4Seconds*time.Second)
	fx.profiles = &profileStore{Store: svc.store}
	svc.store = fx.profiles
	svc.SetEncryptedContent(fx.source, func(store.LibraryID) bool { return true }, func(store.LibraryID, string) (string, string, error) {
		return "media-file", "object-1", nil
	})
	svc.SetSealed(func(store.LibraryID) bool { return fx.sealed.Load() })
	svc.SetTranscoder(fx.fileCalls.transcode)
	svc.SetPipeDurationProbe(fx.probe)
	svc.pipePoll = time.Millisecond
	return fx
}

// probe is the fixture's duration probe. Like ffprobe it reads the source
// through the job's endpoint, and it reports the length served for those
// bytes, failing for bytes with none.
func (fx *encryptedVideoFixture) probe(ctx context.Context, in encderiv.Input) (time.Duration, error) {
	src, err := fetchSource(ctx, in.URL)
	if err != nil {
		return 0, err
	}
	fx.source.mu.Lock()
	defer fx.source.mu.Unlock()
	length, ok := fx.source.lengths[digestOf(src)]
	if !ok {
		return 0, errors.New("ffprobe: duration N/A")
	}
	return length, nil
}

func (fx *encryptedVideoFixture) request(quality string) BuildPackRequest {
	return BuildPackRequest{
		TargetKind: TargetKindMedia, TargetRef: "media-alpha", Quality: quality,
		DevicePublicKey: fx.device.PublicKey().Bytes(), DeviceAttestation: []byte("attested"),
	}
}

func (fx *encryptedVideoFixture) build(quality string) (store.OfflinePack, error) {
	return fx.svc.BuildPack(context.Background(), fx.scope, fx.request(quality))
}

// assertNothingLeft checks a failed build left no pack, no staging and no
// plaintext, and never fell back to the file transcoder.
func (fx *encryptedVideoFixture) assertNothingLeft(t *testing.T) {
	t.Helper()
	if entries := packRootEntries(t, fx.svc); len(entries) != 0 {
		t.Fatalf("pack root holds %v after a failed build", entries)
	}
	if leaks, stages := scanDisk(t, fx.needles, fx.svc.packRoot, fx.tmpDir); len(leaks) != 0 || len(stages) != 0 {
		t.Fatalf("plaintext in %v, staging %v after a failed build", leaks, stages)
	}
	packs, err := fx.st.OfflinePacksForProfile(context.Background(), fx.scope.ProfileID)
	if err != nil || len(packs) != 0 {
		t.Fatalf("packs = %+v, %v; want none", packs, err)
	}
	if len(fx.fileCalls.calls) != 0 {
		t.Fatalf("file transcoder ran %v for an Encrypted Library", fx.fileCalls.calls)
	}
}

// decryptItem unwraps the pack's CEK with the test device key and decrypts
// item 0 against its manifest entry.
func (fx *encryptedVideoFixture) decryptItem(t *testing.T, pack store.OfflinePack) []byte {
	t.Helper()
	claims := mustManifestClaims(t, fx.svc, pack.Manifest)
	envelope, err := base64.RawURLEncoding.DecodeString(claims.Wrap.Envelope)
	if err != nil {
		t.Fatal(err)
	}
	aad, err := BuildWrapAAD(WrapAADFields{
		Issuer: claims.Iss, PackID: claims.PackID, ProfileID: claims.ProfileID,
		DeviceEnrollmentID: claims.DeviceEnrollmentID, DeviceKeyThumbprint: claims.DeviceKeyThumbprint,
		ManifestSHA256: claims.ManifestSHA256, ManifestRevision: "1",
	})
	if err != nil {
		t.Fatal(err)
	}
	cek, err := UnwrapCEK(fx.device, envelope, aad, claims.Wrap.DeviceKID, claims.Wrap.EnvelopeSHA256)
	if err != nil {
		t.Fatalf("UnwrapCEK: %v", err)
	}
	manifestDigest, err := base64.RawURLEncoding.DecodeString(claims.ManifestSHA256)
	if err != nil {
		t.Fatal(err)
	}
	items, err := fx.st.OfflinePackItems(context.Background(), pack.ID)
	if err != nil || len(items) != 1 || len(claims.Items) != 1 {
		t.Fatalf("items = %d / manifest %d, %v; want 1", len(items), len(claims.Items), err)
	}
	itemDigest, err := base64.RawURLEncoding.DecodeString(claims.Items[0].SHA256)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.ReadFile(items[0].CiphertextPath)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := DecryptPackItem(cek, manifestDigest, 0, claims.Items[0].Size, itemDigest, file)
	if err != nil {
		t.Fatalf("DecryptPackItem: %v", err)
	}
	if items[0].PlaintextSize != int64(len(plain)) || items[0].SHA256 != claims.Items[0].SHA256 || items[0].SHA256 != digestOf(plain) {
		t.Fatalf("store item %d/%s, manifest %s; want the sealed layout's size and digest", items[0].PlaintextSize, items[0].SHA256, claims.Items[0].SHA256)
	}
	return plain
}

func TestBuildTranscodesEncryptedLibraryVideoInsideTheProtectedPlane(t *testing.T) {
	for _, quality := range []string{QualityHigh, QualityMedium, QualityLow} {
		t.Run(quality, func(t *testing.T) {
			fx := newEncryptedVideoFixture(t)
			var (
				mu                  sync.Mutex
				stream              []byte
				gotQuality          string
				midLeaks, midStages []string
				stageMode           fs.FileMode
			)
			fx.svc.SetPipeTranscoder(func(ctx context.Context, in encderiv.Input, stdout io.Writer, quality string, _ []store.MediaFileStream) error {
				src, err := fetchSource(ctx, in.URL)
				if err != nil {
					return err
				}
				if !bytes.Equal(src, fx.body) {
					return errors.New("endpoint served other bytes than the decrypted source")
				}
				out := fragmentedMP4(src, 4)
				half := len(out) / 2
				if _, err := stdout.Write(out[:half]); err != nil {
					return err
				}
				leaks, stages := scanDisk(t, fx.needles, fx.svc.packRoot, fx.tmpDir)
				var mode fs.FileMode
				if len(stages) == 1 {
					if info, err := os.Stat(stages[0]); err == nil {
						mode = info.Mode().Perm()
					}
				}
				mu.Lock()
				stream, gotQuality, midLeaks, midStages, stageMode = out, quality, leaks, stages, mode
				mu.Unlock()
				_, err = stdout.Write(out[half:])
				return err
			})
			pack, err := fx.build(quality)
			if err != nil {
				t.Fatalf("BuildPack: %v", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if gotQuality != quality {
				t.Fatalf("pipe transcoder quality = %q, want %q", gotQuality, quality)
			}
			if len(midLeaks) != 0 {
				t.Fatalf("plaintext on disk mid-transcode in %v", midLeaks)
			}
			if len(midStages) != 1 || stageMode != 0o600 {
				t.Fatalf("mid-transcode staging = %v mode %o, want one 0600 stage file", midStages, stageMode)
			}
			if fx.source.openCount() < 3 {
				t.Fatalf("decrypt opens = %d, want the size check and the duration probe's and transcode's endpoint reads", fx.source.openCount())
			}
			if len(fx.fileCalls.calls) != 0 {
				t.Fatalf("file transcoder ran %v for an Encrypted Library", fx.fileCalls.calls)
			}
			if leaks, stages := scanDisk(t, fx.needles, fx.svc.packRoot, fx.tmpDir); len(leaks) != 0 || len(stages) != 0 {
				t.Fatalf("after the build: plaintext in %v, staging %v", leaks, stages)
			}

			final := fx.decryptItem(t, pack)
			types, sidxAt, sidxSize := topLevelBoxTypes(t, final)
			want := []string{"ftyp", "moov", "sidx", "moof", "mdat", "moof", "mdat", "moof", "mdat", "moof", "mdat"}
			if strings.Join(types, ",") != strings.Join(want, ",") {
				t.Fatalf("sealed item boxes = %v, want %v", types, want)
			}
			withoutIndex := append(bytes.Clone(final[:sidxAt]), final[sidxAt+sidxSize:]...)
			if !bytes.Equal(withoutIndex, stream) {
				t.Fatal("sealed item minus its sidx differs from the transcoder's stream")
			}
		})
	}
}

// TestBuildEncryptedTranscodeStopsWhenAuthorizationEnds pins that a Seal, a
// disabled Profile, a withdrawn Library grant or a vanished Profile landing
// mid-transcode revokes the endpoint, ends the transcode and leaves nothing
// staged.
func TestBuildEncryptedTranscodeStopsWhenAuthorizationEnds(t *testing.T) {
	cases := []struct {
		name   string
		revoke func(*encryptedVideoFixture)
	}{
		{"library sealed", func(fx *encryptedVideoFixture) { fx.sealed.Store(true) }},
		{"profile disabled", func(fx *encryptedVideoFixture) {
			fx.profiles.setEdit(func(p *store.Profile) error { p.Disabled = true; return nil })
		}},
		{"library withdrawn", func(fx *encryptedVideoFixture) {
			fx.profiles.setEdit(func(p *store.Profile) error { p.Library = nil; return nil })
		}},
		{"profile gone", func(fx *encryptedVideoFixture) {
			fx.profiles.setEdit(func(*store.Profile) error { return store.ValidationError("profile not found") })
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newEncryptedVideoFixture(t)
			if tc.name == "library withdrawn" && fx.scope.AllLibraries {
				t.Fatal("fixture scope grants every Library; the withdrawn-grant case needs a Profile-scoped session")
			}
			var stopped atomic.Bool
			fx.svc.SetPipeTranscoder(func(ctx context.Context, in encderiv.Input, stdout io.Writer, _ string, _ []store.MediaFileStream) error {
				src, err := fetchSource(ctx, in.URL)
				if err != nil {
					return err
				}
				out := fragmentedMP4(src, 4)
				if _, err := stdout.Write(out[:len(out)/2]); err != nil {
					return err
				}
				tc.revoke(fx)
				select {
				case <-ctx.Done():
					stopped.Store(true)
					return ctx.Err()
				case <-time.After(10 * time.Second):
					return errors.New("transcode was not stopped")
				}
			})
			_, err := fx.build(QualityMedium)
			if !errors.Is(err, encderiv.ErrRevoked) {
				t.Fatalf("BuildPack err = %v, want ErrRevoked", err)
			}
			if !stopped.Load() {
				t.Fatal("revocation did not end the transcode")
			}
			fx.assertNothingLeft(t)
		})
	}
}

// TestBuildEncryptedTranscodeRevokedAfterItsOutput pins that a Seal landing
// as the transcode exits still keeps the staged derivative out of the pack.
func TestBuildEncryptedTranscodeRevokedAfterItsOutput(t *testing.T) {
	fx := newEncryptedVideoFixture(t)
	fx.svc.SetPipeTranscoder(func(ctx context.Context, in encderiv.Input, stdout io.Writer, _ string, _ []store.MediaFileStream) error {
		src, err := fetchSource(ctx, in.URL)
		if err != nil {
			return err
		}
		_, err = stdout.Write(fragmentedMP4(src, 2))
		fx.sealed.Store(true)
		return err
	})
	if _, err := fx.build(QualityLow); !errors.Is(err, encderiv.ErrRevoked) {
		t.Fatalf("BuildPack err = %v, want ErrRevoked", err)
	}
	fx.assertNothingLeft(t)
}

// TestBuildEncryptedTranscodeSealedBeforeItsSeal pins that the staged
// derivative is re-authorized before it is sealed into the pack: a Seal that
// lands after the transcode finished still keeps it out.
func TestBuildEncryptedTranscodeSealedBeforeItsSeal(t *testing.T) {
	fx := newEncryptedVideoFixture(t)
	fx.svc.SetPipeTranscoder(func(ctx context.Context, in encderiv.Input, stdout io.Writer, _ string, _ []store.MediaFileStream) error {
		src, err := fetchSource(ctx, in.URL)
		if err != nil {
			return err
		}
		_, err = stdout.Write(fragmentedMP4(src, 2))
		return err
	})
	fx.profiles.mu.Lock()
	fx.profiles.onProgress = func() { fx.sealed.Store(true) }
	fx.profiles.mu.Unlock()
	packID, err := NewPackID()
	if err != nil {
		t.Fatal(err)
	}
	req := fx.request(QualityHigh)
	req.PackID = packID
	if _, err := fx.svc.BuildPack(context.Background(), fx.scope, req); !errors.Is(err, encderiv.ErrRevoked) {
		t.Fatalf("BuildPack err = %v, want ErrRevoked", err)
	}
	fx.assertNothingLeft(t)
}

// readHook runs its function once read and then reports EOF, so an
// io.MultiReader can land a change part-way through a stream.
type readHook func()

func (h readHook) Read([]byte) (int, error) {
	h()
	return 0, io.EOF
}

// CORE-2002: an authorization change during item encryption or after the final
// item is sealed but before signing discards the pack and its files.
func TestBuildEncryptedOriginalRevokedWhileItemsSeal(t *testing.T) {
	testBuildEncryptedRevokedWhileItemsSeal(t, QualityOriginal)
}

func TestBuildEncryptedOriginalRejectsGrantChangeBetweenFinalChecks(t *testing.T) {
	fx := newEncryptedVideoFixture(t)
	ctx := t.Context()
	library, err := fx.st.CreateLibrary(ctx, "Another collection", false, "", fx.scope.ProfileID)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "second.mp4")
	second, _, err := fx.st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: library.ID, Path: path, Title: "Second item", Container: "mp4", Codec: "h264",
		Class: store.MediaClassVideo, ContentFingerprint: store.HashMediaFilePath(path), DurationSecondsHint: 120,
	})
	if err != nil {
		t.Fatal(err)
	}
	fx.source.serve(path, fx.body, fmp4Seconds*time.Second)
	fx.scope = scopeFor(t, fx.auth, fx.scope.SessionID)
	const first store.MediaID = "media-alpha"
	fx.svc.RegisterResolver("two-libraries", resolverFunc(func(context.Context, string, store.LibraryFilter) (ResolvedTarget, error) {
		return ResolvedTarget{MediaIDs: []store.MediaID{first, second.ID}}, nil
	}))
	encoded := 0
	fx.svc.encryptItem = func(dst io.Writer, cek, manifestDigest []byte, index uint32, size uint64, digest []byte, src io.Reader) error {
		err := EncryptPackItemTo(dst, cek, manifestDigest, index, size, digest, src)
		if err == nil {
			encoded++
		}
		return err
	}
	finalChecks := false
	fx.profiles.onProgress = func() { finalChecks = encoded == 2 }
	var checked []store.MediaID
	fx.profiles.onVisible = func(ids []store.MediaID, visible map[store.MediaID]store.Media) {
		if !finalChecks || len(ids) != 1 || visible[ids[0]].ID == "" {
			return
		}
		checked = append(checked, ids[0])
		if ids[0] == first {
			if _, err := fx.st.SetProfileLibraries(ctx, fx.scope.ProfileID, []store.LibraryID{library.ID}); err != nil {
				t.Fatal(err)
			}
		}
	}
	req := fx.request(QualityOriginal)
	req.PackID, err = NewPackID()
	if err != nil {
		t.Fatal(err)
	}
	req.TargetKind = "two-libraries"
	_, err = fx.svc.BuildPack(ctx, fx.scope, req)
	if encoded != 2 || !slices.Equal(checked, []store.MediaID{first, second.ID}) {
		t.Fatalf("encoded %d and checked %v, want both items to encode and pass their final checks", encoded, checked)
	}
	if !errors.Is(err, store.ErrOfflinePackAuthorizationChanged) || !errors.Is(err, encderiv.ErrRevoked) {
		t.Fatalf("BuildPack err = %v, want authorization changed", err)
	}
	fx.assertNothingLeft(t)
}

func TestQueuedEncryptedOriginalRejectsRevokedUnrevealedDevice(t *testing.T) {
	fx := newEncryptedVideoFixture(t)
	ctx := t.Context()
	if fx.scope.Revealed {
		t.Fatal("fixture must use an unrevealed session")
	}
	job, err := BuildJobPayloadFor(fx.scope, fx.request(QualityOriginal))
	if err != nil {
		t.Fatal(err)
	}
	if err := fx.st.RevokeDevice(ctx, fx.scope.DeviceID); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.svc.HandleBuildJob(ctx, job); !errors.Is(err, store.ErrDeviceRevoked) || !errors.Is(err, encderiv.ErrRevoked) {
		t.Fatalf("HandleBuildJob err = %v, want device revoked", err)
	}
	fx.assertNothingLeft(t)
}

func TestQueuedEncryptedOriginalRejectsReboundUnrevealedDevice(t *testing.T) {
	fx := newEncryptedVideoFixture(t)
	ctx := t.Context()
	if fx.scope.Revealed {
		t.Fatal("fixture must use an unrevealed session")
	}
	job, err := BuildJobPayloadFor(fx.scope, fx.request(QualityOriginal))
	if err != nil {
		t.Fatal(err)
	}
	player, err := fx.st.CreateProfile(ctx, "Other display", store.ProfilePlayer, fx.scope.LibraryFilter())
	if err != nil {
		t.Fatal(err)
	}
	device, err := fx.st.SetDevicePlayerBinding(ctx, fx.scope.DeviceID, player.ID, "")
	if err != nil || device.Revoked || device.PlayerProfileID != player.ID {
		t.Fatalf("rebound device = %+v, %v; want enrolled device bound to %s", device, err, player.ID)
	}
	if _, err := fx.svc.HandleBuildJob(ctx, job); !errors.Is(err, encderiv.ErrRevoked) ||
		!strings.Contains(err.Error(), "session profile does not match device player binding") {
		t.Fatalf("HandleBuildJob err = %v, want player binding refusal", err)
	}
	device, err = fx.st.ClearDevicePlayerBinding(ctx, fx.scope.DeviceID)
	if err != nil || device.PlayerProfileID != "" || device.PlayerBindingGeneration <= fx.scope.PlayerBindingGeneration {
		t.Fatalf("cleared device = %+v, %v; want unbound with a newer generation", device, err)
	}
	if _, err := fx.svc.HandleBuildJob(ctx, job); !errors.Is(err, encderiv.ErrRevoked) {
		t.Fatalf("HandleBuildJob after clearing binding = %v, want revoked", err)
	}
	fx.assertNothingLeft(t)

	device, err = fx.st.SetDevicePlayerBinding(ctx, fx.scope.DeviceID, player.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	session, err := fx.st.RenewDeviceSession(ctx, device.ID, "session-new-binding", fx.svc.now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	freshScope := scopeFor(t, fx.auth, session.ID)
	if freshScope.PlayerBindingGeneration != device.PlayerBindingGeneration {
		t.Fatalf("fresh scope generation = %d, want %d", freshScope.PlayerBindingGeneration, device.PlayerBindingGeneration)
	}
	freshJob, err := BuildJobPayloadFor(freshScope, fx.request(QualityOriginal))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fx.svc.HandleBuildJob(ctx, freshJob); err != nil {
		t.Fatalf("HandleBuildJob with current nonzero binding generation: %v", err)
	}
}

func originalRequestWithFinalAuthorizationHook(t *testing.T, fx *encryptedVideoFixture, change func()) BuildPackRequest {
	t.Helper()
	req := fx.request(QualityOriginal)
	var err error
	req.PackID, err = NewPackID()
	if err != nil {
		t.Fatal(err)
	}
	if req.PackGeneration, err = fx.st.CurrentPackGeneration(t.Context(), fx.scope.ProfileID); err != nil {
		t.Fatal(err)
	}
	encoded := false
	fx.svc.encryptItem = func(dst io.Writer, cek, manifestDigest []byte, index uint32, size uint64, digest []byte, src io.Reader) error {
		err := EncryptPackItemTo(dst, cek, manifestDigest, index, size, digest, src)
		encoded = err == nil
		return err
	}
	finalChecks := false
	fx.profiles.onProgress = func() { finalChecks = encoded }
	fx.profiles.onVisible = func(ids []store.MediaID, visible map[store.MediaID]store.Media) {
		if finalChecks && slices.Equal(ids, []store.MediaID{"media-alpha"}) && visible["media-alpha"].ID != "" {
			change()
		}
	}
	return req
}

func TestBuildEncryptedOriginalRejectsScheduleExpiryAfterFinalCheck(t *testing.T) {
	for _, test := range []struct {
		name      string
		endMinute int
		extension bool
	}{
		{"scheduled window", 13 * 60, false},
		{"approved extension", 12*60 + 30, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			fx := newEncryptedVideoFixture(t)
			ctx := t.Context()
			at := time.Date(2026, 11, 29, 12, 59, 0, 0, time.Local)
			clock := func() time.Time { return at }
			fx.auth = auth.NewServiceWithClock(fx.st, clock)
			fx.svc.now = clock
			fx.svc.SetScopeReauthorizer(fx.auth.ReauthorizeProfileScope)
			if err := fx.st.SetProfileAccessWindows(ctx, "profile-managed", []store.ProfileAccessWindow{
				{Weekday: int(at.Weekday()), StartMinute: 12 * 60, EndMinute: test.endMinute},
			}); err != nil {
				t.Fatal(err)
			}
			if test.extension {
				requested := at.Add(-9 * time.Minute)
				req, err := fx.st.CreateExtensionRequest(ctx, store.ExtensionRequestInput{
					ProfileID: "profile-managed", RequestingSessionID: "session-managed", Now: requested,
				})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := fx.st.RespondExtensionRequest(ctx, req.ID, req.ApprovalNonce(), "profile-default", store.ExtensionApproved, 10, requested); err != nil {
					t.Fatal(err)
				}
			}
			fx.scope = scopeFor(t, fx.auth, "session-managed")
			crossed := false
			req := originalRequestWithFinalAuthorizationHook(t, fx, func() {
				at = at.Add(time.Minute)
				crossed = true
			})
			_, err := fx.svc.BuildPack(ctx, fx.scope, req)
			if !crossed {
				t.Fatalf("fixture did not authorize and encode the item before time advanced: %v", err)
			}
			if !errors.Is(err, store.ErrOfflinePackAuthorizationChanged) || !errors.Is(err, encderiv.ErrRevoked) {
				t.Fatalf("BuildPack err = %v, want authorization changed", err)
			}
			fx.assertNothingLeft(t)
		})
	}
}

func TestBuildEncryptedOriginalRejectsRevealExpiryAfterFinalCheck(t *testing.T) {
	fx := newEncryptedVideoFixture(t)
	ctx := t.Context()
	at := fx.svc.now()
	expires := at.Add(time.Minute)
	clock := func() time.Time { return at }
	fx.auth = auth.NewServiceWithClock(fx.st, clock)
	fx.svc.now = clock
	fx.svc.SetScopeReauthorizer(fx.auth.ReauthorizeProfileScope)
	device := store.Device{ID: "expiring-device", Name: "Expiring device", Role: store.DeviceRoleViewer, SecretHash: store.HashDeviceSecret("fixture-secret")}
	session := store.Session{ID: "expiring-session", DeviceID: device.ID, ProfileID: fx.scope.ProfileID, ExpiresAt: expires}
	if err := fx.st.EnrollDevice(ctx, device, session); err != nil {
		t.Fatal(err)
	}
	if err := fx.st.SetSessionRevealed(ctx, session.ID, true); err != nil {
		t.Fatal(err)
	}
	fx.scope = scopeFor(t, fx.auth, session.ID)
	if !fx.scope.Revealed || !fx.scope.ExpiresAt.Equal(expires) {
		t.Fatalf("fixture session has Reveal %v and expiry %v, want Reveal until %v", fx.scope.Revealed, fx.scope.ExpiresAt, expires)
	}
	crossed := false
	req := originalRequestWithFinalAuthorizationHook(t, fx, func() {
		at = expires
		crossed = true
	})
	job, err := BuildJobPayloadFor(fx.scope, req)
	if err != nil {
		t.Fatal(err)
	}
	_, err = fx.svc.HandleBuildJob(ctx, job)
	if !crossed {
		t.Fatalf("fixture did not authorize and encode the item before Reveal expired: %v", err)
	}
	if !errors.Is(err, store.ErrOfflinePackAuthorizationChanged) || !errors.Is(err, encderiv.ErrRevoked) {
		t.Fatalf("HandleBuildJob err = %v, want authorization changed", err)
	}
	fx.assertNothingLeft(t)
}

type offlinePackTestSecrets map[string]string

func (s offlinePackTestSecrets) Secret(ref string) (string, error) {
	value, ok := s[ref]
	if !ok {
		return "", fs.ErrNotExist
	}
	return value, nil
}

func (s offlinePackTestSecrets) SetSecret(ref, value string) error {
	if value == "" {
		delete(s, ref)
	} else {
		s[ref] = value
	}
	return nil
}

func TestBuildEncryptedOriginalRejectsPendingSealAfterFinalCheck(t *testing.T) {
	fx := newEncryptedVideoFixture(t)
	const library = "library-local"
	manager := libencrypt.NewManagerWithParams(offlinePackTestSecrets{}, libencrypt.TestArgon2Params)
	if _, err := manager.Provision(library, libencrypt.UnsealModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "other.ciphertext")
	object := libencrypt.MediaObjectContext(library, "other-object")
	if err := manager.EncryptObjectFrom(library, strings.NewReader("other ciphertext fixture"), path, object); err != nil {
		t.Fatal(err)
	}
	other, err := manager.OpenDecryptReader(library, path, object)
	if err != nil {
		t.Fatal(err)
	}
	sealDone := make(chan struct{})
	started := false
	t.Cleanup(func() {
		_ = other.Close()
		if started {
			select {
			case <-sealDone:
			case <-time.After(3 * time.Second):
				t.Error("Seal worker did not retire")
			}
		}
	})
	fx.svc.SetSealed(func(id store.LibraryID) bool { return manager.SealedEncrypted(string(id)) })
	fx.svc.SetSealPending(func(id store.LibraryID) bool { return manager.SealPending(string(id)) })
	fx.svc.SetCommitWhileUnsealed(func(ids []string, commit func() error) error {
		if !slices.Equal(ids, []string{library}) {
			t.Fatalf("guarded libraries = %v, want %s", ids, library)
		}
		err := manager.CommitWhileUnsealed(ids, commit)
		if errors.Is(err, libencrypt.ErrSealed) {
			return store.ErrOfflinePackAuthorizationChanged
		}
		return err
	})
	req := originalRequestWithFinalAuthorizationHook(t, fx, func() {
		started = true
		go func() { manager.Seal(library); close(sealDone) }()
		deadline := time.Now().Add(3 * time.Second)
		for !manager.SealPending(library) {
			if time.Now().After(deadline) {
				t.Fatal("fixture did not announce Seal")
			}
			runtime.Gosched()
		}
	})
	_, err = fx.svc.BuildPack(t.Context(), fx.scope, req)
	if !started {
		t.Fatalf("fixture did not authorize and encode the item before Seal: %v", err)
	}
	if !errors.Is(err, store.ErrOfflinePackAuthorizationChanged) || !errors.Is(err, encderiv.ErrRevoked) {
		t.Fatalf("BuildPack err = %v, want authorization changed", err)
	}
	fx.assertNothingLeft(t)
}

type managerDecryptSource struct{ *libencrypt.Manager }

func (s managerDecryptSource) OpenDecryptReader(ctx context.Context, libraryID, path, class, id string) (io.ReadSeekCloser, error) {
	return s.OpenDecryptReaderContext(ctx, libraryID, path, libencrypt.ObjectContext{
		LibraryID: libraryID, ObjectClass: libencrypt.ObjectClass(class), ImmutableObjectID: id,
	})
}

type stalledPackWriter struct {
	io.Writer
	writes  int
	started chan struct{}
	release chan struct{}
}

func (w *stalledPackWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == 2 {
		close(w.started)
		<-w.release
	}
	return w.Writer.Write(p)
}

func TestBuildEncryptedOriginalSealFinishesWhileOutputWriteIsStalled(t *testing.T) {
	fx := newEncryptedVideoFixture(t)
	const library = "library-local"
	manager := libencrypt.NewManagerWithParams(offlinePackTestSecrets{}, libencrypt.TestArgon2Params)
	if _, err := manager.Provision(library, libencrypt.UnsealModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	file := fixtureMediaFiles(t, fx.st, fx.scope, "media-alpha")[0]
	object := libencrypt.MediaObjectContext(library, file.ContentFingerprint)
	if err := manager.EncryptObjectFrom(library, bytes.NewReader(fx.body), file.Path, object); err != nil {
		t.Fatal(err)
	}
	fx.svc.SetEncryptedContent(managerDecryptSource{manager}, func(store.LibraryID) bool { return true }, func(store.LibraryID, string) (string, string, error) {
		return string(object.ObjectClass), object.ImmutableObjectID, nil
	})
	fx.svc.SetSealed(func(id store.LibraryID) bool { return manager.SealedEncrypted(string(id)) })
	fx.svc.SetSealPending(func(id store.LibraryID) bool { return manager.SealPending(string(id)) })
	outputStarted, releaseOutput := make(chan struct{}), make(chan struct{})
	fx.svc.encryptItem = func(dst io.Writer, cek, digest []byte, index uint32, size uint64, sum []byte, src io.Reader) error {
		writer := &stalledPackWriter{Writer: dst, started: outputStarted, release: releaseOutput}
		return EncryptPackItemTo(writer, cek, digest, index, size, sum, src)
	}

	buildDone := make(chan struct{})
	var buildErr error
	go func() {
		defer close(buildDone)
		_, buildErr = fx.build(QualityOriginal)
	}()
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(releaseOutput) }) }
	t.Cleanup(func() {
		unblock()
		select {
		case <-buildDone:
		case <-time.After(3 * time.Second):
			t.Error("build worker did not retire")
		}
	})
	select {
	case <-outputStarted:
	case <-buildDone:
		t.Fatalf("build ended before writing ciphertext: %v", buildErr)
	case <-time.After(3 * time.Second):
		t.Fatal("fixture did not reach the ciphertext write")
	}

	sealDone := make(chan struct{})
	go func() {
		manager.Seal(library)
		close(sealDone)
	}()
	t.Cleanup(func() {
		unblock()
		select {
		case <-sealDone:
		case <-time.After(3 * time.Second):
			t.Error("Seal worker did not retire")
		}
	})
	select {
	case <-sealDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Seal waited for the stalled pack output")
	}
	unblock()
	select {
	case <-buildDone:
		if !errors.Is(buildErr, encderiv.ErrRevoked) {
			t.Fatalf("BuildPack err = %v, want revoked", buildErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("build did not unwind after the output write resumed")
	}
	fx.assertNothingLeft(t)
}

type stalledDecryptSource struct {
	*lockedDecryptSource
	stallOnOpen int
	stallInit   bool
	started     chan struct{}
	closed      chan struct{}
	release     chan struct{}
}

func (s *stalledDecryptSource) OpenDecryptReader(ctx context.Context, libraryID, path, class, id string) (io.ReadSeekCloser, error) {
	reader, err := s.lockedDecryptSource.OpenDecryptReader(ctx, libraryID, path, class, id)
	if err != nil || s.openCount() != s.stallOnOpen {
		return reader, err
	}
	if s.stallInit {
		close(s.started)
		select {
		case <-ctx.Done():
			_ = reader.Close()
			close(s.closed)
			return nil, context.Cause(ctx)
		case <-s.release:
		}
	}
	return &stalledDecryptReader{ReadSeekCloser: reader, source: s, ctx: ctx}, nil
}

type stalledDecryptReader struct {
	io.ReadSeekCloser
	source  *stalledDecryptSource
	ctx     context.Context
	started sync.Once
}

func (r *stalledDecryptReader) Read(p []byte) (int, error) {
	r.started.Do(func() { close(r.source.started) })
	select {
	case <-r.ctx.Done():
		return 0, context.Cause(r.ctx)
	case <-r.source.release:
		return r.ReadSeekCloser.Read(p)
	}
}

func (r *stalledDecryptReader) Close() error {
	close(r.source.closed)
	return r.ReadSeekCloser.Close()
}

func TestBuildEncryptedOriginalInterruptsStalledReadOnSeal(t *testing.T) {
	for _, test := range []struct {
		name      string
		open      int
		stallInit bool
	}{
		{"digest/read", 2, false},
		{"encryption/read", 3, false},
		{"digest/initialization", 2, true},
		{"encryption/initialization", 3, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			fx := newEncryptedVideoFixture(t)
			// This fixture reads size with Seek before opening either byte pass.
			source := &stalledDecryptSource{
				lockedDecryptSource: fx.source, stallOnOpen: test.open, stallInit: test.stallInit,
				started: make(chan struct{}), closed: make(chan struct{}), release: make(chan struct{}),
			}
			fx.svc.content = source
			fx.svc.encrypted = func(store.LibraryID) bool {
				if source.openCount() == source.stallOnOpen {
					select {
					case <-source.closed:
					default:
						t.Error("queried encryption status while holding the decrypt lease")
					}
				}
				return true
			}
			var pending atomic.Bool
			fx.svc.SetSealPending(func(store.LibraryID) bool { return pending.Load() })
			done := make(chan struct{})
			var buildErr error
			go func() {
				defer close(done)
				_, buildErr = fx.build(QualityOriginal)
			}()
			t.Cleanup(func() {
				close(source.release)
				// If the assertion failed while the worker was stalled, let it
				// retire before the fixture closes its store or files.
				select {
				case <-done:
				case <-time.After(3 * time.Second):
					t.Error("build worker did not retire")
				}
			})
			select {
			case <-source.started:
			case <-time.After(3 * time.Second):
				t.Fatal("fixture did not start the targeted byte pass")
			}
			pending.Store(true)
			select {
			case <-source.closed:
			case <-time.After(2 * time.Second):
				t.Fatal("pending Seal did not close the stalled decrypt reader")
			}
			select {
			case <-done:
				if !errors.Is(buildErr, encderiv.ErrRevoked) {
					t.Fatalf("BuildPack err = %v, want ErrRevoked", buildErr)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("build did not unwind after the read was interrupted")
			}
			fx.assertNothingLeft(t)
		})
	}
}

func TestBuildEncryptedTranscodeRevokedWhileItemsSeal(t *testing.T) {
	testBuildEncryptedRevokedWhileItemsSeal(t, QualityMedium)
}

func testBuildEncryptedRevokedWhileItemsSeal(t *testing.T, quality string) {
	t.Helper()
	revocations := []struct {
		name string
		// setup, when set, prepares the build's target and returns its ref.
		setup  func(*testing.T, *encryptedVideoFixture) string
		revoke func(*testing.T, *encryptedVideoFixture)
	}{
		{"library sealed", nil, func(_ *testing.T, fx *encryptedVideoFixture) { fx.sealed.Store(true) }},
		{"profile disabled", nil, func(_ *testing.T, fx *encryptedVideoFixture) {
			fx.profiles.setEdit(func(p *store.Profile) error { p.Disabled = true; return nil })
		}},
		{"library withdrawn", nil, func(_ *testing.T, fx *encryptedVideoFixture) {
			fx.profiles.setEdit(func(p *store.Profile) error { p.Library = nil; return nil })
		}},
		{"reveal withdrawn", func(t *testing.T, fx *encryptedVideoFixture) string {
			setFixtureClass(t, fx.st, "media-archive", store.MediaClassVideo)
			fx.scope = scopeFor(t, fx.auth, "session-revealed")
			file := fixtureMediaFiles(t, fx.st, fx.scope, "media-archive")[0]
			fx.source.serve(file.Path, fx.body, fmp4Seconds*time.Second)
			return "media-archive"
		}, func(t *testing.T, fx *encryptedVideoFixture) {
			if err := fx.st.SetSessionRevealed(t.Context(), fx.scope.SessionID, false); err != nil {
				t.Fatalf("withdraw Reveal: %v", err)
			}
		}},
		// The item stays listed when the ceiling drops, but its bytes are denied.
		{"certification ceiling tightened", certifiedFilmTarget, func(_ *testing.T, fx *encryptedVideoFixture) {
			fx.profiles.setEdit(func(p *store.Profile) error {
				p.CertificationCeilings = []store.ProfileCertificationCeiling{{PluginID: "filmtv", Ceiling: "PG", FilterVisibility: "locked"}}
				return nil
			})
		}},
	}
	for _, rv := range revocations {
		for _, during := range []bool{true, false} {
			name := rv.name + "/after the final item is sealed"
			if during {
				name = rv.name + "/during the final item's encryption"
			}
			t.Run(name, func(t *testing.T) {
				fx := newEncryptedVideoFixture(t)
				if fx.scope.AllLibraries {
					t.Fatal("fixture scope grants every Library; the withdrawn-grant case needs a Profile-scoped session")
				}
				target := "media-alpha"
				if rv.setup != nil {
					target = rv.setup(t, fx)
				}
				fx.svc.SetPipeTranscoder(func(ctx context.Context, in encderiv.Input, stdout io.Writer, _ string, _ []store.MediaFileStream) error {
					src, err := fetchSource(ctx, in.URL)
					if err != nil {
						return err
					}
					_, err = stdout.Write(fragmentedMP4(src, 2))
					return err
				})
				// The fixture's target has one item, so the first item
				// encrypted is the final one.
				var encrypted atomic.Int32
				var revokedMid, itemSealed, reportedAfter atomic.Bool
				fx.svc.encryptItem = func(dst io.Writer, cek, manifestDigest []byte, index uint32, size uint64, digest []byte, src io.Reader) error {
					encrypted.Add(1)
					if during {
						src = io.MultiReader(io.LimitReader(src, 1024), readHook(func() {
							rv.revoke(t, fx)
							revokedMid.Store(true)
						}), src)
					}
					err := EncryptPackItemTo(dst, cek, manifestDigest, index, size, digest, src)
					itemSealed.Store(err == nil)
					return err
				}
				fx.profiles.mu.Lock()
				fx.profiles.onProgress = func() {
					if !itemSealed.Load() {
						return
					}
					reportedAfter.Store(true)
					if !during {
						rv.revoke(t, fx)
					}
				}
				fx.profiles.mu.Unlock()
				packID, err := NewPackID()
				if err != nil {
					t.Fatal(err)
				}
				req := fx.request(quality)
				req.PackID = packID
				req.TargetRef = target
				pack, buildErr := fx.svc.BuildPack(t.Context(), fx.scope, req)
				if encrypted.Load() != 1 || during != revokedMid.Load() {
					t.Fatalf("items encrypted = %d, revoked mid-item = %v; want 1, %v", encrypted.Load(), revokedMid.Load(), during)
				}
				if !itemSealed.Load() {
					t.Fatalf("fixture did not encode a complete item: %v", buildErr)
				}
				if !reportedAfter.Load() && !during {
					t.Fatal("the revocation never landed after the item sealed")
				}
				if !errors.Is(buildErr, encderiv.ErrRevoked) {
					t.Fatalf("BuildPack state = %q, err = %v, want ErrRevoked", pack.State, buildErr)
				}
				// Revoked mid-item, the build stops at that item rather than
				// counting it sealed.
				if during && reportedAfter.Load() {
					t.Fatal("build reported the revoked item sealed")
				}
				if _, err := fx.st.OfflinePackByID(context.Background(), packID, fx.scope.ProfileID); !errors.Is(err, store.ErrOfflinePackNotFound) {
					t.Fatalf("OfflinePackByID err = %v, want no pack", err)
				}
				fx.assertNothingLeft(t)
			})
		}
	}
}

// certifiedFilmTarget adds an R-rated video film to a Library bound to a
// "filmtv" certification scale, caps the Profile at R so the build can
// resolve it, and re-resolves the fixture's scope. It returns the film's ref.
func certifiedFilmTarget(t *testing.T, fx *encryptedVideoFixture) string {
	t.Helper()
	ctx := context.Background()
	fx.auth.SetCertificationScales(map[string][]string{"filmtv": {"G", "PG", "R"}})
	library, err := fx.st.CreateLibrary(ctx, "Certified films", false, "filmtv", fx.scope.ProfileID)
	if err != nil {
		t.Fatal(err)
	}
	const path = "/films/certified-r.mp4"
	media, _, err := fx.st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: library.ID, Path: path, Title: "Certified R", Container: "mp4", Codec: "h264",
		Class: store.MediaClassVideo, ContentFingerprint: store.HashMediaFilePath(path), DurationSecondsHint: 120,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fx.st.SetMediaFields(ctx, media.ID, []store.MediaField{{Name: "certification", Type: store.EntityFieldText, Text: "R"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.st.SetProfileCertificationCeiling(ctx, fx.scope.ProfileID, store.ProfileCertificationCeiling{PluginID: "filmtv", Ceiling: "R", FilterVisibility: "hide"}); err != nil {
		t.Fatal(err)
	}
	fx.source.serve(path, fx.body, fmp4Seconds*time.Second)
	fx.scope = scopeFor(t, fx.auth, fx.scope.SessionID)
	if len(fx.scope.Certification) != 1 || !slices.Contains(fx.scope.Certification[0].Allowed, "R") {
		t.Fatalf("scope certification = %#v, want a filmtv ceiling that allows R", fx.scope.Certification)
	}
	return string(media.ID)
}

// TestBuildEncryptedTranscodeRefusals pins the refusals that never stage
// anything: a Sealed Library resolves empty before any transcode, and without
// the pipe transcoder an Encrypted Library refuses rather than falling back to
// the file transcoder. A transcoder that fails or writes unusable output
// fails the item even when it exits cleanly.
func TestBuildEncryptedTranscodeRefusals(t *testing.T) {
	t.Run("sealed library", func(t *testing.T) {
		fx := newEncryptedVideoFixture(t)
		fx.sealed.Store(true)
		var ran atomic.Bool
		fx.svc.SetPipeTranscoder(func(context.Context, encderiv.Input, io.Writer, string, []store.MediaFileStream) error {
			ran.Store(true)
			return nil
		})
		if _, err := fx.build(QualityHigh); !errors.Is(err, ErrEmptyTarget) {
			t.Fatalf("BuildPack err = %v, want ErrEmptyTarget", err)
		}
		if ran.Load() || fx.source.openCount() != 0 {
			t.Fatalf("sealed Library reached the transcoder (%v) or decrypted %d times", ran.Load(), fx.source.openCount())
		}
		fx.assertNothingLeft(t)
	})
	t.Run("no scope reauthorizer", func(t *testing.T) {
		fx := newEncryptedVideoFixture(t)
		fx.svc.SetScopeReauthorizer(nil)
		var ran atomic.Bool
		fx.svc.SetPipeTranscoder(func(context.Context, encderiv.Input, io.Writer, string, []store.MediaFileStream) error {
			ran.Store(true)
			return nil
		})
		_, err := fx.build(QualityHigh)
		if !errors.Is(err, ErrTranscode) || FailureReason(err) != FailureTranscode {
			t.Fatalf("BuildPack err = %v, want ErrTranscode", err)
		}
		if ran.Load() || fx.source.openCount() != 0 {
			t.Fatalf("an unrecheckable build reached the transcoder (%v) or decrypted %d times", ran.Load(), fx.source.openCount())
		}
		fx.assertNothingLeft(t)
	})
	t.Run("no pipe transcoder", func(t *testing.T) {
		fx := newEncryptedVideoFixture(t)
		_, err := fx.build(QualityHigh)
		if !errors.Is(err, ErrTranscode) || FailureReason(err) != FailureTranscode {
			t.Fatalf("BuildPack err = %v, want ErrTranscode", err)
		}
		if fx.source.openCount() != 0 {
			t.Fatalf("decrypted %d times without a pipe transcoder", fx.source.openCount())
		}
		fx.assertNothingLeft(t)
	})
	t.Run("no duration probe", func(t *testing.T) {
		fx := newEncryptedVideoFixture(t)
		fx.svc.SetPipeDurationProbe(nil)
		var ran atomic.Bool
		fx.svc.SetPipeTranscoder(func(context.Context, encderiv.Input, io.Writer, string, []store.MediaFileStream) error {
			ran.Store(true)
			return nil
		})
		_, err := fx.build(QualityHigh)
		if !errors.Is(err, ErrTranscode) || FailureReason(err) != FailureTranscode {
			t.Fatalf("BuildPack err = %v, want ErrTranscode", err)
		}
		if ran.Load() || fx.source.openCount() != 0 {
			t.Fatalf("a build without a duration probe reached the transcoder (%v) or decrypted %d times", ran.Load(), fx.source.openCount())
		}
		fx.assertNothingLeft(t)
	})
	for name, transcode := range map[string]PipeTranscoder{
		"transcoder error": func(ctx context.Context, in encderiv.Input, stdout io.Writer, _ string, _ []store.MediaFileStream) error {
			src, err := fetchSource(ctx, in.URL)
			if err != nil {
				return err
			}
			out := fragmentedMP4(src, 2)
			_, _ = stdout.Write(out[:len(out)/2])
			return errors.New("ffmpeg: exit status 1")
		},
		"unusable output": func(ctx context.Context, in encderiv.Input, stdout io.Writer, _ string, _ []store.MediaFileStream) error {
			src, err := fetchSource(ctx, in.URL)
			if err != nil {
				return err
			}
			_, err = stdout.Write(src)
			return err
		},
		// Three of four 30-second fragments: well formed, but short of the
		// source by more than the tolerance, as FFmpeg leaves a source it
		// could only partly decode.
		"short output, clean exit": func(ctx context.Context, in encderiv.Input, stdout io.Writer, _ string, _ []store.MediaFileStream) error {
			src, err := fetchSource(ctx, in.URL)
			if err != nil {
				return err
			}
			_, err = stdout.Write(firstFragments(t, fragmentedMP4(src, 4), 3))
			return err
		},
		"truncated output": func(ctx context.Context, in encderiv.Input, stdout io.Writer, _ string, _ []store.MediaFileStream) error {
			src, err := fetchSource(ctx, in.URL)
			if err != nil {
				return err
			}
			out := fragmentedMP4(src, 2)
			_, err = stdout.Write(out[:len(out)-7])
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			fx := newEncryptedVideoFixture(t)
			fx.svc.SetPipeTranscoder(transcode)
			_, err := fx.build(QualityMedium)
			if !errors.Is(err, ErrTranscode) || FailureReason(err) != FailureTranscode {
				t.Fatalf("BuildPack err = %v, want ErrTranscode", err)
			}
			fx.assertNothingLeft(t)
		})
	}
	// The probe reads the source and names no length for it, as ffprobe
	// reports N/A for a container that never recorded one.
	t.Run("unknown source duration", func(t *testing.T) {
		fx := newEncryptedVideoFixture(t)
		files := fixtureMediaFiles(t, fx.st, fx.scope, "media-alpha")
		fx.source.serve(files[0].Path, append([]byte("unmeasured|"), fx.body...), 0)
		fx.svc.SetPipeTranscoder(func(context.Context, encderiv.Input, io.Writer, string, []store.MediaFileStream) error {
			t.Error("transcoder ran for a source of unknown duration")
			return nil
		})
		_, err := fx.build(QualityHigh)
		if !errors.Is(err, ErrTranscode) || FailureReason(err) != FailureTranscode || !errors.Is(err, encderiv.ErrSourceDuration) {
			t.Fatalf("BuildPack err = %v, want ErrTranscode for the unknown source duration", err)
		}
		if fx.source.openCount() < 2 {
			t.Fatalf("decrypt opens = %d; the probe never read the source", fx.source.openCount())
		}
		fx.assertNothingLeft(t)
	})
	t.Run("cancelled", func(t *testing.T) {
		fx := newEncryptedVideoFixture(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		fx.svc.SetPipeTranscoder(func(tctx context.Context, in encderiv.Input, stdout io.Writer, _ string, _ []store.MediaFileStream) error {
			src, err := fetchSource(tctx, in.URL)
			if err != nil {
				return err
			}
			out := fragmentedMP4(src, 2)
			if _, err := stdout.Write(out[:len(out)/2]); err != nil {
				return err
			}
			cancel()
			<-tctx.Done()
			return errors.New("ffmpeg: exit status 255")
		})
		_, err := fx.svc.BuildPack(ctx, fx.scope, fx.request(QualityHigh))
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("BuildPack err = %v, want context.Canceled so the job yields", err)
		}
		fx.assertNothingLeft(t)
	})
}

// TestBuildEncryptedTranscodeRefusesATruncatedSourceWithRealFFmpeg builds from
// a faststart MP4 cut in half: FFmpeg reads the whole moov and then runs out of
// media data, which it would otherwise encode as far as it could and exit 0.
func TestBuildEncryptedTranscodeRefusesATruncatedSourceWithRealFFmpeg(t *testing.T) {
	if testing.Short() {
		t.Skip("encodes video")
	}
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	path := filepath.Join(t.TempDir(), "source.mp4")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	gen := exec.CommandContext(ctx, ffmpegPath, "-hide_banner", "-loglevel", "error", "-nostdin", //nolint:gosec // fixed test argv
		"-f", "lavfi", "-i", "testsrc=size=160x120:rate=24:duration=12",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-movflags", "+faststart", path)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot generate the source: %v: %s", err, out)
	}
	full, err := os.ReadFile(path) //nolint:gosec // test temp file
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	profile, ok := ffmpeg.PackProfileByName("pack-480p")
	if !ok {
		t.Fatal("no pack-480p profile")
	}
	fx := newEncryptedVideoFixture(t)
	fx.source.mu.Lock()
	for name := range fx.source.bodies {
		fx.source.bodies[name] = full[:len(full)/2]
	}
	fx.source.mu.Unlock()
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe is not installed")
	}
	var measured time.Duration
	fx.svc.SetPipeDurationProbe(func(ctx context.Context, in encderiv.Input) (time.Duration, error) {
		d, err := ffmpeg.New().ProbePipeDuration(ctx, ffmpeg.PipeInput{URL: in.URL, Secret: in.Secret})
		measured = d
		return d, err
	})
	var transcoded atomic.Bool
	fx.svc.SetPipeTranscoder(func(ctx context.Context, in encderiv.Input, stdout io.Writer, _ string, _ []store.MediaFileStream) error {
		transcoded.Store(true)
		return ffmpeg.New().TranscodeToPipe(ctx, ffmpeg.PipeInput{URL: in.URL, Secret: in.Secret}, profile, stdout)
	})
	_, err = fx.svc.BuildPack(ctx, fx.scope, fx.request(QualityMedium))
	if errors.Is(err, ffmpeg.ErrPipeConfinementUnavailable) {
		t.Skip(err)
	}
	if !errors.Is(err, ErrTranscode) || FailureReason(err) != FailureTranscode {
		t.Fatalf("BuildPack err = %v, want ErrTranscode", err)
	}
	if !transcoded.Load() || fx.source.openCount() == 0 {
		t.Fatal("FFmpeg never read the source")
	}
	if measured < 11*time.Second {
		t.Fatalf("ffprobe measured %v; the truncated source's moov declares 12s", measured)
	}
	fx.assertNothingLeft(t)
}

// TestBuildEncryptedTranscodeChecksTheProbedSourceDuration checks each
// transcode against the length probed from the selected Version's own bytes,
// not the catalog's one duration per Media. Every transcode yields 120 seconds
// of output, the catalog duration media-alpha keeps throughout.
func TestBuildEncryptedTranscodeChecksTheProbedSourceDuration(t *testing.T) {
	transcode := func(seconds int) PipeTranscoder {
		return func(ctx context.Context, in encderiv.Input, stdout io.Writer, _ string, _ []store.MediaFileStream) error {
			src, err := fetchSource(ctx, in.URL)
			if err != nil {
				return err
			}
			_, err = stdout.Write(fragmentedMP4Seconds(src, 4, seconds))
			return err
		}
	}
	// addExtended gives media-alpha an "extended" Version, not its first,
	// whose cut runs 180 seconds.
	addExtended := func(t *testing.T, fx *encryptedVideoFixture) {
		t.Helper()
		extended := filepath.Join(t.TempDir(), "media-alpha-extended.mkv")
		if err := os.WriteFile(extended, []byte("extended-cut"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := fx.st.AddMediaFileVersion(context.Background(), "media-alpha", store.MediaFile{
			Path: extended, ContentFingerprint: store.HashMediaFilePath(extended), VersionLabel: "extended",
		}, nil); err != nil {
			t.Fatalf("AddMediaFileVersion: %v", err)
		}
		fx.source.serve(extended, append([]byte("extended cut|"), fx.body...), 180*time.Second)
	}
	build := func(fx *encryptedVideoFixture, version string) (store.OfflinePack, error) {
		req := fx.request(QualityMedium)
		req.SelectedVersions = map[store.MediaID]string{"media-alpha": version}
		return fx.svc.BuildPack(context.Background(), fx.scope, req)
	}
	refused := func(t *testing.T, fx *encryptedVideoFixture, err error) {
		t.Helper()
		if !errors.Is(err, ErrTranscode) || FailureReason(err) != FailureTranscode || !errors.Is(err, encderiv.ErrInvalidOutput) {
			t.Fatalf("BuildPack err = %v, want ErrTranscode for output short of the source", err)
		}
		fx.assertNothingLeft(t)
	}
	t.Run("complete non-first Version", func(t *testing.T) {
		fx := newEncryptedVideoFixture(t)
		addExtended(t, fx)
		fx.svc.SetPipeTranscoder(transcode(180))
		pack, err := build(fx, "extended")
		if err != nil {
			t.Fatalf("BuildPack of the complete extended cut: %v", err)
		}
		items, err := fx.st.OfflinePackItems(context.Background(), pack.ID)
		if err != nil || len(items) != 1 {
			t.Fatalf("pack items = %+v, %v; want the one transcoded item", items, err)
		}
	})
	t.Run("truncated non-first Version", func(t *testing.T) {
		fx := newEncryptedVideoFixture(t)
		addExtended(t, fx)
		fx.svc.SetPipeTranscoder(transcode(fmp4Seconds))
		_, err := build(fx, "extended")
		refused(t, fx, err)
	})
	// A 4K Version imported without a probe becomes first in label order and
	// so names the Media's facts, while the catalog keeps the 120 seconds
	// probed from the file it displaced. The 4K file runs 240 seconds, so
	// 120 seconds of output is half of it.
	t.Run("unprobed longer Version made first", func(t *testing.T) {
		fx := newEncryptedVideoFixture(t)
		ctx := context.Background()
		filter := store.LibraryFilter{AllLibraries: true, Revealed: true}
		anchor := fixtureMediaFiles(t, fx.st, fx.scope, "media-alpha")[0]
		rows, err := fx.st.VisibleMediaBatch(ctx, []store.MediaID{"media-alpha"}, filter)
		if err != nil {
			t.Fatal(err)
		}
		media := rows["media-alpha"]
		uhd := filepath.Join(t.TempDir(), "media-alpha-4k.mkv")
		if _, err := fx.st.ImportMediaFileVersion(ctx, store.MediaVersionImport{
			MediaID: media.ID,
			File: store.ImportMediaFile{
				LibraryID: media.LibraryID, Path: uhd, Title: media.Title, Container: "mkv", Codec: "hevc",
				Class: store.MediaClassVideo, ContentFingerprint: store.HashMediaFilePath(uhd),
			},
			Label: "4K", AnchorFingerprint: anchor.ContentFingerprint, AnchorLabel: "Extended",
		}); err != nil {
			t.Fatalf("ImportMediaFileVersion: %v", err)
		}
		if fp, _, err := fx.st.MediaFactsFingerprint(ctx, media.ID); err != nil || fp != store.HashMediaFilePath(uhd) {
			t.Fatalf("MediaFactsFingerprint = %q, %v; want the 4K file", fp, err)
		}
		rows, err = fx.st.VisibleMediaBatch(ctx, []store.MediaID{"media-alpha"}, filter)
		if err != nil || rows["media-alpha"].DurationSeconds != fmp4Seconds {
			t.Fatalf("catalog duration = %v, %v; want the displaced file's %ds", rows["media-alpha"].DurationSeconds, err, fmp4Seconds)
		}
		fx.source.serve(uhd, append([]byte("4k remux|"), fx.body...), 240*time.Second)
		fx.svc.SetPipeTranscoder(transcode(fmp4Seconds))
		_, err = build(fx, "4K")
		refused(t, fx, err)
	})
}

func TestSweepStagingRemovesOnlyStagingFiles(t *testing.T) {
	svc, _, _, _ := newFixture(t)
	packDir := filepath.Join(svc.packRoot, "pack-crashed")
	if err := os.MkdirAll(packDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(packDir, "0000"+encderiv.StageSuffix)
	keep := filepath.Join(packDir, "0001.bfop")
	for _, path := range []string{stage, keep} {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.SweepStaging(); err != nil {
		t.Fatalf("SweepStaging: %v", err)
	}
	if _, err := os.Stat(stage); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stage file survived the sweep: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("sweep removed a pack file: %v", err)
	}
	if err := NewService(nil, nil, nil).SweepStaging(); err != nil {
		t.Fatalf("SweepStaging without a pack root = %v, want nil", err)
	}
}
