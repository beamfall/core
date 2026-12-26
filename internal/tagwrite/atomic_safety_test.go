package tagwrite

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAtomicWritePreservesModeAndTimestamps(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer func() { _ = root.Close() }()

	origTime := time.Date(2023, 7, 14, 10, 30, 0, 0, time.UTC)
	p := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(p, []byte("hello"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.Chmod(p, 0o640); err != nil { //nolint:gosec // G302: intentionally testing non-0600 mode preservation.
		t.Fatalf("Chmod: %v", err)
	}
	if err := os.Chtimes(p, origTime, origTime); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	id, err := StatIdentity(root, "sample.txt")
	if err != nil {
		t.Fatalf("StatIdentity: %v", err)
	}
	info, err := AtomicWriteFile(root, "sample.txt", []byte("hello-updated"), &id, WriteOptions{PreserveTimestamps: true})
	if err != nil {
		t.Fatalf("AtomicWriteFile: %v", err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %o, want 0640", info.Mode().Perm())
	}
	if !info.ModTime().Equal(origTime) {
		t.Fatalf("mtime = %v, want %v", info.ModTime(), origTime)
	}
	got, err := root.ReadFile("sample.txt")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != "hello-updated" {
		t.Fatalf("content = %q, want %q", got, "hello-updated")
	}
}

func TestAtomicWriteTOCTOURefusal(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer func() { _ = root.Close() }()

	if err := os.WriteFile(filepath.Join(dir, "track.mp3"), []byte("initial"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	id, err := StatIdentity(root, "track.mp3")
	if err != nil {
		t.Fatalf("StatIdentity: %v", err)
	}

	// Simulate concurrent modification before swap.
	_, err = AtomicWriteFunc(root, "track.mp3", &id, WriteOptions{}, func(f *os.File) error {
		if _, werr := f.Write([]byte("new-version")); werr != nil {
			return werr
		}
		return os.WriteFile(filepath.Join(dir, "track.mp3"), []byte("concurrent-external-write"), 0o600)
	})
	if !errors.Is(err, ErrConcurrentModification) {
		t.Fatalf("expected ErrConcurrentModification, got %v", err)
	}

	// Verify no temp files leaked and external write survived intact.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "track.mp3" {
		t.Fatalf("unexpected directory entries after TOCTOU abort: %v", entries)
	}
	got, _ := root.ReadFile("track.mp3")
	if string(got) != "concurrent-external-write" {
		t.Fatalf("external write was clobbered: %q", got)
	}
}

func TestSafetyGuardsRAWAndForbiddenExtensions(t *testing.T) {
	rawExts := []string{".cr2", ".cr3", ".nef", ".arw", ".raf", ".orf", ".rw2", ".pef", ".srw", ".CR3", ".NEF"}
	for _, ext := range rawExts {
		if !IsProprietaryRAW("photos/IMG_0001" + ext) {
			t.Fatalf("expected IsProprietaryRAW true for %s", ext)
		}
		target, redirected, err := ResolveWriteTarget("photos/IMG_0001"+ext, WriteOptions{})
		if err != nil {
			t.Fatalf("ResolveWriteTarget(%s): %v", ext, err)
		}
		if !redirected || target != "photos/IMG_0001.xmp" {
			t.Fatalf("ResolveWriteTarget(%s) = (%q, %v), want (photos/IMG_0001.xmp, true)", ext, target, redirected)
		}
		targetFull, redirectedFull, err := ResolveWriteTarget("photos/IMG_0001"+ext, WriteOptions{XMPSidecarStyle: "full"})
		if err != nil || !redirectedFull || targetFull != "photos/IMG_0001"+ext+".xmp" {
			t.Fatalf("ResolveWriteTarget full (%s) = (%q, %v, %v)", ext, targetFull, redirectedFull, err)
		}
	}

	for _, forbidden := range []string{"edit.aae", "EDIT.AAE", "song.cdg", "SONG.CDG"} {
		if !IsForbiddenMutation(forbidden) {
			t.Fatalf("expected IsForbiddenMutation true for %s", forbidden)
		}
		_, _, err := ResolveWriteTarget(forbidden, WriteOptions{RAWAllowMutate: true})
		if !errors.Is(err, ErrMutationRefused) {
			t.Fatalf("ResolveWriteTarget(%s) = %v, want ErrMutationRefused", forbidden, err)
		}
	}
}

func TestWriteTagsRedirectsRAWToXMPSidecarWithoutMutatingRAW(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer func() { _ = root.Close() }()

	rawBytes := []byte("PROPRIETARY-CR3-BINARY-DATA")
	if err := os.WriteFile(filepath.Join(dir, "IMG_1234.CR3"), rawBytes, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	res, err := WriteTags(context.Background(), TagWriteRequest{
		Root:    root,
		RelPath: "IMG_1234.CR3",
		Tags: map[string][]string{
			"dc:description": {"Sunset over ridge"},
			"dc:subject":     {"landscape", "sunset"},
			"xmp:Rating":     {"5"},
		},
	})
	if err != nil {
		t.Fatalf("WriteTags RAW: %v", err)
	}
	if !res.RedirectedToSidecar || res.TargetPath != "IMG_1234.xmp" {
		t.Fatalf("result = (%q, redirected=%v), want (IMG_1234.xmp, true)", res.TargetPath, res.RedirectedToSidecar)
	}

	// Verify RAW file is byte-for-byte untouched.
	afterRAW, err := root.ReadFile("IMG_1234.CR3")
	if err != nil || !bytes.Equal(afterRAW, rawBytes) {
		t.Fatalf("RAW file was mutated!")
	}

	// Verify sidecar XMP parses cleanly.
	xmpBytes, err := root.ReadFile("IMG_1234.xmp")
	if err != nil {
		t.Fatalf("ReadFile XMP: %v", err)
	}
	parsed, err := ParseXMPPacket(xmpBytes)
	if err != nil {
		t.Fatalf("ParseXMPPacket: %v", err)
	}
	if !slices.Equal(parsed["dc:description"], []string{"Sunset over ridge"}) {
		t.Fatalf("dc:description = %v", parsed["dc:description"])
	}
	if !slices.Equal(parsed["xmp:Rating"], []string{"5"}) {
		t.Fatalf("xmp:Rating = %v", parsed["xmp:Rating"])
	}
}

func TestWriteTagsEmbedsXMPInJPEG(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer func() { _ = root.Close() }()

	minimalJPEG := []byte{
		0xFF, 0xD8,
		0xFF, 0xE0, 0x00, 0x04, 'J', 'F',
		0xFF, 0xDA, 0x00, 0x04, 0x00, 0x00, 0xAA, 0xBB,
		0xFF, 0xD9,
	}
	if err := os.WriteFile(filepath.Join(dir, "photo.jpg"), minimalJPEG, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	res, err := WriteTags(context.Background(), TagWriteRequest{
		Root:    root,
		RelPath: "photo.jpg",
		Tags: map[string][]string{
			"dc:description":                      {"Alpine Lake"},
			"dc:subject":                          {"mountains", "water"},
			"lr:hierarchicalSubject":              {"Places|Europe|Alps"},
			"xmp:Rating":                          {"4"},
			"iptcExt:LocationCreated.CountryName": {"Switzerland"},
			"iptcExt:LocationCreated.City":        {"Zermatt"},
		},
	})
	if err != nil {
		t.Fatalf("WriteTags JPEG: %v", err)
	}
	if res.RedirectedToSidecar || !res.Changed || len(res.Diffs) == 0 {
		t.Fatalf("unexpected JPEG result: %+v", res)
	}

	// Second write should capture prior snapshot.
	res2, err := WriteTags(context.Background(), TagWriteRequest{
		Root:    root,
		RelPath: "photo.jpg",
		Tags: map[string][]string{
			"xmp:Rating": {"5"},
		},
	})
	if err != nil {
		t.Fatalf("WriteTags JPEG second: %v", err)
	}
	if !slices.Equal(res2.Prior.Tags["xmp:Rating"], []string{"4"}) {
		t.Fatalf("prior xmp:Rating = %v, want [4]", res2.Prior.Tags["xmp:Rating"])
	}
	if !slices.Equal(res2.Prior.Tags["iptcExt:LocationCreated.City"], []string{"Zermatt"}) {
		t.Fatalf("prior City = %v, want [Zermatt]", res2.Prior.Tags["iptcExt:LocationCreated.City"])
	}
	raw, _ := root.ReadFile("photo.jpg")
	if !strings.Contains(string(raw), "Alpine Lake") {
		t.Fatalf("existing description was not preserved on partial update")
	}
}
