package photometa

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

func isoLargeBox(typ string, payload ...[]byte) []byte {
	var body []byte
	for _, p := range payload {
		body = append(body, p...)
	}
	b := binary.BigEndian.AppendUint32(nil, 1)
	b = append(b, typ...)
	b = binary.BigEndian.AppendUint64(b, uint64(16+len(body))) //nolint:gosec // G115: test boxes are small.
	return append(b, body...)
}

func readMovieView(t *testing.T, in []byte) []byte {
	t.Helper()
	v, err := StripMovie(bytes.NewReader(in), int64(len(in)))
	if err != nil {
		t.Fatalf("StripMovie: %v", err)
	}
	if v == nil {
		t.Fatal("StripMovie returned nil view")
	}
	out, err := io.ReadAll(v)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if int64(len(out)) != v.Size() {
		t.Fatalf("read %d bytes, Size %d", len(out), v.Size())
	}
	return out
}

// xmpUUID is the Adobe XMP extended box type.
var xmpUUID = []byte{
	0xBE, 0x7A, 0xCF, 0xCB, 0x97, 0xA9, 0x42, 0xE8,
	0x9C, 0x71, 0x99, 0x94, 0x91, 0xE3, 0xAF, 0xAC,
}

func TestStripMovie(t *testing.T) {
	ftyp := isoBox("ftyp", []byte("qt  \x00\x00\x00\x00qt  "))
	mvhd := isoBox("mvhd", []byte("MVHD-KEEP-BYTES"))
	tkhd := isoBox("tkhd", []byte("TKHD-KEEP-BYTES"))

	moovUdta := isoBox("udta", isoBox("\xa9xyz", []byte("MARKER-MOOV-UDTA")))
	moovMeta := isoBox("meta", []byte("\x00\x00\x00\x00MARKER-MOOV-META"))
	trakUdta := isoBox("udta", isoBox("\xa9xyz", []byte("MARKER-TRAK-UDTA")))
	trakMeta := isoBox("meta", []byte("\x00\x00\x00\x00MARKER-TRAK-META"))
	trak := isoBox("trak", tkhd, trakUdta, trakMeta)
	moov := isoBox("moov", mvhd, moovUdta, moovMeta, trak)

	topUdta := isoBox("udta", []byte("MARKER-TOP-UDTA"))
	topMeta := isoBox("meta", []byte("\x00\x00\x00\x00MARKER-TOP-META"))
	xmpBox := isoBox("uuid", xmpUUID, []byte("<x:xmpmeta>MARKER-XMP</x:xmpmeta>"))
	otherUUID := isoBox("uuid", bytes.Repeat([]byte{0x42}, 16), []byte("MARKER-OTHER-UUID"))
	mdat := isoBox("mdat", []byte("MDAT-KEEP-FRAMES"))

	var in []byte
	for _, b := range [][]byte{ftyp, moov, topUdta, topMeta, xmpBox, otherUUID, mdat} {
		in = append(in, b...)
	}

	out := readMovieView(t, in)
	if len(out) != len(in) {
		t.Fatalf("length changed: %d -> %d", len(in), len(out))
	}

	// Verify untouched boxes remain identical at their original offsets.
	for name, want := range map[string][]byte{
		"ftyp": ftyp,
		"mvhd": mvhd,
		"tkhd": tkhd,
		"mdat": mdat,
	} {
		off := bytes.Index(in, want)
		if off < 0 {
			t.Fatalf("%s not found in input", name)
		}
		if !bytes.Equal(out[off:off+len(want)], want) {
			t.Errorf("%s altered at offset %d", name, off)
		}
	}

	// Verify every metadata box is renamed to "free" with its payload zeroed.
	for name, orig := range map[string][]byte{
		"moov/udta": moovUdta,
		"moov/meta": moovMeta,
		"trak/udta": trakUdta,
		"trak/meta": trakMeta,
		"top/udta":  topUdta,
		"top/meta":  topMeta,
		"top/xmp":   xmpBox,
		"top/uuid":  otherUUID,
	} {
		off := bytes.Index(in, orig)
		if off < 0 {
			t.Fatalf("%s not found in input", name)
		}
		got := out[off : off+len(orig)]
		if !bytes.Equal(got[:4], orig[:4]) {
			t.Errorf("%s size header changed: got %x want %x", name, got[:4], orig[:4])
		}
		if string(got[4:8]) != "free" {
			t.Errorf("%s type = %q, want \"free\"", name, got[4:8])
		}
		if !bytes.Equal(got[8:], make([]byte, len(orig)-8)) {
			t.Errorf("%s payload not zeroed: %x", name, got[8:])
		}
	}

	if bytes.Contains(out, []byte("MARKER")) {
		t.Fatal("stripped movie still contains metadata marker")
	}

	// Strip (for stills) must refuse movies with ErrUnsupported.
	if v, err := Strip(bytes.NewReader(in), int64(len(in))); v != nil || !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Strip(movie) = view:%v err:%v, want ErrUnsupported", v != nil, err)
	}
}

func TestStripMovieLargesizeBox(t *testing.T) {
	ftyp := isoBox("ftyp", []byte("mp42\x00\x00\x00\x00mp42"))
	mvhd := isoBox("mvhd", []byte("MVHD"))
	largeUdta := isoLargeBox("udta", []byte("LARGESIZE-GPS-MARKER"))
	moov := isoBox("moov", mvhd, largeUdta)
	mdat := isoBox("mdat", []byte("FRAMES"))

	in := append(append(append([]byte{}, ftyp...), moov...), mdat...)
	out := readMovieView(t, in)
	if len(out) != len(in) {
		t.Fatalf("length changed: %d -> %d", len(in), len(out))
	}

	off := bytes.Index(in, largeUdta)
	got := out[off : off+len(largeUdta)]
	if binary.BigEndian.Uint32(got[0:4]) != 1 {
		t.Fatalf("size32 = %d, want 1", binary.BigEndian.Uint32(got[0:4]))
	}
	if string(got[4:8]) != "free" {
		t.Fatalf("type = %q, want \"free\"", got[4:8])
	}
	if !bytes.Equal(got[8:16], largeUdta[8:16]) {
		t.Fatalf("largesize changed: got %x want %x", got[8:16], largeUdta[8:16])
	}
	if !bytes.Equal(got[16:], make([]byte, len(largeUdta)-16)) {
		t.Fatalf("largesize payload not zeroed: %x", got[16:])
	}
	if bytes.Contains(out, []byte("LARGESIZE-GPS-MARKER")) {
		t.Fatal("largesize marker survived")
	}
	mdatOff := bytes.Index(in, mdat)
	if !bytes.Equal(out[mdatOff:mdatOff+len(mdat)], mdat) {
		t.Fatal("mdat altered")
	}
}

func TestStripMovieUnstrippableAndMalformed(t *testing.T) {
	mkv := []byte{0x1A, 0x45, 0xDF, 0xA3, 0x93, 0x42, 0x82, 0x88}
	avi := []byte("RIFF\x20\x00\x00\x00AVI LIST")
	for name, in := range map[string][]byte{
		"nil":   nil,
		"short": []byte("short"),
		"raw":   []byte("motion clip bytes"),
		"mkv":   mkv,
		"avi":   avi,
	} {
		v, err := StripMovie(bytes.NewReader(in), int64(len(in)))
		if v != nil || !errors.Is(err, ErrUnsupported) {
			t.Fatalf("%s: got view=%v err=%v, want ErrUnsupported", name, v != nil, err)
		}
	}

	ftyp := isoBox("ftyp", []byte("qt  \x00\x00\x00\x00qt  "))
	cases := map[string][]byte{
		"truncated header": append(append([]byte{}, ftyp...), 0, 0, 0),
		"oversized box":    append(append(append([]byte{}, ftyp...), 0, 0, 0x10, 0), "moov"...),
		"bad moov child":   append(append([]byte{}, ftyp...), isoBox("moov", []byte{0, 0, 0, 99, 'u', 'd', 't', 'a'})...),
		"bad trak child":   append(append([]byte{}, ftyp...), isoBox("moov", isoBox("trak", []byte{0, 0, 0, 99, 'u', 'd', 't', 'a'}))...),
		"short uuid":       append(append([]byte{}, ftyp...), isoBox("uuid", []byte("short"))...),
		"short hdlr":       append(append([]byte{}, ftyp...), isoBox("moov", isoBox("trak", isoBox("mdia", isoBox("hdlr", []byte("short")))))...),
		"compressed moov":  append(append([]byte{}, ftyp...), isoBox("moov", isoBox("cmov", []byte("zlib udta +37.7749")))...),
		"classic bad size": append(isoBox("wide", nil), 0, 0, 0x10, 0, 'm', 'o', 'o', 'v'),
	}
	for name, in := range cases {
		if _, err := StripMovie(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: err = %v, want ErrMalformed", name, err)
		}
	}
}

func hdlrBox(handler string) []byte {
	// version+flags (4) + pre_defined (4) + handler_type (4) + reserved (12)
	b := make([]byte, 24)
	copy(b[8:12], handler)
	return isoBox("hdlr", b)
}

func TestStripMovieNestedUUIDAndFragments(t *testing.T) {
	styp := isoBox("styp", []byte("msdh\x00\x00\x00\x00msdh"))
	moovUUID := isoBox("uuid", xmpUUID, []byte("MARKER-MOOV-UUID"))
	trakUUID := isoBox("uuid", xmpUUID, []byte("MARKER-TRAK-UUID"))
	otherUUID := isoBox("uuid", bytes.Repeat([]byte{0x42}, 16), []byte("MARKER-OTHER-UUID"))
	moofUdta := isoBox("udta", []byte("MARKER-MOOF-UDTA"))
	moofMeta := isoBox("meta", []byte("\x00\x00\x00\x00MARKER-MOOF-META"))
	moofUUID := isoBox("uuid", xmpUUID, []byte("MARKER-MOOF-UUID"))
	trafUdta := isoBox("udta", []byte("MARKER-TRAF-UDTA"))
	trafMeta := isoBox("meta", []byte("\x00\x00\x00\x00MARKER-TRAF-META"))
	trafUUID := isoBox("uuid", xmpUUID, []byte("MARKER-TRAF-UUID"))

	// A fragment is served only when the header verifies its track.
	tkhd := isoBox("tkhd", []byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1})
	stsd := isoBox("stsd", []byte{0, 0, 0, 0, 0, 0, 0, 1}, isoBox("avc1", make([]byte, 8)))
	moov := isoBox("moov",
		isoBox("mvhd", make([]byte, 20)),
		moovUUID,
		isoBox("trak", tkhd, isoBox("mdia", hdlrBox("vide"), isoBox("minf", isoBox("stbl", stsd))), trakUUID),
		isoBox("trak", isoBox("mdia", hdlrBox("soun"))),
		isoBox("trak", isoBox("mdia", hdlrBox("auxv"))),
	)
	moof := isoBox("moof",
		moofUdta, moofMeta, moofUUID,
		isoBox("traf", isoBox("tfhd", []byte{0, 0, 0, 0, 0, 0, 0, 1}), trafUdta, trafMeta, trafUUID, otherUUID),
	)
	mdat := isoBox("mdat", []byte("MDAT-KEEP-FRAMES"))

	var in []byte
	for _, b := range [][]byte{styp, moov, moof, mdat} {
		in = append(in, b...)
	}

	out := readMovieView(t, in)
	if len(out) != len(in) {
		t.Fatalf("length changed: %d -> %d", len(in), len(out))
	}
	if bytes.Contains(out, []byte("MARKER")) {
		t.Fatal("stripped fragmented movie still contains metadata marker")
	}
	for name, want := range map[string][]byte{
		"mdat": mdat,
	} {
		off := bytes.Index(in, want)
		if !bytes.Equal(out[off:off+len(want)], want) {
			t.Errorf("%s altered", name)
		}
	}
}

func TestStripMovieDeeplyNestedUUID(t *testing.T) {
	uuid := func(marker string) []byte {
		return isoBox("uuid", bytes.Repeat([]byte{0x42}, 16), []byte(marker))
	}
	in := isoBox("ftyp", []byte("mp42\x00\x00\x00\x00mp42"))
	in = append(in, isoBox("moov", isoBox("trak",
		isoBox("edts", uuid("MARKER-EDTS")),
		isoBox("mdia", hdlrBox("vide"), uuid("MARKER-MDIA"),
			isoBox("minf", uuid("MARKER-MINF"), isoBox("stbl", uuid("MARKER-STBL"))))))...)
	if out := readMovieView(t, in); bytes.Contains(out, []byte("MARKER")) {
		t.Fatal("nested uuid box survived")
	}
}

func TestStripMovieRejectsTelemetryTracks(t *testing.T) {
	ftyp := isoBox("ftyp", []byte("mp42\x00\x00\x00\x00mp42"))
	for _, handler := range []string{"gpmd", "camm", "rtmd", "priv", "meta", "tmcd"} {
		in := append(append([]byte{}, ftyp...),
			isoBox("moov",
				isoBox("trak", isoBox("mdia", hdlrBox("vide"))),
				isoBox("trak", isoBox("mdia", hdlrBox(handler))),
			)...,
		)
		in = append(in, isoBox("mdat", []byte("GPS-IN-MDAT"))...)
		if _, err := StripMovie(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrUnsupported) {
			t.Errorf("handler %q: err = %v, want ErrUnsupported", handler, err)
		}
	}
}

// TestStripMovieClassicQuickTime: a QuickTime file that predates ftyp (it
// opens with wide/moov/mdat) is still recognised, so its location box is
// neutralised rather than served (CORE-4303).
func TestStripMovieClassicQuickTime(t *testing.T) {
	in := append(isoBox("wide", nil), isoBox("moov",
		isoBox("mvhd", make([]byte, 20)),
		isoBox("udta", isoBox("\xa9xyz", []byte("\x00\x12\x15\xc7+37.7749-122.4194/"))),
	)...)
	in = append(in, isoBox("mdat", []byte("frames"))...)
	got := readMovieView(t, in)
	if len(got) != len(in) || bytes.Contains(got, []byte("+37.7749")) || !bytes.HasSuffix(got, []byte("frames")) {
		t.Fatalf("classic QuickTime = %q, want same length, location gone, frames intact", got)
	}
}

func TestStripMovieStypMoofTrafAndNestedUUID(t *testing.T) {
	vendorUUID := bytes.Repeat([]byte{0x99}, 16)
	makeTKHD := func(id uint32) []byte {
		b := make([]byte, 16) // version 0: 1+3+4+4+4
		binary.BigEndian.PutUint32(b[12:16], id)
		return isoBox("tkhd", b)
	}
	makeTFHD := func(id uint32) []byte {
		b := make([]byte, 8)
		binary.BigEndian.PutUint32(b[4:8], id)
		return isoBox("tfhd", b)
	}
	makeValidMoov := func(trackID uint32) []byte {
		hdlr := isoBox("hdlr", append([]byte{0, 0, 0, 0, 0, 0, 0, 0}, []byte("vide")...))
		stsd := isoBox("stsd", append([]byte{0, 0, 0, 0, 0, 0, 0, 1}, isoBox("avc1", make([]byte, 8))...))
		mdia := isoBox("mdia", hdlr, isoBox("minf", isoBox("stbl", stsd)))
		return isoBox("moov", isoBox("trak", makeTKHD(trackID), mdia))
	}

	styp := isoBox("styp", []byte("msdh\x00\x00\x00\x00msdh"))
	moov := makeValidMoov(1)
	mfhd := isoBox("mfhd", []byte("MFHD-KEEP"))
	tfhd := makeTFHD(1)
	moofMeta := isoBox("meta", []byte("\x00\x00\x00\x00MARKER-MOOF-META"))
	moofUdta := isoBox("udta", []byte("MARKER-MOOF-UDTA"))
	moofUUID := isoBox("uuid", vendorUUID, []byte("MARKER-MOOF-UUID"))
	trafMeta := isoBox("meta", []byte("\x00\x00\x00\x00MARKER-TRAF-META"))
	trafUdta := isoBox("udta", []byte("MARKER-TRAF-UDTA"))
	trafUUID := isoBox("uuid", vendorUUID, []byte("MARKER-TRAF-UUID"))
	traf := isoBox("traf", tfhd, trafMeta, trafUdta, trafUUID)
	moof := isoBox("moof", mfhd, moofMeta, moofUdta, moofUUID, traf)
	mdat := isoBox("mdat", []byte("FRAG-FRAMES"))

	in := append(append(append(append([]byte{}, styp...), moov...), moof...), mdat...)
	out := readMovieView(t, in)
	if len(out) != len(in) {
		t.Fatalf("length changed: %d -> %d", len(in), len(out))
	}
	if bytes.Contains(out, []byte("MARKER")) {
		t.Fatal("fragment metadata marker survived")
	}
	for name, keep := range map[string][]byte{"styp": styp, "moov": moov, "mfhd": mfhd, "tfhd": tfhd, "mdat": mdat} {
		off := bytes.Index(in, keep)
		if off < 0 || !bytes.Equal(out[off:off+len(keep)], keep) {
			t.Errorf("%s altered or moved", name)
		}
	}
	for name, orig := range map[string][]byte{
		"moof/meta": moofMeta, "moof/udta": moofUdta, "moof/uuid": moofUUID,
		"traf/meta": trafMeta, "traf/udta": trafUdta, "traf/uuid": trafUUID,
	} {
		off := bytes.Index(in, orig)
		got := out[off : off+len(orig)]
		if string(got[4:8]) != "free" || !bytes.Equal(got[8:], make([]byte, len(orig)-8)) {
			t.Errorf("%s not zeroed as free: type=%q", name, got[4:8])
		}
	}

	t.Run("standalone fragment without moov fails closed", func(t *testing.T) {
		in := append(append(append([]byte{}, styp...), moof...), mdat...)
		if _, err := StripMovie(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("err = %v, want ErrUnsupported", err)
		}
	})

	t.Run("fragment referencing unchecked track fails closed", func(t *testing.T) {
		badTraf := isoBox("traf", makeTFHD(99))
		badMoof := isoBox("moof", mfhd, badTraf)
		in := append(append(append(append([]byte{}, styp...), moov...), badMoof...), mdat...)
		if _, err := StripMovie(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("err = %v, want ErrUnsupported", err)
		}
	})

	t.Run("fragment traf missing tfhd fails closed", func(t *testing.T) {
		badMoof := isoBox("moof", mfhd, isoBox("traf", trafMeta))
		in := append(append(append(append([]byte{}, styp...), moov...), badMoof...), mdat...)
		if _, err := StripMovie(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrMalformed) {
			t.Fatalf("err = %v, want ErrMalformed", err)
		}
	})

	t.Run("opens with uuid", func(t *testing.T) {
		xmpBox := isoBox("uuid", xmpUUID, []byte("MARKER-OPEN-UUID"))
		in := append(append(xmpBox, isoBox("ftyp", []byte("mp42\x00\x00\x00\x00mp42"))...), mdat...)
		out := readMovieView(t, in)
		if len(out) != len(in) || bytes.Contains(out, []byte("MARKER")) || !bytes.HasSuffix(out, mdat) {
			t.Fatalf("uuid-opening clip not stripped cleanly")
		}
	})

	t.Run("nested moov and trak uuid", func(t *testing.T) {
		moovUUID := isoBox("uuid", vendorUUID, []byte("MARKER-MOOV-UUID"))
		trakUUID := isoBox("uuid", vendorUUID, []byte("MARKER-TRAK-UUID"))
		in := append(
			isoBox("ftyp", []byte("mp42\x00\x00\x00\x00mp42")),
			isoBox("moov", moovUUID, isoBox("trak", trakUUID))...,
		)
		in = append(in, mdat...)
		out := readMovieView(t, in)
		if len(out) != len(in) || bytes.Contains(out, []byte("MARKER")) || !bytes.HasSuffix(out, mdat) {
			t.Fatalf("nested moov/trak uuid survived")
		}
	})

	t.Run("short nested uuid fails closed", func(t *testing.T) {
		in := append(isoBox("ftyp", []byte("mp42\x00\x00\x00\x00mp42")), isoBox("moov", isoBox("uuid", []byte("short")))...)
		if _, err := StripMovie(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrMalformed) {
			t.Fatalf("err = %v, want ErrMalformed", err)
		}
	})
}

func TestStripMovieTimedMetadataTracks(t *testing.T) {
	makeTrack := func(handlerType, sampleEntry string) []byte {
		hdlr := isoBox("hdlr", append([]byte{0, 0, 0, 0, 0, 0, 0, 0}, []byte(handlerType)...))
		stsdPayload := append([]byte{0, 0, 0, 0, 0, 0, 0, 1}, isoBox(sampleEntry, make([]byte, 8))...)
		stsd := isoBox("stsd", stsdPayload)
		mdia := isoBox("mdia", hdlr, isoBox("minf", isoBox("stbl", stsd)))
		return append(
			isoBox("ftyp", []byte("mp42\x00\x00\x00\x00mp42")),
			isoBox("moov", isoBox("trak", mdia))...,
		)
	}

	for _, typ := range []string{"gpmd", "camm", "rtmd", "priv", "meta", "mdta", "mebx", "text", "tmcd", "zzzz"} {
		t.Run("handler/"+typ, func(t *testing.T) {
			in := makeTrack(typ, "avc1")
			if _, err := StripMovie(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrUnsupported) {
				t.Fatalf("handler %s: err = %v, want ErrUnsupported", typ, err)
			}
		})
		t.Run("sample-entry/"+typ, func(t *testing.T) {
			in := makeTrack("vide", typ)
			if _, err := StripMovie(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrUnsupported) {
				t.Fatalf("sample entry %s: err = %v, want ErrUnsupported", typ, err)
			}
		})
	}

	t.Run("mdia missing hdlr fails closed", func(t *testing.T) {
		stsd := isoBox("stsd", append([]byte{0, 0, 0, 0, 0, 0, 0, 1}, isoBox("avc1", make([]byte, 8))...))
		in := append(
			isoBox("ftyp", []byte("mp42\x00\x00\x00\x00mp42")),
			isoBox("moov", isoBox("trak", isoBox("mdia", isoBox("minf", isoBox("stbl", stsd)))))...,
		)
		if _, err := StripMovie(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("missing hdlr: err = %v, want ErrUnsupported", err)
		}
	})

	t.Run("normal AV tracks pass", func(t *testing.T) {
		for _, tc := range [][2]string{{"vide", "avc1"}, {"vide", "hvc1"}, {"auxv", "hvc1"}, {"soun", "mp4a"}, {"soun", "lpcm"}} {
			in := makeTrack(tc[0], tc[1])
			out := readMovieView(t, in)
			if !bytes.Equal(out, in) {
				t.Fatalf("%v track altered", tc)
			}
		}
	})

	t.Run("short hdlr and stsd fail closed", func(t *testing.T) {
		shortHdlr := append(
			isoBox("ftyp", []byte("mp42\x00\x00\x00\x00mp42")),
			isoBox("moov", isoBox("trak", isoBox("mdia", isoBox("hdlr", []byte("short")))))...,
		)
		if _, err := StripMovie(bytes.NewReader(shortHdlr), int64(len(shortHdlr))); !errors.Is(err, ErrMalformed) {
			t.Fatalf("short hdlr: err = %v, want ErrMalformed", err)
		}
		validHDLR := isoBox("hdlr", append([]byte{0, 0, 0, 0, 0, 0, 0, 0}, []byte("vide")...))
		shortStsd := append(
			isoBox("ftyp", []byte("mp42\x00\x00\x00\x00mp42")),
			isoBox("moov", isoBox("trak", isoBox("mdia", validHDLR, isoBox("minf", isoBox("stbl", isoBox("stsd", []byte{0, 0}))))))...,
		)
		if _, err := StripMovie(bytes.NewReader(shortStsd), int64(len(shortStsd))); !errors.Is(err, ErrMalformed) {
			t.Fatalf("short stsd: err = %v, want ErrMalformed", err)
		}
	})
}
