package photoexport

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/store"
)

const gpsMarker = "GPS-37.7749N-122.4194W"

func jpegSeg(marker byte, body string) []byte {
	return append([]byte{0xFF, marker, byte((len(body) + 2) >> 8), byte(len(body) + 2)}, body...) // #nosec G115 -- test segments are a few bytes long
}

// gpsJPEG is a structurally valid JPEG whose Exif segment carries a GPS
// marker, and the same JPEG as the stripper writes it.
func gpsJPEG() (original, stripped []byte) {
	image := append(jpegSeg(0xDB, "\x00QUANT"), jpegSeg(0xDA, "\x01")...)
	image = append(image, 0x10, 0x20, 0xFF, 0x00, 0x30, 0xFF, 0xD9)
	original = append([]byte{0xFF, 0xD8}, jpegSeg(0xE1, "Exif\x00\x00"+gpsMarker)...)
	original = append(original, image...)
	stripped = append([]byte{0xFF, 0xD8}, image...)
	return original, stripped
}

// gpsPhotoStore is a one-item Library: a GPS JPEG still plus a motion part, with
// the location field and membership the scan derives from a geotagged photo.
func gpsPhotoStore(t *testing.T, jpegBody []byte) *fakeStore {
	t.Helper()
	src := t.TempDir()
	still := writeOriginal(t, src, "photo.jpg", jpegBody, "", 0)
	motion := writeOriginal(t, src, "photo.mov", []byte("motion "+gpsMarker), "", 1)
	return &fakeStore{
		order: []store.MediaID{"m1"},
		items: map[store.MediaID]store.ExportItem{
			"m1": {
				Media: store.Media{ID: "m1", LibraryID: "lib", Title: "Pier", Class: store.MediaClassImage},
				Files: []store.ExportFile{still, motion},
				Fields: []store.MediaField{
					{Name: "camera-make", Type: store.EntityFieldText, Text: "Canon"},
					{Name: "place", Type: store.EntityFieldText, Text: "San Francisco"},
					{Name: "gps_lat", Type: store.EntityFieldNumber, Number: 37.77},
				},
				Memberships: []store.MediaMembership{
					{Relation: "contains", Kind: "album", Title: "Vacation"},
					{Relation: "located-in", Kind: "location", Title: "San Francisco"},
				},
			},
		},
	}
}

func exportedBytes(t *testing.T, dest string, f ManifestFile) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dest, f.RelPath)) // #nosec G304 -- reads a file this test exported under t.TempDir()
	if err != nil {
		t.Fatal(err)
	}
	if f.ContentFingerprint != fingerprint(b) {
		t.Fatalf("%s: manifest digest does not match the exported bytes", f.RelPath)
	}
	return b
}

func TestExportStripsPhotoMetadataWhenSettingOn(t *testing.T) {
	original, stripped := gpsJPEG()
	for _, tc := range []struct {
		name string
		st   func(*fakeStore)
	}{
		{name: "on", st: func(f *fakeStore) { f.strip = true }},
		// A failed read of the setting strips, as the store's default does.
		{name: "read error", st: func(f *fakeStore) { f.stripErr = errors.New("db closed") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := gpsPhotoStore(t, original)
			tc.st(st)
			dest := t.TempDir()
			if _, err := NewService(st, nil).Export(context.Background(), "lib", dest); err != nil {
				t.Fatalf("Export: %v", err)
			}
			man := readManifest(t, dest)
			if !man.MetadataStripped {
				t.Fatal("manifest does not record metadataStripped")
			}
			item := itemByID(t, man, "m1")
			if got := exportedBytes(t, dest, item.Files[0]); !bytes.Equal(got, stripped) {
				t.Fatalf("exported still = %x, want stripped %x", got, stripped)
			}
			// A motion part photometa does not recognise is exported as is.
			if got := exportedBytes(t, dest, item.Files[1]); !bytes.Contains(got, []byte("motion")) {
				t.Fatalf("motion part = %q", got)
			}
			if len(item.Fields) != 1 || item.Fields[0].Name != "camera-make" {
				t.Fatalf("fields = %+v, want only camera-make", item.Fields)
			}
			if len(item.Memberships) != 1 || item.Memberships[0].Kind != "album" {
				t.Fatalf("memberships = %+v, want only the album", item.Memberships)
			}
			blob, err := os.ReadFile(filepath.Join(dest, manifestName)) // #nosec G304 -- reads the manifest this test exported under t.TempDir()
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(blob, []byte("San Francisco")) || bytes.Contains(blob, []byte("gps")) {
				t.Fatalf("manifest still carries location: %s", blob)
			}
		})
	}
}

func TestExportKeepsOriginalsWhenSettingOff(t *testing.T) {
	original, _ := gpsJPEG()
	st := gpsPhotoStore(t, original)
	dest := t.TempDir()
	if _, err := NewService(st, nil).Export(context.Background(), "lib", dest); err != nil {
		t.Fatalf("Export: %v", err)
	}
	man := readManifest(t, dest)
	if man.MetadataStripped {
		t.Fatal("metadataStripped set with the setting off")
	}
	item := itemByID(t, man, "m1")
	if got := exportedBytes(t, dest, item.Files[0]); !bytes.Equal(got, original) {
		t.Fatal("exported still is not byte-exact with the setting off")
	}
	if len(item.Fields) != 3 || len(item.Memberships) != 2 {
		t.Fatalf("fields = %+v memberships = %+v, want all kept", item.Fields, item.Memberships)
	}
}

// A non-image item keeps its bytes and location even with the setting on: the
// setting covers photos only.
func TestExportStripLeavesNonImageMediaUnchanged(t *testing.T) {
	original, _ := gpsJPEG()
	st := gpsPhotoStore(t, original)
	st.strip = true
	item := st.items["m1"]
	item.Media.Class = store.MediaClassVideo
	st.items["m1"] = item
	dest := t.TempDir()
	if _, err := NewService(st, nil).Export(context.Background(), "lib", dest); err != nil {
		t.Fatalf("Export: %v", err)
	}
	got := itemByID(t, readManifest(t, dest), "m1")
	if b := exportedBytes(t, dest, got.Files[0]); !bytes.Equal(b, original) {
		t.Fatal("non-image file was rewritten")
	}
	if len(got.Fields) != 3 || len(got.Memberships) != 2 {
		t.Fatalf("non-image metadata dropped: %+v %+v", got.Fields, got.Memberships)
	}
}

// A recognised photo that does not parse fails the export instead of being
// written with its metadata, and no manifest is published.
func TestExportStripRefusesMalformedPhoto(t *testing.T) {
	truncated := append([]byte{0xFF, 0xD8}, jpegSeg(0xE1, "Exif\x00\x00"+gpsMarker)...)
	truncated = append(truncated, 0xFF, 0xDB, 0x00)
	st := gpsPhotoStore(t, truncated)
	st.strip = true
	dest := t.TempDir()
	_, err := NewService(st, nil).Export(context.Background(), "lib", dest)
	if err == nil || !strings.Contains(err.Error(), "strip photo metadata") {
		t.Fatalf("Export of a malformed photo = %v, want a strip refusal", err)
	}
	if _, err := os.Stat(filepath.Join(dest, manifestName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("manifest published after a refused strip: %v", err)
	}
	// The still is the item's first file, so nothing reached the export.
	if entries, err := os.ReadDir(filepath.Join(dest, originalsDir, "m1")); err != nil || len(entries) != 0 {
		t.Fatalf("export wrote %v (%v) after a refused strip", entries, err)
	}
}

// gpsMovie is a QuickTime movie whose user data carries a ©xyz location, and
// the same movie as the stripper writes it: the atom retyped to free and its
// payload zeroed, every other byte where it was.
func gpsMovie() (original, stripped []byte) {
	atom := func(typ string, body []byte) []byte {
		return append(binary.BigEndian.AppendUint32(nil, uint32(8+len(body))), append([]byte(typ), body...)...) // #nosec G115 -- test atoms are a few bytes long
	}
	xyz := atom("\xa9xyz", []byte("\x00\x16\x15\xc7"+gpsMarker))
	head := atom("ftyp", []byte("qt  \x00\x00\x00\x00qt  "))
	mdat := atom("mdat", []byte("FRAME-DATA"))
	original = append(append(append([]byte{}, head...), atom("moov", atom("udta", xyz))...), mdat...)
	blank := atom("free", make([]byte, len(xyz)-8))
	stripped = append(append(append([]byte{}, head...), atom("moov", atom("udta", blank))...), mdat...)
	return original, stripped
}

// A Live Photo's QuickTime motion part loses its location with the setting on.
func TestExportStripsLivePhotoMotionLocation(t *testing.T) {
	still, _ := gpsJPEG()
	movie, stripped := gpsMovie()
	st := gpsPhotoStore(t, still)
	st.strip = true
	item := st.items["m1"]
	item.Files[1] = writeOriginal(t, t.TempDir(), "photo.mov", movie, "", 1)
	st.items["m1"] = item
	dest := t.TempDir()
	if _, err := NewService(st, nil).Export(context.Background(), "lib", dest); err != nil {
		t.Fatalf("Export: %v", err)
	}
	got := itemByID(t, readManifest(t, dest), "m1")
	if b := exportedBytes(t, dest, got.Files[1]); !bytes.Equal(b, stripped) {
		t.Fatalf("motion part = %x, want %x", b, stripped)
	}
}

// A video item is stripped only when its Library is a photo Library; a failed
// lookup strips, as a failed read of the setting does.
func TestExportStripsVideoLocationInPhotoLibrary(t *testing.T) {
	movie, stripped := gpsMovie()
	for _, tc := range []struct {
		name string
		pred PhotoLibraryPredicate
		want []byte
	}{
		{name: "photo library", pred: func(context.Context, store.LibraryID) (bool, error) { return true, nil }, want: stripped},
		{name: "lookup error", pred: func(context.Context, store.LibraryID) (bool, error) { return false, errors.New("db closed") }, want: stripped},
		{name: "other library", pred: func(context.Context, store.LibraryID) (bool, error) { return false, nil }, want: movie},
		{name: "no predicate", want: movie},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := gpsPhotoStore(t, movie)
			st.strip = true
			item := st.items["m1"]
			item.Media.Class = store.MediaClassVideo
			item.Files = item.Files[:1]
			item.Files[0] = writeOriginal(t, t.TempDir(), "clip.mov", movie, "", 0)
			st.items["m1"] = item
			svc := NewService(st, nil)
			svc.SetPhotoLibrary(tc.pred)
			dest := t.TempDir()
			if _, err := svc.Export(context.Background(), "lib", dest); err != nil {
				t.Fatalf("Export: %v", err)
			}
			got := itemByID(t, readManifest(t, dest), "m1")
			if b := exportedBytes(t, dest, got.Files[0]); !bytes.Equal(b, tc.want) {
				t.Fatalf("video = %x, want %x", b, tc.want)
			}
		})
	}
}
