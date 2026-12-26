package mediahttp

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/store"
)

// importMotionPair catalogs a still and its short same-stem clip in f's
// Library and pairs them, returning the paired Media and both files' paths.
func importMotionPair(t *testing.T, f *partBookFixture) (store.Media, string, string) {
	t.Helper()
	return importMotionPairWithClip(t, f, []byte("motion clip bytes"))
}

// importMotionPairWithClip is importMotionPair with caller-chosen clip bytes.
func importMotionPairWithClip(t *testing.T, f *partBookFixture, clip []byte) (store.Media, string, string) {
	t.Helper()
	ctx := t.Context()
	dir := filepath.Join(f.dir, "roll")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	stillPath, clipPath := filepath.Join(dir, "IMG_0042.HEIC"), filepath.Join(dir, "IMG_0042.MOV")
	var still store.Media
	for _, in := range []struct {
		path, container, codec string
		body                   []byte
		class                  store.MediaClass
		seconds                int
	}{
		{stillPath, "heic", "hevc", []byte("still image bytes"), store.MediaClassImage, 0},
		{clipPath, "mov", "hevc", clip, store.MediaClassVideo, 3},
	} {
		if err := os.WriteFile(in.path, in.body, 0o600); err != nil {
			t.Fatal(err)
		}
		fingerprint, err := store.SampleMediaFileContentChecked(ctx, in.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		media, _, err := f.store.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: "library-local", Path: in.path, Title: "IMG_0042", Container: in.container, Codec: in.codec,
			Class: in.class, ContentFingerprint: fingerprint, DurationSecondsHint: in.seconds,
		})
		if err != nil {
			t.Fatal(err)
		}
		if in.class == store.MediaClassImage {
			still = media
		}
	}
	paired, err := f.store.PairMotionParts(ctx, "library-local", time.Now())
	if err != nil || len(paired) != 1 {
		t.Fatalf("PairMotionParts = %+v, %v; want one pairing", paired, err)
	}
	return still, stillPath, clipPath
}

// TestDirectStreamsMotionPartOfStill is the CORE-2987 playback leg: a paired
// still's playbackInfo serves the still as Part 0 and offers its motion clip
// as a partRole "motion" Part whose selector streams the clip's bytes, so a
// viewer can play the motion on demand. The still's own URL keeps serving the
// still.
func TestDirectStreamsMotionPartOfStill(t *testing.T) {
	f := newPartBookFixture(t)
	// This test exercises the CORE-2987 Part streaming route with placeholder
	// bytes; stripping-ON fail-closed behaviour is tested separately
	// (CORE-5045) and TestMotionPartServedWithoutLocationMetadata tests real
	// QuickTime stripping.
	if _, err := f.store.SetConsoleConfig(t.Context(), store.ConsoleConfigPatch{StripPhotoMetadata: new(false)}, time.Now()); err != nil {
		t.Fatal(err)
	}
	still, _, _ := importMotionPair(t, f)

	info := f.playbackInfo(t, still, f.allCodecs)
	if info.Decision != "direct-play" || len(info.Streams) != 1 {
		t.Fatalf("still decision = %q streams %+v", info.Decision, info.Streams)
	}
	if len(info.Parts) != 2 || info.Parts[0].PartRole != "" || info.Parts[1].PartRole != store.PartRoleMotion ||
		info.Parts[1].Ordinal != 1 || info.Parts[1].Selector == "" {
		t.Fatalf("still Parts = %+v, want the still and its motion Part", info.Parts)
	}
	url := info.Streams[0].URL
	if rec := f.get(url, ""); rec.Code != http.StatusOK || rec.Body.String() != "still image bytes" {
		t.Fatalf("still bytes = %d %q", rec.Code, rec.Body.String())
	}
	rec := f.get(url+"/parts/"+info.Parts[1].Selector, "")
	if rec.Code != http.StatusOK || rec.Body.String() != "motion clip bytes" {
		t.Fatalf("motion Part bytes = %d %q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "video/quicktime" {
		t.Fatalf("motion Part Content-Type = %q, want video/quicktime", ct)
	}
	if rec := f.get(url+"/parts/"+info.Parts[0].Selector, ""); rec.Code != http.StatusOK || rec.Body.String() != "still image bytes" {
		t.Fatalf("still Part bytes = %d %q", rec.Code, rec.Body.String())
	}
}

// TestStillWithoutMotionPartOffersOnlyItself pins the unpaired still: one
// Part, no role, and no Part route.
func TestStillWithoutMotionPartOffersOnlyItself(t *testing.T) {
	f := newPartBookFixture(t)
	path := filepath.Join(f.dir, "solo.heic")
	if err := os.WriteFile(path, []byte("solo still"), 0o600); err != nil {
		t.Fatal(err)
	}
	still, _, err := f.store.ImportMediaFile(t.Context(), store.ImportMediaFile{
		LibraryID: "library-local", Path: path, Title: "solo", Container: "heic", Codec: "hevc",
		Class: store.MediaClassImage, ContentFingerprint: "sha256:solo-still",
	})
	if err != nil {
		t.Fatal(err)
	}
	info := f.playbackInfo(t, still, f.allCodecs)
	if len(info.Parts) != 1 || info.Parts[0].PartRole != "" {
		t.Fatalf("unpaired still Parts = %+v", info.Parts)
	}
	if rec := f.get(info.Streams[0].URL+"/parts/"+info.Parts[0].Selector, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unpaired still Part route = %d, want 404", rec.Code)
	}
}

// TestMissingStillNeverServesItsMotionClip: while the still is missing and
// only its motion clip is on disk, the image Media is unavailable rather than
// serving the clip's bytes as the still (ADR-0045 A.2 §3).
func TestMissingStillNeverServesItsMotionClip(t *testing.T) {
	f := newPartBookFixture(t)
	still, stillPath, _ := importMotionPair(t, f)
	info := f.playbackInfo(t, still, f.allCodecs)
	url := info.Streams[0].URL
	if err := f.store.MarkMediaFileMissing(t.Context(), "library-local", stillPath); err != nil {
		t.Fatal(err)
	}
	if rec := f.get(url, ""); rec.Code == http.StatusOK {
		t.Fatalf("missing still served %q from an earlier grant", rec.Body.String())
	}
	resp, err := f.info.Info(t.Context(), f.scope, playback.InfoRequest{MediaID: string(still.ID), CapabilityProfile: f.allCodecs})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Decision != "unavailable" || len(resp.Streams) != 0 {
		t.Fatalf("missing still decision = %q streams %+v, want unavailable", resp.Decision, resp.Streams)
	}
}

func motionMovieWithLocationMetadata() (movie, ftyp, mvhd []byte) {
	box := func(typ string, payload ...[]byte) []byte {
		var body []byte
		for _, p := range payload {
			body = append(body, p...)
		}
		b := binary.BigEndian.AppendUint32(nil, uint32(8+len(body))) //nolint:gosec // G115: test boxes are small.
		return append(append(b, typ...), body...)
	}
	ftyp = box("ftyp", []byte("qt  \x00\x00\x00\x00qt  "))
	mvhd = box("mvhd", make([]byte, 100))
	moovUdta := box("udta",
		box("\xa9xyz", []byte("\x00\x12\x15\xc7+37.7749-122.4194/")),
		box("\xa9mak", []byte("\x00\x05\x15\xc7Apple")),
		box("\xa9mod", []byte("\x00\x0d\x15\xc7iPhone 15 Pro")),
	)
	moovMeta := box("meta",
		[]byte{0, 0, 0, 0},
		box("hdlr", []byte("\x00\x00\x00\x00\x00\x00\x00\x00mdta\x00\x00\x00\x00")),
		box("keys", []byte("\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x2cmdtacom.apple.quicktime.location.ISO6709")),
		box("ilst", []byte("\x00\x00\x00\x01+37.7749-122.4194+010.000/")),
	)
	trak := box("trak",
		box("tkhd", make([]byte, 84)),
		box("udta",
			box("\xa9xyz", []byte("\x00\x12\x15\xc7+37.7749-122.4194/")),
		),
	)
	moov := box("moov", mvhd, moovUdta, moovMeta, trak)
	mdat := box("mdat", []byte("motion frames"))
	movie = append(append(append([]byte{}, ftyp...), moov...), mdat...)
	return movie, ftyp, mvhd
}

// TestMotionPartServedWithoutLocationMetadata verifies CORE-4303: serving a
// Live Photo's paired motion Part neutralises QuickTime/MP4 location and
// device metadata boxes under the same StripPhotoMetadata policy as stills.
func TestMotionPartServedWithoutLocationMetadata(t *testing.T) {
	movie, ftyp, mvhd := motionMovieWithLocationMetadata()
	mvhdOff := len(ftyp) + 8
	frames := []byte("motion frames")
	framesOff := bytes.Index(movie, frames)
	if framesOff < 0 {
		t.Fatal("movie missing mdat frames")
	}

	f := newPartBookFixture(t)
	still, _, _ := importMotionPairWithClip(t, f, movie)
	info := f.playbackInfo(t, still, f.allCodecs)
	motionURL := info.Streams[0].URL + "/parts/" + info.Parts[1].Selector

	rec := f.get(motionURL, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.Bytes()
	if len(body) != len(movie) {
		t.Fatalf("body length = %d, want %d", len(body), len(movie))
	}
	if got, want := rec.Header().Get("Content-Length"), fmt.Sprint(len(movie)); got != want {
		t.Fatalf("Content-Length = %q, want %q", got, want)
	}
	for _, marker := range []string{"+37.7749", "com.apple.quicktime.location", "iPhone", "\xa9xyz"} {
		if bytes.Contains(body, []byte(marker)) {
			t.Errorf("motion Part body still contains %q", marker)
		}
	}
	if !bytes.Equal(body[framesOff:framesOff+len(frames)], frames) {
		t.Fatalf("mdat frames moved or altered at offset %d", framesOff)
	}
	if !bytes.Equal(body[:len(ftyp)], ftyp) {
		t.Fatal("ftyp box changed")
	}
	if !bytes.Equal(body[mvhdOff:mvhdOff+len(mvhd)], mvhd) {
		t.Fatal("mvhd box changed")
	}

	rangeRec := f.get(motionURL, "bytes=0-7")
	if rangeRec.Code != http.StatusPartialContent {
		t.Fatalf("range status = %d: %s", rangeRec.Code, rangeRec.Body.String())
	}
	if !bytes.Equal(rangeRec.Body.Bytes(), movie[:8]) {
		t.Fatalf("range body = %x, want %x", rangeRec.Body.Bytes(), movie[:8])
	}

	t.Run("stripping off", func(t *testing.T) {
		if _, err := f.store.SetConsoleConfig(t.Context(), store.ConsoleConfigPatch{StripPhotoMetadata: new(false)}, time.Now()); err != nil {
			t.Fatal(err)
		}
		rec := f.get(motionURL, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
		}
		if !bytes.Equal(rec.Body.Bytes(), movie) {
			t.Fatalf("stripping off altered motion clip bytes")
		}
	})

	t.Run("malformed movie refused while stripping", func(t *testing.T) {
		mf := newPartBookFixture(t)
		bad := append([]byte{}, ftyp...)
		bad = binary.BigEndian.AppendUint32(bad, 9999)
		bad = append(bad, "moov+37.7749-122.4194/"...)
		still, _, _ := importMotionPairWithClip(t, mf, bad)
		info := mf.playbackInfo(t, still, mf.allCodecs)
		rec := mf.get(info.Streams[0].URL+"/parts/"+info.Parts[1].Selector, "")
		if rec.Code != http.StatusNotFound || bytes.Contains(rec.Body.Bytes(), []byte("+37.7749")) {
			t.Fatalf("malformed motion Part = %d %q, want 404 without GPS marker", rec.Code, rec.Body.String())
		}
	})

	t.Run("timed metadata track refused while stripping", func(t *testing.T) {
		box := func(typ string, payload ...[]byte) []byte {
			var body []byte
			for _, p := range payload {
				body = append(body, p...)
			}
			b := binary.BigEndian.AppendUint32(nil, uint32(8+len(body))) //nolint:gosec // G115: test boxes are small.
			return append(append(b, typ...), body...)
		}
		mf := newPartBookFixture(t)
		hdlr := box("hdlr", []byte("\x00\x00\x00\x00\x00\x00\x00\x00gpmd"))
		gpmd := append(append([]byte{}, ftyp...), box("moov", box("trak", box("mdia", hdlr)))...)
		still, _, _ := importMotionPairWithClip(t, mf, gpmd)
		info := mf.playbackInfo(t, still, mf.allCodecs)
		rec := mf.get(info.Streams[0].URL+"/parts/"+info.Parts[1].Selector, "")
		if rec.Code != http.StatusNotFound || bytes.Contains(rec.Body.Bytes(), []byte("gpmd")) {
			t.Fatalf("gpmd motion Part = %d %q, want 404 without raw bytes", rec.Code, rec.Body.String())
		}
	})
}

// TestEncryptedLibraryNeverServesMotionPart pins the Encrypted Library leg of
// CORE-4303: a Part, the motion clip included, is refused there before any
// decryption, so its QuickTime location boxes cannot leave through the
// encrypted plane. If Parts are ever served there, serveEncryptedDirect
// already strips through photoStripper, as the plaintext route does.
func TestEncryptedLibraryNeverServesMotionPart(t *testing.T) {
	movie, _, _ := motionMovieWithLocationMetadata()
	f := newPartBookFixture(t)
	still, _, _ := importMotionPairWithClip(t, f, movie)
	info := f.playbackInfo(t, still, f.allCodecs)
	motionURL := info.Streams[0].URL + "/parts/" + info.Parts[1].Selector
	if err := f.store.SetLibraryBacking(t.Context(), "library-local", false, true); err != nil {
		t.Fatal(err)
	}
	decryptor := &fakeEncryptedStreamingDecryptor{fakeEncryptedByteDecryptor: fakeEncryptedByteDecryptor{body: movie}}
	f.handler.SetEncryptedBytes(decryptor)

	for _, byteRange := range []string{"", "bytes=0-1023"} {
		rec := f.get(motionURL, byteRange)
		if rec.Code != http.StatusNotFound || bytes.Contains(rec.Body.Bytes(), []byte("+37.7749")) {
			t.Fatalf("encrypted motion Part (range %q) = %d %q, want 404 without location", byteRange, rec.Code, rec.Body.String())
		}
	}
	if decryptor.openCalls != 0 || decryptor.calls != 0 {
		t.Fatalf("decryptor opened %d / decrypted %d times, want neither", decryptor.openCalls, decryptor.calls)
	}
}
