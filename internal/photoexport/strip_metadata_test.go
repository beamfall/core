package photoexport

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/photometa"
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

// gpsPhotoStore is a one-item Library: a GPS JPEG still plus a minimal motion
// part, with the location field and membership the scan derives from a
// geotagged photo.
func gpsPhotoStore(t *testing.T, jpegBody []byte) *fakeStore {
	t.Helper()
	src := t.TempDir()
	still := writeOriginal(t, src, "photo.jpg", jpegBody, "", 0)
	motion := writeOriginal(t, src, "photo.mov", locatedMovie(), "", 1)
	motion.PartRole = store.PartRoleMotion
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
			// The paired motion clip is stripped through StripMovie and exported.
			if got := exportedBytes(t, dest, item.Files[1]); !bytes.HasSuffix(got, []byte("frames")) || bytes.Contains(got, []byte("37.7749")) {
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

// locatedMovie is a minimal QuickTime clip whose moov/udta carries a location
// and device box, the shape of a Live Photo's motion Part.
func locatedMovie() []byte {
	box := func(typ string, body ...byte) []byte {
		return append(append([]byte{0, 0, 0, byte(8 + len(body))}, typ...), body...) // #nosec G115 -- test boxes are a few bytes long
	}
	movie := box("ftyp", []byte("qt  \x00\x00\x00\x00qt  ")...)
	udta := box("udta", append(box("\xa9xyz", []byte("\x00\x10\x15\xc7"+"+37.7749-122.4194/")...), box("\xa9mod", []byte("iPhone")...)...)...)
	movie = append(movie, box("moov", append(box("mvhd", make([]byte, 20)...), udta...)...)...)
	return append(movie, box("mdat", []byte("frames")...)...)
}

// TestExportStripsMotionPartLocationMetadata is the export leg of CORE-4303:
// with the setting on, a Live Photo's motion clip (partRole motion) leaves its
// QuickTime location and device boxes behind, at the same length, frames
// intact.
func TestExportStripsMotionPartLocationMetadata(t *testing.T) {
	original, _ := gpsJPEG()
	st := gpsPhotoStore(t, original)
	st.strip = true
	movie := locatedMovie()
	motion := writeOriginal(t, t.TempDir(), "photo.mov", movie, "", 1)
	motion.PartRole = store.PartRoleMotion
	item := st.items["m1"]
	item.Files = []store.ExportFile{item.Files[0], motion}
	st.items["m1"] = item
	dest := t.TempDir()
	if _, err := NewService(st, nil).Export(context.Background(), "lib", dest); err != nil {
		t.Fatalf("Export: %v", err)
	}
	got := exportedBytes(t, dest, itemByID(t, readManifest(t, dest), "m1").Files[1])
	if len(got) != len(movie) || !bytes.HasSuffix(got, []byte("frames")) {
		t.Fatalf("exported motion = %q, want same length with frames intact", got)
	}
	for _, marker := range []string{"+37.7749", "iPhone", "\xa9xyz"} {
		if bytes.Contains(got, []byte(marker)) {
			t.Errorf("exported motion still contains %q", marker)
		}
	}
}

// An unstrippable photo (such as GIF or CR3) fails the export when stripping
// is on rather than leaking unstripped metadata, and exports unchanged when off.
func TestExportStripRefusesUnstrippablePhoto(t *testing.T) {
	gif := []byte("GIF89a " + gpsMarker)
	st := gpsPhotoStore(t, gif)
	st.strip = true
	dest := t.TempDir()
	if _, err := NewService(st, nil).Export(context.Background(), "lib", dest); err == nil || !strings.Contains(err.Error(), "strip photo metadata") {
		t.Fatalf("Export of unstrippable photo with strip=true = %v, want strip refusal", err)
	}
	if _, err := os.Stat(filepath.Join(dest, manifestName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("manifest published after a refused strip: %v", err)
	}

	st.strip = false
	destOff := t.TempDir()
	if _, err := NewService(st, nil).Export(context.Background(), "lib", destOff); err != nil {
		t.Fatalf("Export with strip=false: %v", err)
	}
	got := exportedBytes(t, destOff, itemByID(t, readManifest(t, destOff), "m1").Files[0])
	if !bytes.Equal(got, gif) {
		t.Fatalf("exported GIF with strip=false = %q, want %q", got, gif)
	}
}

func TestExportStripRefusesUnstrippableFormats(t *testing.T) {
	webpVP8WithEXIF := func() []byte {
		vp8 := append([]byte("VP8 \x06\x00\x00\x00"), []byte("simple")...)
		exif := append([]byte("EXIF\x04\x00\x00\x00"), []byte("GPS!")...)
		body := append(append([]byte("WEBP"), vp8...), exif...)
		out := append([]byte("RIFF"), byte(len(body)), 0, 0, 0) // #nosec G115 -- tiny test payload
		return append(out, body...)
	}
	eoilessJPEG := append([]byte{0xFF, 0xD8}, jpegSeg(0xDA, "\x01")...)
	eoilessJPEG = append(eoilessJPEG, []byte(gpsMarker)...)

	cases := []struct {
		name    string
		body    []byte
		wantErr error
	}{
		{name: "CR3", body: []byte("\x00\x00\x00\x18ftypcrx \x00\x00\x00\x01crx isomGPS"), wantErr: photometa.ErrUnsupported},
		{name: "RAF", body: []byte("FUJIFILMCCD-RAW GPS"), wantErr: photometa.ErrUnsupported},
		{name: "GIF", body: []byte("GIF89a\x01\x00\x01\x00GPS"), wantErr: photometa.ErrUnsupported},
		{name: "MKV", body: []byte("\x1a\x45\xdf\xa3\x01\x00\x00\x00matroskaGPS"), wantErr: photometa.ErrUnsupported},
		{name: "WebM", body: []byte("\x1a\x45\xdf\xa3\x01\x00\x00\x00webmGPS"), wantErr: photometa.ErrUnsupported},
		{name: "AVI", body: []byte("RIFF\x10\x00\x00\x00AVI GPSDATA"), wantErr: photometa.ErrUnsupported},
		{name: "non-VP8X WebP", body: webpVP8WithEXIF(), wantErr: photometa.ErrUnsupported},
		{name: "EOI-less JPEG", body: eoilessJPEG, wantErr: photometa.ErrMalformed},
		{name: "unknown format", body: []byte("UNKNOWN-RAW-GPS-BYTES"), wantErr: photometa.ErrUnsupported},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := gpsPhotoStore(t, tc.body)
			st.strip = true
			dest := t.TempDir()
			_, err := NewService(st, nil).Export(context.Background(), "lib", dest)
			if err == nil || !errors.Is(err, tc.wantErr) {
				t.Fatalf("%s: err = %v, want wrapping %v", tc.name, err, tc.wantErr)
			}
			if _, statErr := os.Stat(filepath.Join(dest, manifestName)); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("%s: manifest published after refused strip: %v", tc.name, statErr)
			}
			// Also verify the buffered/encrypted stripPhoto path fails closed.
			if _, err := stripPhoto(tc.body, ""); !errors.Is(err, tc.wantErr) {
				t.Fatalf("%s: stripPhoto err = %v, want wrapping %v", tc.name, err, tc.wantErr)
			}
		})
	}

	t.Run("timed metadata motion part", func(t *testing.T) {
		box := func(typ string, body ...byte) []byte {
			return append(append([]byte{0, 0, 0, byte(8 + len(body))}, typ...), body...) // #nosec G115 -- tiny test boxes
		}
		movie := box("ftyp", []byte("mp42\x00\x00\x00\x00mp42")...)
		hdlr := box("hdlr", append([]byte{0, 0, 0, 0, 0, 0, 0, 0}, []byte("gpmd")...)...)
		movie = append(movie, box("moov", box("trak", box("mdia", hdlr...)...)...)...)
		if _, err := stripPhoto(movie, store.PartRoleMotion); !errors.Is(err, photometa.ErrUnsupported) {
			t.Fatalf("gpmd motion stripPhoto err = %v, want ErrUnsupported", err)
		}
	})
}
