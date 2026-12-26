package photometa

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
)

// iccBytes is a colour profile with a real header.
func iccBytes() []byte {
	b := make([]byte, 132)
	copy(b[36:], "acsp")
	return b
}

// TestUnlistedTagsAreBlanked: a tag that is not known to be needed goes,
// whatever type it claims, in every table.
func TestUnlistedTagsAreBlanked(t *testing.T) {
	bigger := bytes.Repeat(secret, 4)
	for _, tag := range []uint16{0xFE99, 0xC519, 0xC51B, 0xCD44, 0x82A7, 0xC47B} {
		for _, typ := range []uint16{0, 1, 2, 3, 4, 5, 6, 7, 9, 10, 12, 14, 16, 99, 129, 0xFFFF} {
			for _, parent := range []uint16{0, tagExifIFD, tagInteropIFD, tagSubIFDs, 0xFE00, tagDNGPrivateData} {
				t.Run(fmt.Sprintf("%#x type %d in %#x", tag, typ, parent), func(t *testing.T) {
					in := tiffFileOf(func(put func([]byte) uint32) []tiffTagSpec {
						secretEntry := []tiffTagSpec{{tag: tag, typ: typ, raw: bigger}}
						switch parent {
						case 0:
							return secretEntry
						case tagDNGPrivateData:
							return []tiffTagSpec{{tag: parent, typ: 1, raw: be32(putIFD(put, secretEntry))}}
						}
						return []tiffTagSpec{long(parent, putIFD(put, secretEntry))}
					})
					if out := strip(t, in); leaks(out) {
						t.Fatal("the secret survived")
					}
				})
			}
		}
	}

	// A whole TIFF inside a value, as Hasselblad keeps one, and a pointer to one.
	inner := tiffFileOf(func(func([]byte) uint32) []tiffTagSpec { return []tiffTagSpec{{tag: 0xA431, typ: 2, raw: secret}} })
	out := strip(t, tiffFileOf(func(func([]byte) uint32) []tiffTagSpec { return []tiffTagSpec{{tag: 0xC51B, typ: 7, raw: inner}} }))
	if leaks(out) {
		t.Fatal("the nested file survived")
	}
	var at uint32
	out = strip(t, tiffFileOf(func(put func([]byte) uint32) []tiffTagSpec {
		at = put(inner)
		return []tiffTagSpec{long(0xFE99, at)}
	}))
	if bytes.Contains(out, cat([]byte{0xFE, 0x99, 0, 4, 0, 0, 0, 1}, be32(at))) {
		t.Fatal("the pointer to the nested file survived")
	}
	// Kept tags do not smuggle another kind of value.
	for _, spec := range []tiffTagSpec{{tag: 0x0106, typ: 7, raw: secret}, {tag: 0x829A, typ: 2, raw: secret}, {tag: 0x9000, typ: 99, raw: secret}} {
		if out := strip(t, tiffFileOf(func(func([]byte) uint32) []tiffTagSpec { return []tiffTagSpec{spec} })); leaks(out) {
			t.Fatalf("the secret survived in %#x as type %d", spec.tag, spec.typ)
		}
	}
	// A value that starts in the file and runs out of it is not guessed at.
	cut := tiffFileOf(func(func([]byte) uint32) []tiffTagSpec {
		return []tiffTagSpec{{tag: 0xFE99, typ: 7, count: 1 << 20, isPtr: true, valBytes: 8}}
	})
	if _, err := stripStillBytes(cut); !errors.Is(err, ErrMalformed) {
		t.Fatalf("err = %v, want ErrMalformed", err)
	}
}

// TestColourAndDecoderTagsStay lists what a renderer or RAW decoder would miss.
func TestColourAndDecoderTagsStay(t *testing.T) {
	in := tiffFileOf(func(func([]byte) uint32) []tiffTagSpec {
		rationals := bytes.Repeat(be32(1, 3), 9)
		return []tiffTagSpec{
			{tag: 0x8773, typ: 7, raw: iccBytes()},
			{tag: 0x828E, typ: 1, raw: []byte{0, 1, 1, 2}},
			{tag: 0x9000, typ: 7, raw: []byte("0232")},
			{tag: 0xC612, typ: 1, raw: []byte{1, 6, 0, 0}},
			{tag: 0xC614, typ: 2, raw: []byte("Camera Model")},
			{tag: 0xC621, typ: 10, raw: rationals}, // ColorMatrix1
			{tag: 0xC628, typ: 5, raw: rationals},  // AsShotNeutral
			{tag: 0xC65A, typ: 3, raw: []byte{0, 17}},
			{tag: 0xC740, typ: 7, raw: []byte("OPCODES1")},
			{tag: 0xC6FC, typ: 11, raw: rationals},
			{tag: 0xCD31, typ: 3, raw: []byte{0, 21}}, // CalibrationIlluminant3
			{tag: 0xCD33, typ: 10, raw: rationals},
			{tag: 0xC640, typ: 3, raw: []byte{0, 2, 7, 0, 7, 8}},
			{tag: 0x7313, typ: 8, raw: []byte{8, 0, 4, 0, 4, 0, 6, 0}},
		}
	})
	if out := strip(t, in); !bytes.Equal(out, in) {
		t.Fatal("a value that decoding needs was changed")
	}
	rw2 := tiffFileOf(func(func([]byte) uint32) []tiffTagSpec {
		return []tiffTagSpec{{tag: 0x0002, typ: 3, raw: []byte{0x15, 0}}, {tag: 0x0013, typ: 7, raw: []byte("WB-INFO-KEEP")}, long(0x0118, 8), {tag: 0x0119, typ: 7, raw: []byte("DISTORTION")}}
	})
	rw2[3] = 0x55
	if out := strip(t, rw2); !bytes.Equal(out, rw2) {
		t.Fatal("a Panasonic sensor value was changed")
	}
}

// TestStripWithoutLengthIsCleaned: readers may read on past a strip or tile that
// claims to be empty.
func TestStripWithoutLengthIsCleaned(t *testing.T) {
	for _, sub := range []uint32{0, 1} {
		out := strip(t, tiffFileOf(func(put func([]byte) uint32) []tiffTagSpec {
			j := cat([]byte{0xFF, 0xD8}, jpegSegment(0xFE, string(secret)), encodedJPEG(t)[2:])
			return []tiffTagSpec{long(0x00FE, sub), long(0x0103, 7), long(0x0111, put(j)), long(0x0117, 0)}
		}))
		if leaks(out) {
			t.Fatal("the secret survived")
		}
	}
}

// TestJPEGSegmentsKeepOnlyTheirFields: what follows the fields of a segment, and
// a colour profile that is none, can hold anything.
func TestJPEGSegmentsKeepOnlyTheirFields(t *testing.T) {
	plain := encodedJPEG(t)
	sof := bytes.Index(plain, []byte{0xFF, 0xC0})
	length := int(plain[sof+3])
	longSOF := cat(plain[:sof], jpegSegment(0xC0, string(plain[sof+4:sof+2+length])+string(secret)), plain[sof+2+length:])
	profile := string(iccBytes())
	cases := map[string][]byte{
		"DRI": jpegSegment(0xDD, "\x00\x00"+string(secret)),
		"DNL": jpegSegment(0xDC, "\x00\x08"+string(secret)),
		"DHP": jpegSegment(0xDE, "\x08\x00\x08\x00\x08\x01\x01\x11\x00"+string(secret)),
		"EXP": jpegSegment(0xDF, "\x11"+string(secret)),
		"F7":  jpegSegment(0xF7, "\x08\x00\x08\x00\x08\x01\x01\x11\x00"+string(secret)),
		"F8":  jpegSegment(0xF8, "\x01\x00\xFF\x00\x01\x00\x02\x00\x03\x00\x40"+string(secret)),
		"DQT": jpegSegment(0xDB, "\x03"+string(bytes.Repeat([]byte{1}, 64))+string(secret)),
		"DHT": jpegSegment(0xC4, "\x03\x01"+string(make([]byte, 15))+"\x05"+string(secret)),

		"profile without a header":     jpegSegment(0xE2, "ICC_PROFILE\x00\x01\x01"+string(secret)),
		"profile without a beginning":  jpegSegment(0xE2, "ICC_PROFILE\x00\x02\x02"+string(secret)),
		"profile with a spare chunk":   cat(jpegSegment(0xE2, "ICC_PROFILE\x00\x01\x01"+profile), jpegSegment(0xE2, "ICC_PROFILE\x00\x02\x01"+string(secret))),
		"profile with a chunk twice":   cat(jpegSegment(0xE2, "ICC_PROFILE\x00\x01\x02"+profile), jpegSegment(0xE2, "ICC_PROFILE\x00\x01\x02"+profile+string(secret))),
		"profile with another's chunk": cat(jpegSegment(0xE2, "ICC_PROFILE\x00\x01\x02"+profile), jpegSegment(0xE2, "ICC_PROFILE\x00\x02\x03"+string(secret))),
	}
	files := map[string][]byte{"SOF": longSOF}
	for name, segment := range cases {
		files[name] = cat(plain[:2], segment, plain[2:])
	}
	for name, in := range files {
		t.Run(name, func(t *testing.T) {
			if !leaks(in) {
				t.Fatal("the fixture does not hold the secret")
			}
			if leaks(strip(t, in)) {
				t.Error("the secret survived in the photo")
			}
			raw := tiffFileOf(func(put func([]byte) uint32) []tiffTagSpec {
				return []tiffTagSpec{long(0x0201, put(in)), long(0x0202, size32(len(in)))}
			})
			if leaks(strip(t, raw)) {
				t.Error("the secret survived in a preview")
			}
		})
	}
	whole := cat(plain[:2], jpegSegment(0xE2, "ICC_PROFILE\x00\x01\x02"+profile), jpegSegment(0xE2, "ICC_PROFILE\x00\x02\x02rest"),
		jpegSegment(0xDD, "\x00\x00"), plain[2:])
	if out := strip(t, whole); !bytes.Equal(out, whole) {
		t.Error("a whole colour profile or the tables were changed")
	}
}

// TestHEIFMetadataOverPicture: a metadata item that shares bytes with a picture
// must not blank it, nor keep the shared bytes.
func TestHEIFMetadataOverPicture(t *testing.T) {
	build := func(exifOff, exifLen, tail int) []byte {
		ftyp := isoBox("ftyp", []byte("heic\x00\x00\x00\x00mif1heic"))
		picture := []byte("PICTURE-BYTES-KEEP")
		var metaBox []byte
		for range 2 { // the second time with the real offset
			at := len(ftyp) + len(metaBox) + 8
			iloc := cat([]byte{0, 0, 0, 0, 0x44, 0, 0, 2},
				[]byte{0, 1, 0, 0, 0, 1}, be32(size32(at), size32(len(picture))),
				[]byte{0, 2, 0, 0, 0, 1}, be32(size32(at+exifOff), size32(exifLen)))
			metaBox = fullBox("meta", fullBox("pitm", []byte{0, 1}),
				isoBox("iinf", []byte{0, 0, 0, 0, 0, 2}, infe(1, "hvc1", ""), infe(2, "Exif", "")), isoBox("iloc", iloc))
		}
		return cat(ftyp, metaBox, isoBox("mdat", picture, secret, make([]byte, tail)), isoBox("free", []byte("AFTER")))
	}
	for name, in := range map[string][]byte{
		"at the picture, open": build(0, 0, 0),
		"inside the picture":   build(5, 4, 0),
		"past the media data":  build(18, len(secret)+10, 0),
		"before it":            build(-20, 10, 0),
	} {
		if _, err := stripStillBytes(in); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: err = %v, want ErrUnsupported", name, err)
		}
	}
	for name, in := range map[string][]byte{"open": build(18, 0, 7), "exact": build(18, len(secret), 7)} {
		out, err := stripStillBytes(in)
		if err != nil || leaks(out) || !bytes.Contains(out, []byte("PICTURE-BYTES-KEEP")) {
			t.Errorf("%s: err = %v, leaks %v", name, err, leaks(out))
		}
	}
}

// TestSphericalAndSpatialLayoutStays: without these boxes a player shows a flat,
// warped or doubled picture.
func TestSphericalAndSpatialLayoutStays(t *testing.T) {
	layout := func(source, extra []byte) []byte {
		return cat(
			fullBox("st3d", []byte{1}),
			isoBox("sv3d", isoBox("svhd", make([]byte, 4), source),
				isoBox("proj", fullBox("prhd", be32(1, 2, 3)), fullBox("equi", be32(1, 2, 3, 4)), fullBox("cbmp", be32(0, 0)), fullBox("mshp", be32(9), []byte("raw mesh")), extra), extra),
			isoBox("vexu",
				isoBox("eyes", fullBox("stri", []byte{3}), fullBox("hero", []byte{1}), isoBox("cams", fullBox("blin", be32(19240)), extra), isoBox("cmfy", fullBox("dadj", be32(200)), extra), extra),
				isoBox("proj", fullBox("prji", []byte("rect"))), isoBox("pack", fullBox("pkin", []byte("side")), extra), extra),
			isoBox("hfov", be32(63400)), isoBox("almo", be32(0, 1)))
	}
	clip := func(boxes []byte) []byte {
		return mp4(isoBox("moov", movieTrackSpec{id: 1, handler: "vide", entry: videoEntry(nil, boxes)}.box()))
	}
	whole := layout([]byte{0}, nil)
	in := clip(whole)
	if out, err := stripMovieBytes(in); err != nil || !bytes.Contains(out, whole) {
		t.Fatalf("the layout was changed: %v", err)
	}
	out, err := stripMovieBytes(clip(layout(append(bytes.Clone(secret), 0), isoBox("ABCD", secret))))
	if err != nil || leaks(out) || bytes.Contains(out, []byte("ABCD")) || !bytes.Contains(out, []byte("raw mesh")) {
		t.Fatalf("leaks %v, err %v", leaks(out), err)
	}
}

// TestPanasonicRawFormat8Stays: the tables and tiles of the GH6 and later.
func TestPanasonicRawFormat8Stays(t *testing.T) {
	block := func(n int) []byte { return bytes.Repeat([]byte{0, 12, 7}, n)[:n] }
	specs := []tiffTagSpec{{tag: 0x002D, typ: 3, raw: []byte{8, 0}}, long(0x0037, 100)}
	for tag := uint16(0x3B); tag <= 0x3F; tag++ {
		specs = append(specs, tiffTagSpec{tag: tag, typ: 3, raw: []byte{1, 2}})
	}
	specs = append(specs, tiffTagSpec{tag: 0x42, typ: 3, raw: []byte{2, 0}}, tiffTagSpec{tag: 0x43, typ: 3, raw: []byte{1, 0}})
	blocks := map[uint16]int{0x39: 26, 0x3A: 26, 0x40: 70, 0x41: 36, 0x44: 50, 0x45: 50, 0x46: 50, 0x47: 26, 0x48: 26}
	for tag, n := range blocks {
		specs = append(specs, tiffTagSpec{tag: tag, typ: 7, raw: block(n)})
	}
	rw2 := tiffFileOf(func(func([]byte) uint32) []tiffTagSpec { return specs })
	rw2[3] = 0x55
	if out := strip(t, rw2); !bytes.Equal(out, rw2) {
		t.Fatal("a value that decoding needs was changed")
	}
	for tag, n := range blocks {
		long := tiffFileOf(func(func([]byte) uint32) []tiffTagSpec {
			return []tiffTagSpec{{tag: tag, typ: 7, raw: cat(block(n), secret)}}
		})
		long[3] = 0x55
		if leaks(strip(t, long)) {
			t.Errorf("the secret survived behind %#x", tag)
		}
	}
}

// TestFixedValuesAreCut: where the format says how long a value is, or how it
// opens, nothing else fits in.
func TestFixedValuesAreCut(t *testing.T) {
	for _, tag := range []uint16{0x9000, 0x9101, 0xA000, 0xA300, 0xA301, 0xC612, 0xC613, 0xC616, 0xC71C, 0xC7A7, 0xCD47} {
		head := bytes.Repeat([]byte{1}, int(longestValues[tag]))
		out := strip(t, tiffFileOf(func(func([]byte) uint32) []tiffTagSpec {
			return []tiffTagSpec{{tag: tag, typ: 7, raw: cat(head, secret)}}
		}))
		if leaks(out) || !bytes.Contains(out, cat(head, make([]byte, len(secret)))) {
			t.Errorf("%#x was not cut to its length", tag)
		}
	}
	for _, spec := range []tiffTagSpec{
		{tag: 0x8773, typ: 7, raw: bytes.Repeat(secret, 10)}, {tag: 0x8773, typ: 7, raw: secret},
		{tag: 0xC68F, typ: 7, raw: bytes.Repeat(secret, 10)}, {tag: 0xC691, typ: 7, raw: bytes.Repeat(secret, 10)},
		{tag: 0xC692, typ: 7, raw: secret}, {tag: 0xC615, typ: 2, raw: secret}, {tag: 0xC6F6, typ: 2, raw: secret},
		{tag: 0xC6F8, typ: 2, raw: secret}, {tag: 0x8824, typ: 2, raw: secret}, {tag: 0xD11F, typ: 7, raw: secret},
	} {
		if leaks(strip(t, tiffFileOf(func(func([]byte) uint32) []tiffTagSpec { return []tiffTagSpec{spec} }))) {
			t.Errorf("the secret survived in %#x", spec.tag)
		}
	}
	kept := tiffFileOf(func(func([]byte) uint32) []tiffTagSpec {
		return []tiffTagSpec{
			{tag: 0x8773, typ: 7, raw: iccBytes()}, {tag: 0xC68F, typ: 7, raw: iccBytes()}, {tag: 0xC691, typ: 7, raw: iccBytes()},
			{tag: 0xC692, typ: 10, raw: be32(1, 1)}, {tag: 0xCD37, typ: 7, raw: bytes.Repeat([]byte{0, 9}, 20)},
			{tag: 0x9000, typ: 7, raw: []byte("0232")}, {tag: 0xA301, typ: 7, raw: []byte{1}},
			{tag: 0x7039, typ: 10, raw: be32(1, 2, 3, 4, 5, 6)}, {tag: 0x9218, typ: 10, raw: be32(1, 2, 3, 4)},
		}
	})
	if out := strip(t, kept); !bytes.Equal(out, kept) {
		t.Error("a value that rendering needs was changed")
	}
}

// TestSonyA100Passes: its SubIFDs tag is the place of the raw data.
func TestSonyA100Passes(t *testing.T) {
	build := func(data func(put func([]byte) uint32) uint32) []byte {
		return tiffFileOf(func(put func([]byte) uint32) []tiffTagSpec {
			return []tiffTagSpec{{tag: 0x010F, typ: 2, raw: []byte("SONY\x00")}, {tag: 0x0110, typ: 2, raw: []byte("DSLR-A100\x00")}, long(0x014A, data(put))}
		})
	}
	raw := build(func(put func([]byte) uint32) uint32 { return put(bytes.Repeat([]byte{0xC3, 0x5A, 0x91}, 500)) })
	if out := strip(t, raw); !bytes.Equal(out, raw) {
		t.Error("the raw data or its place was changed")
	}
	for name, in := range map[string][]byte{
		// An export of such a picture can have real tables there.
		"table": build(func(put func([]byte) uint32) uint32 {
			return putIFD(put, []tiffTagSpec{{tag: 0x013B, typ: 2, raw: secret}})
		}),
		"JPEG": build(func(put func([]byte) uint32) uint32 {
			return put(cat([]byte{0xFF, 0xD8}, jpegSegment(0xFE, string(secret)), encodedJPEG(t)[2:]))
		}),
	} {
		if leaks(strip(t, in)) {
			t.Errorf("the secret survived in the %s", name)
		}
	}
}

// TestTilesInOtherFormats: a strip or tile can be an image file with metadata.
func TestTilesInOtherFormats(t *testing.T) {
	build := func(compression uint32, tile []byte) []byte {
		return tiffFileOf(func(put func([]byte) uint32) []tiffTagSpec {
			return []tiffTagSpec{long(0x0103, compression), long(0x0144, put(tile)), long(0x0145, size32(len(tile)))}
		})
	}
	open := []byte(jxlSignature)
	ftyp := isoBox("ftyp", []byte("jxl \x00\x00\x00\x00jxl "))
	code := isoBox("jxlc", []byte("\xFF\x0ACODESTREAM"))
	plain := map[string][]byte{
		"JPEG XL file":        build(52546, cat(open, ftyp, code)),
		"JPEG XL code":        build(52546, []byte("\xFF\x0ACODESTREAM")),
		"WebP":                build(50001, webp(riffChunk("VP8L", []byte("PIXELS")))),
		"WebP with alpha":     build(50001, webp(riffChunk("VP8X", []byte{0x10, 0, 0, 0, 1, 0, 0, 1, 0, 0}), riffChunk("ALPH", []byte("AL")), riffChunk("VP8 ", []byte("PIXELS")))),
		"uncompressed pixels": build(1, bytes.Repeat([]byte("II"), 50)),
	}
	for name, in := range plain {
		if out := strip(t, in); !bytes.Equal(out, in) {
			t.Errorf("%s: a clean tile was changed", name)
		}
	}
	out := strip(t, build(52546, cat(open, ftyp, isoBox("Exif", secret), isoBox("xml ", secret), isoBox("brob", secret), isoBox("jbrd", secret), code)))
	if leaks(out) || !bytes.Contains(out, code) || bytes.Contains(out, []byte("Exif")) {
		t.Error("the JPEG XL tile was not cleaned")
	}
	exif := webp(riffChunk("VP8X", []byte{webpFlagEXIF, 0, 0, 0, 1, 0, 0, 1, 0, 0}), riffChunk("VP8L", []byte("PIXELS")), riffChunk("EXIF", secret))
	refused := map[string][]byte{"WebP": exif, "PNG": cat(pngSignature, secret), "GIF": cat([]byte("GIF89a"), secret), "HEIF": isoBox("ftyp", []byte("heic"), secret), "TIFF": cat([]byte("II*\x00"), secret), "JPEG 2000": cat([]byte("\x00\x00\x00\x0CjP  \r\n\x87\n"), secret)}
	for name, tile := range refused {
		for _, compression := range []uint32{1, 8, 50001, 52546} {
			if _, err := stripStillBytes(build(compression, tile)); !errors.Is(err, ErrUnsupported) {
				t.Errorf("%s in compression %d: err = %v, want ErrUnsupported", name, compression, err)
			}
		}
	}
	// The one among many that holds a file is found.
	many := tiffFileOf(func(put func([]byte) uint32) []tiffTagSpec {
		offs, lens := make([]uint32, 500), make([]uint32, 500)
		for i := range offs {
			offs[i], lens[i] = put(make([]byte, 20)), 20
		}
		j := secretJPEG(t)
		offs[333], lens[333] = put(j), size32(len(j))
		return []tiffTagSpec{long(0x0103, 1), {tag: 0x0111, typ: 4, raw: be32(offs...)}, {tag: 0x0117, typ: 4, raw: be32(lens...)}}
	})
	if leaks(strip(t, many)) {
		t.Error("the secret survived in a JPEG among many strips")
	}
}

// TestInterlacedMotionJPEG: a sample holds two pictures, one for each field.
func TestInterlacedMotionJPEG(t *testing.T) {
	plain := encodedJPEG(t)
	mjpg := func(size int, v uint32) []byte {
		return jpegSegment(0xE1, "\x00\x00\x00\x00mjpg"+string(be32(size32(size), 0, v, 1, 2, 3, 4, 5)))
	}
	field := func(extra ...[]byte) []byte { return cat(plain[:2], cat(extra...), plain[2:]) }
	clip := func(entry string, sample []byte) []byte {
		ftyp := isoBox("ftyp", []byte("qt  \x00\x00\x00\x00qt  "))
		moov := isoBox("moov", jpegTrack(size32(len(sample)), 1, len(ftyp)+8))
		return cat(ftyp, isoBox("mdat", sample), bytes.Replace(moov, []byte("jpeg"), []byte(entry), 1))
	}
	for name, padding := range map[string][]byte{"none": nil, "zeros": make([]byte, 7), "fill bytes": {0xFF, 0xFF, 0xFF}} {
		sample := cat(field(mjpg(700, 700)), padding, field(mjpg(600, 0)), padding)
		for _, entry := range []string{"jpeg", "mjpa"} {
			in := clip(entry, sample)
			out, err := stripMovieBytes(in)
			if err != nil || !bytes.Contains(out, sample) {
				t.Errorf("%s, padding of %s: a field was changed: %v", entry, name, err)
			}
		}
		comment := jpegSegment(0xFE, string(secret))
		out, err := stripMovieBytes(clip("jpeg", cat(field(comment), padding, field(comment, jpegSegment(0xE1, "\x00\x00\x00\x00mjpg"+string(bytes.Repeat(secret, 3)))), secret)))
		if err != nil || leaks(out) || bytes.Count(out, plain[2:]) != 2 {
			t.Errorf("padding of %s: err = %v, leaks %v, %d fields", name, err, leaks(out), bytes.Count(out, plain[2:]))
		}
	}
	// A second field that does not parse goes, and the first stays.
	out, err := stripMovieBytes(clip("jpeg", cat(plain, []byte{0xFF, 0xD8, 0xFF, 0xE1, 0xFF, 0xFF}, secret)))
	if err != nil || leaks(out) || !bytes.Contains(out, cat(plain, make([]byte, 6))) {
		t.Errorf("err = %v, leaks %v", err, leaks(out))
	}
	avi := func(polarity string) []byte { return jpegSegment(0xE0, "AVI1"+polarity+string(secret)) }
	out, err = stripMovieBytes(clip("jpeg", cat(field(avi("\x01")), field(avi("\x02")))))
	if err != nil || leaks(out) || !bytes.Contains(out, []byte("AVI1\x01\x00")) || !bytes.Contains(out, []byte("AVI1\x02\x00")) {
		t.Errorf("the order of the fields is lost: %v", err)
	}
}
