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
	icc := jpegSegment(0xE2, "ICC_PROFILE\x00\x01\x01ICCDATA")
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
	eoiLessJPG := append(append([]byte{0xFF, 0xD8}, jpegSegment(0xDB, "\x00Q")...), jpegSegment(0xDA, "\x01")...)
	eoiLessJPG = append(eoiLessJPG, 0x11, 0x22, 0x33)
	trailingWebP := webp(riffChunk("VP8 ", []byte("simple")), riffChunk("EXIF", exifBlob(1)))

	for name, in := range map[string][]byte{
		"gif":           []byte("GIF89a GPS"),
		"bmp":           []byte("BM GPS"),
		"nil":           nil,
		"cr3":           cr3,
		"raf":           raf,
		"mkv":           mkv,
		"avi":           avi,
		"eoi-less jpeg": eoiLessJPG,
		"trailing webp": trailingWebP,
	} {
		v, err := Strip(bytes.NewReader(in), int64(len(in)))
		if v != nil || !errors.Is(err, ErrUnstrippable) {
			t.Errorf("%s: got view=%v err=%v, want ErrUnstrippable", name, v != nil, err)
		}
	}
	jpg := append([]byte{0xFF, 0xD8}, jpegSegment(0xE1, "Exif\x00\x00GPS")[:6]...)
	tif := []byte{'I', 'I', 42, 0, 0xFF, 0xFF, 0, 0}
	pngTrunc := append(append([]byte{}, pngSignature...), 0, 0, 0, 99, 'I', 'H', 'D', 'R')
	for name, in := range map[string][]byte{"jpeg": jpg, "tiff": tif, "png": pngTrunc} {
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
