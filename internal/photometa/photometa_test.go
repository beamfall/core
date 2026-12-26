package photometa

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// gpsMarker sits in the GPS latitude value of exifBlob; no stripped output may
// contain it.
const gpsMarker = "GPSLAT01GPSLAT02GPSLAT03"

// exifBlob is a little-endian TIFF structure with Make, Orientation and a GPS
// IFD holding a latitude reference and value.
func exifBlob(orientation uint16) []byte {
	le := binary.LittleEndian
	b := []byte{'I', 'I', 42, 0, 8, 0, 0, 0}
	entry := func(tag, typ uint16, count, value uint32) {
		b = le.AppendUint16(b, tag)
		b = le.AppendUint16(b, typ)
		b = le.AppendUint32(b, count)
		b = le.AppendUint32(b, value)
	}
	b = le.AppendUint16(b, 3)
	entry(0x010F, 2, 6, 50)
	entry(tagOrientation, 3, 1, uint32(orientation))
	entry(tagGPSIFD, 4, 1, 56)
	b = le.AppendUint32(b, 0)
	b = append(b, "Canon\x00"...)
	b = le.AppendUint16(b, 2)
	entry(0x0001, 2, 2, uint32('N'))
	entry(0x0002, 5, 3, 86)
	b = le.AppendUint32(b, 0)
	return append(b, gpsMarker...)
}

func strip(t *testing.T, in []byte) []byte {
	t.Helper()
	v, err := Strip(bytes.NewReader(in), int64(len(in)))
	if err != nil {
		t.Fatalf("Strip: %v", err)
	}
	if v == nil {
		t.Fatal("Strip returned no view")
	}
	out, err := io.ReadAll(v)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if int64(len(out)) != v.Size() {
		t.Fatalf("read %d bytes, Size %d", len(out), v.Size())
	}
	// Every window read after a seek matches the full output.
	for _, w := range [][2]int{{0, 1}, {1, 7}, {len(out) / 3, len(out) / 2}, {len(out) - 3, 3}} {
		if w[0] < 0 || w[0]+w[1] > len(out) {
			continue
		}
		if _, err := v.Seek(int64(w[0]), io.SeekStart); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, w[1])
		if _, err := io.ReadFull(v, got); err != nil {
			t.Fatalf("window %v: %v", w, err)
		}
		if !bytes.Equal(got, out[w[0]:w[0]+w[1]]) {
			t.Fatalf("window %v mismatch", w)
		}
	}
	if bytes.Contains(out, []byte("GPS")) {
		t.Fatalf("output still carries GPS bytes")
	}
	return out
}

func tinyImage() image.Image {
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for i := range img.Pix {
		img.Pix[i] = byte(i)
	}
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	return img
}

func jpegSegment(marker byte, body string) []byte {
	return append([]byte{0xFF, marker, byte((len(body) + 2) >> 8), byte(len(body) + 2)}, body...) //nolint:gosec // G115: test segments are short.
}

func TestStripJPEG(t *testing.T) {
	var enc bytes.Buffer
	if err := jpeg.Encode(&enc, tinyImage(), nil); err != nil {
		t.Fatal(err)
	}
	real := enc.Bytes()
	app0 := jpegSegment(0xE0, "JFIF\x00\x01\x01\x00\x00\x01\x00\x01\x00\x00")
	icc := jpegSegment(0xE2, "ICC_PROFILE\x00\x01\x01"+string(iccBytes()))
	var in []byte
	in = append(in, 0xFF, 0xD8)
	in = append(in, app0...)
	in = append(in, jpegSegment(0xE1, "Exif\x00\x00"+string(exifBlob(6)))...)
	in = append(in, jpegSegment(0xE1, "http://ns.adobe.com/xap/1.0/\x00<x>GPSXMP</x>")...)
	in = append(in, icc...)
	in = append(in, jpegSegment(0xED, "Photoshop 3.0\x00GPSIPTC")...)
	in = append(in, jpegSegment(0xFE, "GPS comment")...)
	in = append(in, real[2:]...)
	in = append(in, "MPF GPS trailing image"...)

	out := strip(t, in)

	var want []byte
	want = append(want, 0xFF, 0xD8)
	want = append(want, app0...)
	want = append(want, jpegSegment(0xE1, "Exif\x00\x00"+string(orientationTIFF(6)))...)
	want = append(want, icc...)
	want = append(want, real[2:]...)
	if !bytes.Equal(out, want) {
		t.Fatalf("stripped JPEG differs:\n got %x\nwant %x", out, want)
	}
	if _, err := jpeg.Decode(bytes.NewReader(out)); err != nil {
		t.Fatalf("stripped JPEG does not decode: %v", err)
	}
	if o := exifOrientation(out[2+len(app0)+4:]); o != 6 {
		t.Fatalf("orientation = %d, want 6", o)
	}
}

func TestStripJPEGDefaultOrientationAndProgressiveScans(t *testing.T) {
	var in []byte
	in = append(in, 0xFF, 0xD8)
	in = append(in, jpegSegment(0xE1, "Exif\x00\x00"+string(exifBlob(1)))...)
	in = append(in, jpegSegment(0xDB, "\x00Q")...)
	in = append(in, jpegSegment(0xDA, "\x01")...)
	in = append(in, 0x11, 0xFF, 0x00, 0x22, 0xFF, 0xD0, 0x33)
	in = append(in, jpegSegment(0xFE, "GPS between scans")...)
	in = append(in, jpegSegment(0xC4, "\x10H")...)
	in = append(in, jpegSegment(0xDA, "\x02")...)
	in = append(in, 0x44, 0xFF, 0xD9)

	out := strip(t, in)

	var want []byte
	want = append(want, 0xFF, 0xD8)
	want = append(want, jpegSegment(0xDB, "\x00Q")...)
	want = append(want, jpegSegment(0xDA, "\x01")...)
	want = append(want, 0x11, 0xFF, 0x00, 0x22, 0xFF, 0xD0, 0x33)
	want = append(want, jpegSegment(0xC4, "\x10H")...)
	want = append(want, jpegSegment(0xDA, "\x02")...)
	want = append(want, 0x44, 0xFF, 0xD9)
	if !bytes.Equal(out, want) {
		t.Fatalf("stripped JPEG differs:\n got %x\nwant %x", out, want)
	}
}

func pngWithChunks(t *testing.T, extra ...[]byte) []byte {
	t.Helper()
	var enc bytes.Buffer
	if err := png.Encode(&enc, tinyImage()); err != nil {
		t.Fatal(err)
	}
	raw := enc.Bytes()
	ihdrEnd := 8 + 12 + 13
	out := append([]byte{}, raw[:ihdrEnd]...)
	for _, c := range extra {
		out = append(out, c...)
	}
	return append(out, raw[ihdrEnd:]...)
}

func TestStripPNG(t *testing.T) {
	iccp := pngChunk("iCCP", []byte("prof\x00\x00ICCDATA"))
	in := pngWithChunks(t,
		iccp,
		pngChunk("eXIf", exifBlob(8)),
		pngChunk("tEXt", []byte("Comment\x00GPS text")),
		pngChunk("iTXt", []byte("XML:com.adobe.xmp\x00\x00\x00\x00\x00<x>GPS</x>")),
		pngChunk("tIME", []byte{7, 234, 11, 30, 12, 0, 0}),
	)
	in = append(in, "GPS after IEND"...)

	out := strip(t, in)

	want := pngWithChunks(t, iccp, pngChunk("eXIf", orientationTIFF(8)))
	if !bytes.Equal(out, want) {
		t.Fatalf("stripped PNG differs:\n got %x\nwant %x", out, want)
	}
	if _, err := png.Decode(bytes.NewReader(out)); err != nil {
		t.Fatalf("stripped PNG does not decode: %v", err)
	}
}

func riffChunk(fourcc string, data []byte) []byte {
	b := append([]byte(fourcc), binary.LittleEndian.AppendUint32(nil, uint32(len(data)))...) //nolint:gosec // G115: test chunks are short.
	b = append(b, data...)
	if len(data)%2 == 1 {
		b = append(b, 0)
	}
	return b
}

func webp(chunks ...[]byte) []byte {
	var body []byte
	for _, c := range chunks {
		body = append(body, c...)
	}
	b := append([]byte("RIFF"), binary.LittleEndian.AppendUint32(nil, uint32(4+len(body)))...) //nolint:gosec // G115: test files are small.
	return append(append(b, "WEBP"...), body...)
}

func TestStripWebP(t *testing.T) {
	vp8x := func(flags byte) []byte {
		return riffChunk("VP8X", []byte{flags, 0, 0, 0, 7, 0, 0, 7, 0, 0})
	}
	iccp := riffChunk("ICCP", []byte("icc!"))
	image := riffChunk("VP8L", []byte("vp8l1"))
	in := webp(vp8x(0x20|webpFlagEXIF|webpFlagXMP), iccp, image,
		riffChunk("EXIF", append([]byte("Exif\x00\x00"), exifBlob(3)...)),
		riffChunk("XMP ", []byte("<x>GPS</x>")))

	out := strip(t, in)

	want := webp(vp8x(0x20|webpFlagEXIF), iccp, image, riffChunk("EXIF", orientationTIFF(3)))
	if !bytes.Equal(out, want) {
		t.Fatalf("stripped WebP differs:\n got %x\nwant %x", out, want)
	}

	t.Run("default orientation clears the EXIF flag", func(t *testing.T) {
		in := webp(vp8x(webpFlagEXIF), image, riffChunk("EXIF", exifBlob(1)))
		out := strip(t, in)
		if want := webp(vp8x(0), image); !bytes.Equal(out, want) {
			t.Fatalf("got %x\nwant %x", out, want)
		}
	})
	t.Run("simple WebP is unchanged", func(t *testing.T) {
		in := webp(riffChunk("VP8 ", []byte("simple")))
		if out := strip(t, in); !bytes.Equal(out, in) {
			t.Fatalf("simple WebP changed")
		}
	})
}

func isoBox(typ string, payload ...[]byte) []byte {
	var body []byte
	for _, p := range payload {
		body = append(body, p...)
	}
	b := binary.BigEndian.AppendUint32(nil, uint32(8+len(body))) //nolint:gosec // G115: test boxes are small.
	return append(append(b, typ...), body...)
}

func infe(id uint16, itemType, contentType string) []byte {
	b := []byte{2, 0, 0, 0}
	b = binary.BigEndian.AppendUint16(b, id)
	b = append(b, 0, 0)
	b = append(b, itemType...)
	b = append(b, 0)
	if itemType == "mime" {
		b = append(b, contentType...)
		b = append(b, 0)
	}
	return isoBox("infe", b)
}

// heif builds ftyp + meta + mdat. The image (item 1) and the Exif blob
// (item 2) live in mdat; an XMP packet (item 3) lives in idat.
func heif() (file []byte, imageData, xmp []byte) {
	imageData = []byte("IMAGEDATA")
	exif := append([]byte{0, 0, 0, 6}, append([]byte("Exif\x00\x00"), exifBlob(1)...)...)
	xmp = []byte("<x:xmpmeta>GPSXMP</x:xmpmeta>")
	ftyp := isoBox("ftyp", []byte("heic\x00\x00\x00\x00mif1heic"))
	iinf := isoBox("iinf", []byte{0, 0, 0, 0, 0, 3},
		infe(1, "hvc1", ""), infe(2, "Exif", ""), infe(3, "mime", "application/rdf+xml"))
	idat := isoBox("idat", xmp)
	iloc := func(mdat uint32) []byte {
		b := []byte{1, 0, 0, 0, 0x44, 0x00, 0, 3}
		item := func(id, method uint16, off, n uint32) {
			b = binary.BigEndian.AppendUint16(b, id)
			b = binary.BigEndian.AppendUint16(b, method)
			b = append(b, 0, 0, 0, 1)
			b = binary.BigEndian.AppendUint32(b, off)
			b = binary.BigEndian.AppendUint32(b, n)
		}
		item(1, 0, mdat, uint32(len(imageData)))                   //nolint:gosec // G115: test payloads are small.
		item(2, 0, mdat+uint32(len(imageData)), uint32(len(exif))) //nolint:gosec // G115: test payloads are small.
		item(3, 1, 0, uint32(len(xmp)))                            //nolint:gosec // G115: test payloads are small.
		return isoBox("iloc", b)
	}
	metaLen := len(isoBox("meta", []byte{0, 0, 0, 0}, iinf, iloc(0), idat))
	mdatStart := uint32(len(ftyp) + metaLen + 8) //nolint:gosec // G115: test files are small.
	meta := isoBox("meta", []byte{0, 0, 0, 0}, iinf, iloc(mdatStart), idat)
	mdat := isoBox("mdat", imageData, exif)
	return append(append(ftyp, meta...), mdat...), imageData, xmp
}

func TestStripHEIF(t *testing.T) {
	in, imageData, xmp := heif()
	out := strip(t, in)
	if len(out) != len(in) {
		t.Fatalf("HEIF length changed: %d -> %d", len(in), len(out))
	}
	if !bytes.Contains(out, imageData) {
		t.Fatal("image data was touched")
	}
	if bytes.Contains(out, xmp) || bytes.Contains(out, []byte("Canon")) {
		t.Fatal("metadata item survived")
	}
}

func TestStripTIFF(t *testing.T) {
	in := exifBlob(1)
	out := strip(t, in)
	if len(out) != len(in) || !bytes.Contains(out, []byte("Canon\x00")) {
		t.Fatalf("TIFF lost non-location data")
	}
	if exifOrientation(out) != 1 {
		t.Fatal("IFD0 no longer parses")
	}
}

func TestStripTIFFDeepAndSensitiveTags(t *testing.T) {
	le := binary.LittleEndian
	type tiffTagSpec struct {
		tag   uint16
		typ   uint16
		count uint32
		data  []byte
		val   uint32 // used when data == nil
	}
	buildTIFF := func() []byte {
		var buf []byte
		buf = append(buf, 'I', 'I', 42, 0, 8, 0, 0, 0)
		writeIFD := func(ifdOff int, specs []tiffTagSpec) int {
			count := len(specs)
			if count > 65535 {
				t.Fatal("too many TIFF tags")
			}
			need := ifdOff + 2 + 12*len(specs) + 4
			for len(buf) < need {
				buf = append(buf, 0)
			}
			le.PutUint16(buf[ifdOff:], uint16(count)) //nolint:gosec // G115: a test directory holds a few entries
			dataOff := need
			for i, s := range specs {
				ent := ifdOff + 2 + 12*i
				le.PutUint16(buf[ent:], s.tag)
				le.PutUint16(buf[ent+2:], s.typ)
				le.PutUint32(buf[ent+4:], s.count)
				if s.data != nil {
					if len(s.data) <= 4 {
						copy(buf[ent+8:ent+12], s.data)
					} else {
						for len(buf) < dataOff+len(s.data) {
							buf = append(buf, 0)
						}
						le.PutUint32(buf[ent+8:], uint32(dataOff)) //nolint:gosec // G115: test buffer is small.
						copy(buf[dataOff:], s.data)
						dataOff += len(s.data)
					}
				} else {
					le.PutUint32(buf[ent+8:], s.val)
				}
			}
			return len(buf)
		}

		// Reserve space for IFD0 (13 entries = 2 + 156 + 4 = 162 bytes) + out-of-line data.
		// Write leaf IFDs first? Even simpler: compute offsets or place IFD0 at 8 and append sub-IFDs at known offsets.
		// Let's build IFDs in order with placeholders, then patch pointer values.
		ifd0Off := 8
		ifd0Specs := []tiffTagSpec{
			{0x0100, 4, 1, nil, 1024},                     // ImageWidth (keep)
			{0x010E, 2, 10, []byte("SENS-DESC\x00"), 0},   // ImageDescription
			{0x010F, 2, 6, []byte("Canon\x00"), 0},        // Make (keep)
			{0x0110, 2, 7, []byte("EOS R5\x00"), 0},       // Model (keep)
			{0x0112, 3, 1, nil, 6},                        // Orientation (keep)
			{0x0132, 2, 10, []byte("2026:01:01"), 0},      // DateTime
			{0x013B, 2, 12, []byte("SENS-ARTIST\x00"), 0}, // Artist
			{0x013C, 2, 10, []byte("SENS-HOST\x00"), 0},   // HostComputer
			{0x014A, 4, 2, make([]byte, 8), 0},            // SubIFDs (count=2, patched below)
			{0x02BC, 1, 12, []byte("SENS-XMP-01\x00"), 0}, // XMP
			{0x8298, 2, 10, []byte("SENS-COPY\x00"), 0},   // Copyright
			{0x83BB, 1, 12, []byte("SENS-IPTC-1\x00"), 0}, // IPTC
			{0x8769, 4, 1, nil, 0},                        // ExifIFD (patched below)
			{0xC62F, 2, 11, []byte("SENS-CAMSN\x00"), 0},  // CameraSerialNumber (DNG)
			{0xC634, 1, 12, []byte("SENS-DNGPRIV"), 0},    // DNGPrivateData
		}
		subIFDPtrPos := ifd0Off + 2 + 12*8 + 8
		exifPtrPos := ifd0Off + 2 + 12*12 + 8

		exifOff := writeIFD(ifd0Off, ifd0Specs)
		exifSpecs := []tiffTagSpec{
			{0x9003, 2, 10, []byte("SENS-DTO-1"), 0},      // DateTimeOriginal
			{0x9004, 2, 10, []byte("SENS-DTD-1"), 0},      // DateTimeDigitized
			{0x9010, 2, 6, []byte("+02:00"), 0},           // OffsetTime
			{0x9011, 2, 6, []byte("+03:00"), 0},           // OffsetTimeOriginal
			{0x9012, 2, 6, []byte("+04:00"), 0},           // OffsetTimeDigitized
			{0x927C, 7, 14, []byte("SENS-MAKERNOTE"), 0},  // MakerNote
			{0x9286, 7, 14, []byte("SENS-USERCOMM!"), 0},  // UserComment
			{0xA001, 3, 1, nil, 1},                        // ColorSpace (keep)
			{0xA005, 4, 1, nil, 0},                        // InteropIFD (patched below)
			{0xA430, 2, 11, []byte("SENS-OWNER\x00"), 0},  // CameraOwnerName
			{0xA431, 2, 12, []byte("SENS-BODYSN\x00"), 0}, // BodySerialNumber
			{0xA435, 2, 12, []byte("SENS-LENSSN\x00"), 0}, // LensSerialNumber
		}
		interopPtrPos := exifOff + 2 + 12*8 + 8

		interopOff := writeIFD(exifOff, exifSpecs)
		interopSpecs := []tiffTagSpec{
			{0x02BC, 1, 14, []byte("SENS-INTEROP-X"), 0},
		}
		sub0Off := writeIFD(interopOff, interopSpecs)
		sub0Specs := []tiffTagSpec{
			{0x927C, 7, 12, []byte("SENS-SUB0-MN"), 0},
			{0x8825, 4, 1, nil, 0}, // GPSIFD (patched below)
		}
		gpsPtrPos := sub0Off + 2 + 12*1 + 8
		gpsOff := writeIFD(sub0Off, sub0Specs)
		sub1Off := writeIFD(gpsOff, []tiffTagSpec{
			{0x0001, 2, 2, []byte("N\x00"), 0},
			{0x0002, 5, 3, []byte(gpsMarker), 0},
		})
		_ = writeIFD(sub1Off, []tiffTagSpec{
			{0x013B, 2, 12, []byte("SENS-SUB1-A\x00"), 0},
		})

		// Patch pointers.
		subArrOff := le.Uint32(buf[subIFDPtrPos:])
		le.PutUint32(buf[subArrOff:], uint32(sub0Off))        //nolint:gosec // G115: test offset.
		le.PutUint32(buf[subArrOff+4:], uint32(sub1Off))      //nolint:gosec // G115: test offset.
		le.PutUint32(buf[exifPtrPos:], uint32(exifOff))       //nolint:gosec // G115: test offset.
		le.PutUint32(buf[interopPtrPos:], uint32(interopOff)) //nolint:gosec // G115: test offset.
		le.PutUint32(buf[gpsPtrPos:], uint32(gpsOff))         //nolint:gosec // G115: test offset.
		return buf
	}

	in := buildTIFF()
	out := strip(t, in)
	if len(out) != len(in) {
		t.Fatalf("length changed: %d -> %d", len(in), len(out))
	}
	for _, keep := range []string{"Canon\x00", "EOS R5\x00"} {
		if !bytes.Contains(out, []byte(keep)) {
			t.Errorf("lost decoder-required tag %q", keep)
		}
	}
	if exifOrientation(out) != 6 {
		t.Errorf("orientation = %d, want 6", exifOrientation(out))
	}
	for _, sensitive := range []string{
		"SENS-", "2026:01:01", "+02:00", "+03:00", "+04:00", gpsMarker,
	} {
		if bytes.Contains(out, []byte(sensitive)) {
			t.Errorf("output still contains sensitive value %q", sensitive)
		}
	}

	t.Run("IFD cycle fails closed as malformed", func(t *testing.T) {
		// Build a minimal TIFF where ExifIFD points back to IFD0 (offset 8).
		b := []byte{'I', 'I', 42, 0, 8, 0, 0, 0}
		b = le.AppendUint16(b, 1)
		b = le.AppendUint16(b, tagExifIFD)
		b = le.AppendUint16(b, 4)
		b = le.AppendUint32(b, 1)
		b = le.AppendUint32(b, 8)
		b = le.AppendUint32(b, 0)
		if _, err := Strip(bytes.NewReader(b), int64(len(b))); !errors.Is(err, ErrMalformed) {
			t.Fatalf("cycle err = %v, want ErrMalformed", err)
		}
	})
}

func TestStripUnstrippableAndMalformed(t *testing.T) {
	cr3 := []byte{0, 0, 0, 16, 'f', 't', 'y', 'p', 'c', 'r', 'x', ' ', 0, 0, 0, 0}
	raf := []byte("FUJIFILMCCD-RAW 0201")
	mkv := []byte{0x1A, 0x45, 0xDF, 0xA3, 0x93, 0x42, 0x82, 0x88}
	avi := []byte("RIFF\x20\x00\x00\x00AVI LIST")
	trailingWebP := webp(riffChunk("VP8 ", []byte("simple")), riffChunk("EXIF", exifBlob(1)))

	for name, in := range map[string][]byte{
		"gif":           []byte("GIF89a GPS"),
		"bmp":           []byte("BM GPS"),
		"nil":           nil,
		"cr3":           cr3,
		"raf":           raf,
		"mkv":           mkv,
		"avi":           avi,
		"trailing webp": trailingWebP,
	} {
		v, err := Strip(bytes.NewReader(in), int64(len(in)))
		if v != nil || !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: got view=%v err=%v, want ErrUnsupported", name, v != nil, err)
		}
	}
	jpg := append([]byte{0xFF, 0xD8}, jpegSegment(0xE1, "Exif\x00\x00GPS")[:6]...)
	tif := []byte{'I', 'I', 42, 0, 0xFF, 0xFF, 0, 0}
	pngTrunc := append(append([]byte{}, pngSignature...), 0, 0, 0, 99, 'I', 'H', 'D', 'R')
	eoiLessJPG := append(append([]byte{0xFF, 0xD8}, jpegSegment(0xDB, "\x00Q")...), jpegSegment(0xDA, "\x01")...)
	eoiLessJPG = append(eoiLessJPG, 0x11, 0x22, 0x33)
	for name, in := range map[string][]byte{"jpeg": jpg, "eoi-less jpeg": eoiLessJPG, "tiff": tif, "png": pngTrunc} {
		if _, err := Strip(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: err = %v, want ErrMalformed", name, err)
		}
	}
}

func TestSeekerReaderAt(t *testing.T) {
	in := pngWithChunks(t, pngChunk("tEXt", []byte("a\x00GPS")))
	ra, size, err := NewSeekerReaderAt(bytes.NewReader(in))
	if err != nil || size != int64(len(in)) {
		t.Fatalf("size %d err %v", size, err)
	}
	v, err := Strip(ra, size)
	if err != nil || v == nil {
		t.Fatalf("Strip: %v", err)
	}
	out, err := io.ReadAll(v)
	if err != nil || bytes.Contains(out, []byte("GPS")) {
		t.Fatalf("read %v, GPS present %v", err, bytes.Contains(out, []byte("GPS")))
	}
}

type tiffTagSpec struct {
	tag uint16
	typ uint16
	raw []byte // inline if len<=4 bytes (with type size), else written out-of-line
	// For explicit inline/pointer entries (count + value already encoded):
	count    uint32
	valBytes uint32
	isPtr    bool
}

type appendByteOrder interface {
	binary.ByteOrder
	binary.AppendByteOrder
}

// buildTIFF builds a synthetic TIFF with caller-supplied IFDs at exact
// offsets so tests can construct nested ExifIFD/InteropIFD/SubIFDs/GPSIFD
// trees, cycles, and depth bombs.
func buildTIFF(bo appendByteOrder, build func(emitIFD func(entries []tiffTagSpec, next uint32) uint32, put func([]byte) uint32)) []byte {
	buf := make([]byte, 8)
	if bo == binary.BigEndian {
		copy(buf[0:4], []byte{'M', 'M', 0, 42})
	} else {
		copy(buf[0:4], []byte{'I', 'I', 42, 0})
	}
	put := func(data []byte) uint32 {
		off := uint32(len(buf)) //nolint:gosec // G115: test buffers are tiny.
		buf = append(buf, data...)
		return off
	}
	emitIFD := func(entries []tiffTagSpec, next uint32) uint32 {
		ifdOff := uint32(len(buf))                       //nolint:gosec // G115: test buffers are tiny.
		buf = bo.AppendUint16(buf, uint16(len(entries))) //nolint:gosec // G115: test IFDs are tiny.
		type patch struct {
			at   int
			data []byte
		}
		var patches []patch
		for _, e := range entries {
			buf = bo.AppendUint16(buf, e.tag)
			buf = bo.AppendUint16(buf, e.typ)
			if e.isPtr {
				buf = bo.AppendUint32(buf, e.count)
				buf = bo.AppendUint32(buf, e.valBytes)
				continue
			}
			cnt := e.count
			if cnt == 0 {
				unit := int64(1)
				if int(e.typ) < len(tiffTypeSize) && tiffTypeSize[e.typ] > 0 {
					unit = tiffTypeSize[e.typ]
				}
				cnt = uint32(int64(len(e.raw)) / unit) //nolint:gosec // G115: test values are small.
			}
			buf = bo.AppendUint32(buf, cnt)
			if len(e.raw) <= 4 {
				var inline [4]byte
				copy(inline[:], e.raw)
				buf = append(buf, inline[:]...)
			} else {
				patches = append(patches, patch{at: len(buf), data: e.raw})
				buf = bo.AppendUint32(buf, 0)
			}
		}
		buf = bo.AppendUint32(buf, next)
		for _, p := range patches {
			off := put(p.data)
			bo.PutUint32(buf[p.at:p.at+4], off)
		}
		return ifdOff
	}
	build(emitIFD, put)
	bo.PutUint32(buf[4:8], 8)
	return buf
}

func asciiEntry(tag uint16, val string) tiffTagSpec {
	return tiffTagSpec{tag: tag, typ: 2, raw: append([]byte(val), 0)}
}

func shortEntry(bo binary.ByteOrder, tag uint16, val uint16) tiffTagSpec {
	var b [2]byte
	bo.PutUint16(b[:], val)
	return tiffTagSpec{tag: tag, typ: 3, count: 1, raw: b[:]}
}

func ptrEntry(tag uint16, off uint32) tiffTagSpec {
	return tiffTagSpec{tag: tag, typ: 4, count: 1, valBytes: off, isPtr: true}
}

func TestStripTIFFNestedAndSensitiveTags(t *testing.T) {
	for _, tc := range []struct {
		name string
		bo   appendByteOrder
	}{
		{name: "little-endian", bo: binary.LittleEndian},
		{name: "big-endian", bo: binary.BigEndian},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bo := tc.bo
			// Build bottom-up by reserving placeholder pointers first and patching.
			var in []byte
			buf := make([]byte, 8)
			if bo == binary.BigEndian {
				copy(buf[0:4], []byte{'M', 'M', 0, 42})
			} else {
				copy(buf[0:4], []byte{'I', 'I', 42, 0})
			}
			put := func(data []byte) uint32 {
				off := uint32(len(buf)) //nolint:gosec // G115: test buffers are tiny.
				buf = append(buf, data...)
				return off
			}
			emit := func(entries []tiffTagSpec, next uint32) (uint32, map[uint16]int) {
				ifdOff := uint32(len(buf))                       //nolint:gosec // G115: test buffers are tiny.
				buf = bo.AppendUint16(buf, uint16(len(entries))) //nolint:gosec // G115: test IFDs are tiny.
				ptrs := map[uint16]int{}
				type patch struct {
					at   int
					data []byte
				}
				var patches []patch
				for _, e := range entries {
					buf = bo.AppendUint16(buf, e.tag)
					buf = bo.AppendUint16(buf, e.typ)
					if e.isPtr {
						buf = bo.AppendUint32(buf, e.count)
						ptrs[e.tag] = len(buf)
						buf = bo.AppendUint32(buf, e.valBytes)
						continue
					}
					cnt := e.count
					if cnt == 0 {
						unit := int64(1)
						if int(e.typ) < len(tiffTypeSize) && tiffTypeSize[e.typ] > 0 {
							unit = tiffTypeSize[e.typ]
						}
						cnt = uint32(int64(len(e.raw)) / unit) //nolint:gosec // G115: test values are small.
					}
					buf = bo.AppendUint32(buf, cnt)
					if len(e.raw) <= 4 {
						var inline [4]byte
						copy(inline[:], e.raw)
						buf = append(buf, inline[:]...)
					} else {
						patches = append(patches, patch{at: len(buf), data: e.raw})
						buf = bo.AppendUint32(buf, 0)
					}
				}
				buf = bo.AppendUint32(buf, next)
				for _, p := range patches {
					off := put(p.data)
					bo.PutUint32(buf[p.at:p.at+4], off)
				}
				return ifdOff, ptrs
			}

			ifd0Off, ifd0Ptrs := emit([]tiffTagSpec{
				shortEntry(bo, 0x0100, 4000),           // ImageWidth (keep)
				shortEntry(bo, 0x0101, 3000),           // ImageLength (keep)
				shortEntry(bo, 0x0106, 2),              // PhotometricInterpretation (keep)
				asciiEntry(0x010E, "SECRET-DESC"),      // ImageDescription
				asciiEntry(0x010F, "Nikon"),            // Make (keep)
				asciiEntry(0x0110, "Z8"),               // Model (keep)
				shortEntry(bo, tagOrientation, 6),      // Orientation (keep)
				asciiEntry(0x0131, "SECRET-SW"),        // Software
				asciiEntry(0x0132, "2026:12:25 12:00"), // DateTime
				asciiEntry(0x013B, "SECRET-ARTIST"),    // Artist
				asciiEntry(0x013C, "SECRET-HOST"),      // HostComputer
				{tag: tagSubIFDs, typ: 13, count: 2, isPtr: true},
				{tag: tagXMP, typ: 1, raw: []byte("SECRET-XMP-PACKET")},
				asciiEntry(0x8298, "SECRET-COPY"), // Copyright
				{tag: tagIPTC, typ: 1, raw: []byte("SECRET-IPTC-DATA")},
				ptrEntry(tagExifIFD, 0),
			}, 0)

			exifOff, exifPtrs := emit([]tiffTagSpec{
				asciiEntry(0x9003, "2026:12:25 11:00"), // DateTimeOriginal
				asciiEntry(0x9004, "2026:12:25 11:01"), // DateTimeDigitized
				asciiEntry(0x9010, "-08:00"),           // OffsetTime
				asciiEntry(0x9011, "-07:00"),           // OffsetTimeOriginal
				asciiEntry(0x9012, "-06:00"),           // OffsetTimeDigitized
				{tag: tagMakerNote, typ: 7, raw: []byte("SECRET-MAKERNOTE")},
				{tag: tagUserComment, typ: 7, raw: []byte("ASCII\x00\x00\x00SECRET-COMMENT")},
				asciiEntry(0x9290, "123"),   // SubSecTime (inline 4 bytes)
				asciiEntry(0x9291, "45678"), // SubSecTimeOriginal
				asciiEntry(0x9292, "78901"), // SubSecTimeDigitized
				shortEntry(bo, 0xA001, 1),   // ColorSpace (keep)
				ptrEntry(tagInteropIFD, 0),
				asciiEntry(0xA430, "SECRET-OWNER"),  // CameraOwnerName
				asciiEntry(0xA431, "SECRET-BODYSN"), // BodySerialNumber
				asciiEntry(0xA435, "SECRET-LENSSN"), // LensSerialNumber
			}, 0)

			interopOff, _ := emit([]tiffTagSpec{
				asciiEntry(0xA431, "SECRET-INTEROP-SN"),
				{tag: tagXMP, typ: 1, raw: []byte("SECRET-INTEROP-XMP")},
			}, 0)

			sub1Off, sub1Ptrs := emit([]tiffTagSpec{
				shortEntry(bo, 0x0100, 1000),
				asciiEntry(0x013B, "SECRET-SUB1-ART"),
				ptrEntry(tagGPSIFD, 0),
			}, 0)

			sub2Off, _ := emit([]tiffTagSpec{
				asciiEntry(0x010E, "SECRET-SUB2-DESC"),
				{tag: tagIPTC, typ: 1, raw: []byte("SECRET-SUB2-IPTC")},
			}, 0)

			gpsOff, _ := emit([]tiffTagSpec{
				asciiEntry(0x0001, "N"),
				asciiEntry(0x0002, "GPS-NESTED-LAT"),
			}, 0)
			gps2Off, _ := emit([]tiffTagSpec{
				asciiEntry(0x0004, "GPS-CHAIN-LON"),
			}, 0)
			// Patch gps1 next pointer to gps2.
			gps1NextAt := int(gpsOff) + 2 + 2*12
			bo.PutUint32(buf[gps1NextAt:gps1NextAt+4], gps2Off)

			subArr := bo.AppendUint32(bo.AppendUint32(nil, sub1Off), sub2Off)
			subArrOff := put(subArr)

			bo.PutUint32(buf[4:8], ifd0Off)
			bo.PutUint32(buf[ifd0Ptrs[tagSubIFDs]:ifd0Ptrs[tagSubIFDs]+4], subArrOff)
			bo.PutUint32(buf[ifd0Ptrs[tagExifIFD]:ifd0Ptrs[tagExifIFD]+4], exifOff)
			bo.PutUint32(buf[exifPtrs[tagInteropIFD]:exifPtrs[tagInteropIFD]+4], interopOff)
			bo.PutUint32(buf[sub1Ptrs[tagGPSIFD]:sub1Ptrs[tagGPSIFD]+4], gpsOff)
			in = buf

			out := strip(t, in)
			if len(out) != len(in) {
				t.Fatalf("TIFF length changed: %d -> %d", len(in), len(out))
			}
			for _, forbidden := range []string{
				"SECRET",
				"2026:12:25",
				"-08:00", "-07:00", "-06:00",
				"123", "45678", "78901",
				"GPS-NESTED-LAT", "GPS-CHAIN-LON",
			} {
				if bytes.Contains(out, []byte(forbidden)) {
					t.Errorf("output still contains %q", forbidden)
				}
			}
			for _, keep := range []string{"Nikon\x00", "Z8\x00"} {
				if !bytes.Contains(out, []byte(keep)) {
					t.Errorf("output lost retained tag %q", keep)
				}
			}
			if got := exifOrientation(out); got != 6 {
				t.Fatalf("orientation = %d, want 6", got)
			}
			// Geometry and color tags remain parseable at IFD0.
			tf, err := openTIFF(bytes.NewReader(out), 0, int64(len(out)))
			if err != nil {
				t.Fatal(err)
			}
			entries, _, _, err := tf.ifd(tf.ifd0)
			if err != nil {
				t.Fatal(err)
			}
			found := map[uint16]uint16{}
			for _, e := range entries {
				found[e.tag] = bo.Uint16(e.value[:2])
			}
			if found[0x0100] != 4000 || found[0x0101] != 3000 || found[0x0106] != 2 {
				t.Fatalf("geometry/color tags altered: %+v", found)
			}
		})
	}
}

func TestStripTIFFGuardsAndCycles(t *testing.T) {
	bo := binary.LittleEndian

	t.Run("ExifIFD cycle back to IFD0", func(t *testing.T) {
		in := buildTIFF(bo, func(emit func([]tiffTagSpec, uint32) uint32, _ func([]byte) uint32) {
			emit([]tiffTagSpec{ptrEntry(tagExifIFD, 8)}, 0)
		})
		if _, err := Strip(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrMalformed) {
			t.Fatalf("err = %v, want ErrMalformed", err)
		}
	})

	t.Run("SubIFD self-cycle", func(t *testing.T) {
		in := buildTIFF(bo, func(emit func([]tiffTagSpec, uint32) uint32, _ func([]byte) uint32) {
			emit([]tiffTagSpec{{tag: tagSubIFDs, typ: 4, count: 1, valBytes: 8, isPtr: true}}, 0)
		})
		if _, err := Strip(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrMalformed) {
			t.Fatalf("err = %v, want ErrMalformed", err)
		}
	})

	t.Run("GPSIFD cycle back to IFD0", func(t *testing.T) {
		in := buildTIFF(bo, func(emit func([]tiffTagSpec, uint32) uint32, _ func([]byte) uint32) {
			emit([]tiffTagSpec{ptrEntry(tagGPSIFD, 8)}, 0)
		})
		if _, err := Strip(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrMalformed) {
			t.Fatalf("err = %v, want ErrMalformed", err)
		}
	})

	t.Run("depth limit", func(t *testing.T) {
		buf := make([]byte, 8)
		copy(buf[0:4], []byte{'I', 'I', 42, 0})
		bo.PutUint32(buf[4:8], 8)
		// Chain maxIFDDepth+2 nested ExifIFDs.
		for i := 0; i < maxIFDDepth+2; i++ {
			off := uint32(len(buf)) //nolint:gosec // G115: tiny test buffer.
			next := off + 2 + 12 + 4
			if i == maxIFDDepth+1 {
				next = 0
			}
			buf = bo.AppendUint16(buf, 1)
			buf = bo.AppendUint16(buf, tagExifIFD)
			buf = bo.AppendUint16(buf, 4)
			buf = bo.AppendUint32(buf, 1)
			buf = bo.AppendUint32(buf, next)
			buf = bo.AppendUint32(buf, 0)
		}
		if _, err := Strip(bytes.NewReader(buf), int64(len(buf))); !errors.Is(err, ErrMalformed) {
			t.Fatalf("err = %v, want ErrMalformed", err)
		}
	})

	t.Run("bad SubIFDs type", func(t *testing.T) {
		in := buildTIFF(bo, func(emit func([]tiffTagSpec, uint32) uint32, _ func([]byte) uint32) {
			emit([]tiffTagSpec{{tag: tagSubIFDs, typ: 3, count: 1, valBytes: 8, isPtr: true}}, 0)
		})
		if _, err := Strip(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrMalformed) {
			t.Fatalf("err = %v, want ErrMalformed", err)
		}
	})

	t.Run("GPS pointer without a table", func(t *testing.T) {
		for _, gps := range []tiffTagSpec{
			ptrEntry(tagGPSIFD, 0),
			{tag: tagGPSIFD, typ: 4, count: 2, valBytes: 8, isPtr: true},
			{tag: tagGPSIFD, typ: 3, count: 1, valBytes: 8, isPtr: true},
		} {
			in := buildTIFF(bo, func(emit func([]tiffTagSpec, uint32) uint32, _ func([]byte) uint32) {
				emit([]tiffTagSpec{gps}, 0)
			})
			if _, err := Strip(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrMalformed) {
				t.Fatalf("%+v: err = %v, want ErrMalformed", gps, err)
			}
		}
	})

	t.Run("GPS pointer that claims no values", func(t *testing.T) {
		in := buildTIFF(bo, func(emit func([]tiffTagSpec, uint32) uint32, _ func([]byte) uint32) {
			emit([]tiffTagSpec{{tag: tagGPSIFD, typ: 4, count: 0, valBytes: 26, isPtr: true}}, 0)
			emit([]tiffTagSpec{asciiEntry(0x0002, "GPS-LAT")}, 0)
		})
		if out := strip(t, in); bytes.Contains(out, []byte("GPS-LAT")) {
			t.Fatal("location survived")
		}
	})

	t.Run("bad ExifIFD count", func(t *testing.T) {
		in := buildTIFF(bo, func(emit func([]tiffTagSpec, uint32) uint32, _ func([]byte) uint32) {
			emit([]tiffTagSpec{{tag: tagExifIFD, typ: 4, count: 2, valBytes: 8, isPtr: true}}, 0)
		})
		if _, err := Strip(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrMalformed) {
			t.Fatalf("err = %v, want ErrMalformed", err)
		}
	})
}

// TestStripTIFFDecodesPrimaryAndPreview builds a representative uncompressed
// RGB TIFF/RAW-shaped file with a real JPEG preview in SubIFD, MakerNote and
// serials in ExifIFD, and a GPS IFD. After stripping it verifies sensitive
// metadata is gone, the embedded JPEG preview still decodes cleanly with
// image/jpeg, and (when ffmpeg is installed) the primary TIFF pixels still
// decode identically through an independent decoder.
func TestStripTIFFDecodesPrimaryAndPreview(t *testing.T) {
	bo := binary.LittleEndian
	const w, h = 8, 8
	pixels := make([]byte, w*h*3)
	for y := range h {
		for x := range w {
			i := (y*w + x) * 3
			pixels[i] = byte(x * 32)   //nolint:gosec // G115: x is in 0..7, so x*32 fits in a byte.
			pixels[i+1] = byte(y * 32) //nolint:gosec // G115: y is in 0..7, so y*32 fits in a byte.
			pixels[i+2] = 128
		}
	}
	var previewBuf bytes.Buffer
	if err := jpeg.Encode(&previewBuf, tinyImage(), nil); err != nil {
		t.Fatal(err)
	}
	previewJPEG := previewBuf.Bytes()

	buf := make([]byte, 8)
	copy(buf[0:4], []byte{'I', 'I', 42, 0})
	put := func(data []byte) uint32 {
		off := uint32(len(buf)) //nolint:gosec // G115: tiny test buffer.
		buf = append(buf, data...)
		return off
	}
	pixelOff := put(pixels)
	previewOff := put(previewJPEG)
	emit := func(entries []tiffTagSpec, next uint32) (uint32, map[uint16]int) {
		ifdOff := uint32(len(buf))                       //nolint:gosec // G115: tiny test buffer.
		buf = bo.AppendUint16(buf, uint16(len(entries))) //nolint:gosec // G115: tiny test IFD.
		ptrs := map[uint16]int{}
		type patch struct {
			at   int
			data []byte
		}
		var patches []patch
		for _, e := range entries {
			buf = bo.AppendUint16(buf, e.tag)
			buf = bo.AppendUint16(buf, e.typ)
			if e.isPtr {
				buf = bo.AppendUint32(buf, e.count)
				ptrs[e.tag] = len(buf)
				buf = bo.AppendUint32(buf, e.valBytes)
				continue
			}
			cnt := e.count
			if cnt == 0 {
				unit := int64(1)
				if int(e.typ) < len(tiffTypeSize) && tiffTypeSize[e.typ] > 0 {
					unit = tiffTypeSize[e.typ]
				}
				cnt = uint32(int64(len(e.raw)) / unit) //nolint:gosec // G115: tiny test values.
			}
			buf = bo.AppendUint32(buf, cnt)
			if len(e.raw) <= 4 {
				var inline [4]byte
				copy(inline[:], e.raw)
				buf = append(buf, inline[:]...)
			} else {
				patches = append(patches, patch{at: len(buf), data: e.raw})
				buf = bo.AppendUint32(buf, 0)
			}
		}
		buf = bo.AppendUint32(buf, next)
		for _, p := range patches {
			bo.PutUint32(buf[p.at:p.at+4], put(p.data))
		}
		return ifdOff, ptrs
	}

	bps := bo.AppendUint16(bo.AppendUint16(bo.AppendUint16(nil, 8), 8), 8)
	ifd0Off, ifd0Ptrs := emit([]tiffTagSpec{
		shortEntry(bo, 0x0100, w),                 // ImageWidth
		shortEntry(bo, 0x0101, h),                 // ImageLength
		{tag: 0x0102, typ: 3, count: 3, raw: bps}, // BitsPerSample
		shortEntry(bo, 0x0103, 1),                 // Compression: uncompressed
		shortEntry(bo, 0x0106, 2),                 // PhotometricInterpretation: RGB
		asciiEntry(0x010F, "Canon"),               // Make (keep)
		asciiEntry(0x0110, "EOS R5"),              // Model (keep)
		ptrEntry(0x0111, pixelOff),                // StripOffsets
		shortEntry(bo, tagOrientation, 6),         // Orientation (keep)
		shortEntry(bo, 0x0115, 3),                 // SamplesPerPixel
		shortEntry(bo, 0x0116, h),                 // RowsPerStrip
		ptrEntry(0x0117, uint32(len(pixels))),     //nolint:gosec // G115: tiny test buffer.
		ptrEntry(tagSubIFDs, 0),
		ptrEntry(tagExifIFD, 0),
		ptrEntry(tagGPSIFD, 0),
	}, 0)
	subOff, _ := emit([]tiffTagSpec{
		shortEntry(bo, 0x0103, 6),                  // Compression: old JPEG preview
		ptrEntry(0x0201, previewOff),               // JPEGInterchangeFormat
		ptrEntry(0x0202, uint32(len(previewJPEG))), //nolint:gosec // G115: tiny test buffer.
		{tag: tagXMP, typ: 1, raw: []byte("SUB-XMP-SECRET")},
	}, 0)
	exifOff, _ := emit([]tiffTagSpec{
		asciiEntry(0x9003, "2026:12:25 12:00:00"),
		asciiEntry(0x9011, "-08:00"),
		{tag: tagMakerNote, typ: 7, raw: []byte("SECRET-MAKERNOTE-PAYLOAD")},
		asciiEntry(0xA431, "SECRET-BODY-SERIAL"),
	}, 0)
	gpsOff, _ := emit([]tiffTagSpec{
		asciiEntry(0x0001, "N"),
		asciiEntry(0x0002, "GPS-RAW-LAT"),
	}, 0)

	bo.PutUint32(buf[4:8], ifd0Off)
	bo.PutUint32(buf[ifd0Ptrs[tagSubIFDs]:ifd0Ptrs[tagSubIFDs]+4], subOff)
	bo.PutUint32(buf[ifd0Ptrs[tagExifIFD]:ifd0Ptrs[tagExifIFD]+4], exifOff)
	bo.PutUint32(buf[ifd0Ptrs[tagGPSIFD]:ifd0Ptrs[tagGPSIFD]+4], gpsOff)

	out := strip(t, buf)
	for _, secret := range []string{"SECRET", "2026:12:25", "-08:00", "SUB-XMP", "GPS-RAW"} {
		if bytes.Contains(out, []byte(secret)) {
			t.Errorf("stripped TIFF retained %q", secret)
		}
	}
	// Independently decode the embedded JPEG preview bytes from the stripped file.
	gotPreview := out[previewOff : int(previewOff)+len(previewJPEG)]
	img, err := jpeg.Decode(bytes.NewReader(gotPreview))
	if err != nil {
		t.Fatalf("embedded SubIFD JPEG preview failed to decode: %v", err)
	}
	if b := img.Bounds(); b.Dx() != w || b.Dy() != h {
		t.Fatalf("decoded preview size = %v, want %dx%d", b, w, h)
	}
	// Confirm primary pixel strip bytes are intact at their original offset.
	if !bytes.Equal(out[pixelOff:int(pixelOff)+len(pixels)], pixels) {
		t.Fatal("primary TIFF pixel strip altered")
	}
	// Independently decode both original and stripped TIFFs through ffmpeg when available.
	if ff, err := exec.LookPath("ffmpeg"); err == nil {
		decodeTIFF := func(name string, data []byte) []byte {
			tmp := filepath.Join(t.TempDir(), name)
			if err := os.WriteFile(tmp, data, 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), ff, "-v", "error", "-i", tmp, "-f", "rawvideo", "-pix_fmt", "rgb24", "-") //nolint:gosec // G204: invokes ffmpeg discovered on PATH with a test temp file.
			decoded, err := cmd.Output()
			if err != nil {
				t.Fatalf("ffmpeg failed to decode %s: %v", name, err)
			}
			return decoded
		}
		origDecoded := decodeTIFF("orig.tif", buf)
		strippedDecoded := decodeTIFF("stripped.tif", out)
		if len(strippedDecoded) != len(pixels) || !bytes.Equal(strippedDecoded, origDecoded) {
			t.Fatalf("ffmpeg decoded pixels mismatch: stripped %d bytes, orig %d bytes", len(strippedDecoded), len(origDecoded))
		}
	}
}

func TestStripJPEGRejectsMissingEOIAndDropsGainMap(t *testing.T) {
	t.Run("EOI-less scan fails closed", func(t *testing.T) {
		in := append([]byte{0xFF, 0xD8}, jpegSegment(0xDB, "\x00Q")...)
		in = append(in, jpegSegment(0xDA, "\x01")...)
		in = append(in, 0x11, 0x22, 0x33)
		if _, err := Strip(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrMalformed) {
			t.Fatalf("err = %v, want ErrMalformed", err)
		}
	})

	t.Run("EOI-less scan ending on 0xFF fails closed", func(t *testing.T) {
		in := append([]byte{0xFF, 0xD8}, jpegSegment(0xDA, "\x01")...)
		in = append(in, 0x11, 0xFF)
		if _, err := Strip(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrMalformed) {
			t.Fatalf("err = %v, want ErrMalformed", err)
		}
	})

	t.Run("UltraHDR gain map and MPF dropped", func(t *testing.T) {
		var enc bytes.Buffer
		if err := jpeg.Encode(&enc, tinyImage(), nil); err != nil {
			t.Fatal(err)
		}
		real := enc.Bytes()
		icc := jpegSegment(0xE2, "ICC_PROFILE\x00\x01\x01"+string(iccBytes()))
		var in []byte
		in = append(in, 0xFF, 0xD8)
		in = append(in, jpegSegment(0xE1, "http://ns.adobe.com/xap/1.0/\x00<hdrgm:Version>1.0</hdrgm:Version>")...)
		in = append(in, icc...)
		in = append(in, jpegSegment(0xE2, "MPF\x00GAINMAP_INDEX")...)
		in = append(in, real[2:]...)
		in = append(in, 0xFF, 0xD8)
		in = append(in, "GAINMAP_SECONDARY_JPEG_GPS"...)
		in = append(in, 0xFF, 0xD9)

		out := strip(t, in)
		want := append(append([]byte{0xFF, 0xD8}, icc...), real[2:]...)
		if !bytes.Equal(out, want) {
			t.Fatalf("stripped UltraHDR JPEG differs:\n got %x\nwant %x", out, want)
		}
		for _, drop := range []string{"hdrgm", "MPF", "GAINMAP"} {
			if bytes.Contains(out, []byte(drop)) {
				t.Errorf("output retained %q", drop)
			}
		}
	})
}

func TestStripWebPRejectsTrailingAndMalformed(t *testing.T) {
	t.Run("non-VP8X with trailing EXIF fails closed", func(t *testing.T) {
		in := webp(riffChunk("VP8 ", []byte("simple")), riffChunk("EXIF", exifBlob(1)))
		if _, err := Strip(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("err = %v, want ErrUnsupported", err)
		}
	})

	t.Run("non-VP8X VP8L with trailing bytes past RIFF fails closed", func(t *testing.T) {
		in := append(webp(riffChunk("VP8L", []byte("simple"))), []byte("GPS-TRAILING")...)
		if _, err := Strip(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("err = %v, want ErrUnsupported", err)
		}
	})

	t.Run("unexpected first chunk fails closed", func(t *testing.T) {
		in := webp(riffChunk("EXIF", exifBlob(1)))
		if _, err := Strip(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrMalformed) {
			t.Fatalf("err = %v, want ErrMalformed", err)
		}
	})

	t.Run("riff size smaller than header fails closed", func(t *testing.T) {
		in := []byte{'R', 'I', 'F', 'F', 2, 0, 0, 0, 'W', 'E', 'B', 'P'}
		if _, err := Strip(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrMalformed) {
			t.Fatalf("err = %v, want ErrMalformed", err)
		}
	})

	t.Run("duplicate EXIF chunks emit only one orientation block", func(t *testing.T) {
		vp8x := riffChunk("VP8X", []byte{webpFlagEXIF, 0, 0, 0, 7, 0, 0, 7, 0, 0})
		img := riffChunk("VP8L", []byte("vp8l1"))
		in := webp(vp8x, img, riffChunk("EXIF", exifBlob(6)), riffChunk("EXIF", exifBlob(8)))
		out := strip(t, in)
		want := webp(vp8x, img, riffChunk("EXIF", orientationTIFF(6)))
		if !bytes.Equal(out, want) {
			t.Fatalf("got %x\nwant %x", out, want)
		}
	})
}
