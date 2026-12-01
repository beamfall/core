package photometa

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

// movieOpts selects the pieces of a synthesized movie.
type movieOpts struct {
	brand     string // ftyp major brand; "" omits ftyp
	moovFirst bool   // moov before mdat (fast start) or after it
	co64      bool   // 64-bit chunk offsets and a largesize mdat
	udtaXYZ   bool   // moov/udta ©xyz (QuickTime and Android)
	mdtaKeys  bool   // moov/meta mdta keys + ilst (iPhone)
	mdirXYZ   bool   // moov/udta/meta mdir ilst ©xyz (iTunes style)
	mebx      bool   // a timed metadata track with a location key
	moof      bool   // a trailing movie fragment
}

const (
	videoFrame = "VIDEOFRAMEDATA-0123456789"
	stillKey   = "STILL-IMAGE-TIME"
	keptDate   = "2026-11-30T09:00:00Z"
)

func fullBox(typ string, payload ...[]byte) []byte {
	return isoBox(typ, append([][]byte{{0, 0, 0, 0}}, payload...)...)
}

func u32(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }

func hdlr(handler string) []byte {
	return fullBox("hdlr", u32(0), []byte(handler), make([]byte, 12), []byte{0})
}

// qtString is a QuickTime user-data text payload: length, language, text.
func qtString(s string) []byte {
	b := binary.BigEndian.AppendUint16(nil, uint16(len(s))) // #nosec G115 -- test fixtures are a few bytes long
	return append(append(b, 0x15, 0xC7), s...)
}

func dataAtom(value string) []byte {
	return isoBox("data", u32(1), u32(0), []byte(value))
}

func mebxSample() []byte {
	item := func(id uint32, v string) []byte {
		return append(append(u32(uint32(8+len(v))), u32(id)...), v...) // #nosec G115 -- test fixture sizes are tiny
	}
	return append(item(1, "+37.3318-122.0312+010.000/GPS"), item(2, stillKey)...)
}

func movie(o movieOpts) []byte {
	var ftyp []byte
	if o.brand != "" {
		ftyp = isoBox("ftyp", []byte(o.brand), u32(0), []byte(o.brand))
	}
	mdatPayload := []byte(videoFrame)
	if o.mebx {
		mdatPayload = append(append(mdatPayload, mebxSample()...), mebxSample()...)
	}

	build := func(dataOff int64) []byte {
		var moovKids [][]byte
		moovKids = append(moovKids, fullBox("mvhd", make([]byte, 96)))
		if o.mdtaKeys {
			key := func(name string) []byte {
				return append(append(u32(uint32(8+len(name))), "mdta"...), name...) // #nosec G115 -- test fixture sizes are tiny
			}
			keys := fullBox("keys", u32(2), key("com.apple.quicktime.location.ISO6709"), key("com.apple.quicktime.creationdate"))
			ilst := isoBox("ilst",
				isoBox(string(u32(1)), dataAtom("+37.3318-122.0312+010.000/GPS")),
				isoBox(string(u32(2)), dataAtom(keptDate)))
			moovKids = append(moovKids, isoBox("meta", hdlr("mdta"), keys, ilst))
		}
		if o.mebx {
			keyDecl := func(id uint32, name string) []byte {
				return isoBox(string(u32(id)), isoBox("keyd", []byte("mdta"), []byte(name)))
			}
			entry := isoBox("mebx", make([]byte, 6), []byte{0, 1},
				isoBox("keys", keyDecl(1, "com.apple.quicktime.location.ISO6709"), keyDecl(2, "com.apple.quicktime.still-image-time")))
			stsd := fullBox("stsd", u32(1), entry)
			stsz := fullBox("stsz", u32(0), u32(2), u32(uint32(len(mebxSample()))), u32(uint32(len(mebxSample())))) // #nosec G115 -- test fixture sizes are tiny
			stsc := fullBox("stsc", u32(1), u32(1), u32(2), u32(1))
			off := dataOff + int64(len(videoFrame))
			var chunks []byte
			if o.co64 {
				chunks = fullBox("co64", u32(1), binary.BigEndian.AppendUint64(nil, uint64(off))) // #nosec G115 -- test fixtures are a few bytes long
			} else {
				chunks = fullBox("stco", u32(1), u32(uint32(off))) // #nosec G115 -- test fixtures are a few bytes long
			}
			stbl := isoBox("stbl", stsd, fullBox("stts", u32(0)), stsc, stsz, chunks)
			trak := isoBox("trak", fullBox("tkhd", make([]byte, 80)),
				isoBox("mdia", fullBox("mdhd", make([]byte, 20)), hdlr("meta"), isoBox("minf", stbl)))
			moovKids = append(moovKids, trak)
		}
		var udta [][]byte
		if o.udtaXYZ {
			udta = append(udta, isoBox("\xa9xyz", qtString("+37.3318-122.0312/GPS")), isoBox("\xa9day", qtString(keptDate)))
		}
		if o.mdirXYZ {
			udta = append(udta, fullBox("meta", hdlr("mdir"), isoBox("ilst",
				isoBox("\xa9xyz", dataAtom("+48.8584+002.2945/GPS")), isoBox("\xa9nam", dataAtom("Holiday")))))
		}
		if len(udta) > 0 {
			udta = append(udta, u32(0)) // QuickTime user-data terminator
			moovKids = append(moovKids, isoBox("udta", udta...))
		}
		return isoBox("moov", moovKids...)
	}
	mdatHeader := 8
	mdat := isoBox("mdat", mdatPayload)
	if o.co64 {
		mdatHeader = 16
		mdat = append(append(u32(1), "mdat"...), binary.BigEndian.AppendUint64(nil, uint64(16+len(mdatPayload)))...)
		mdat = append(mdat, mdatPayload...)
	}
	moovLen := len(build(0))
	var out []byte
	if o.moovFirst {
		dataOff := int64(len(ftyp) + moovLen + mdatHeader)
		out = append(append(append(out, ftyp...), build(dataOff)...), mdat...)
	} else {
		dataOff := int64(len(ftyp) + mdatHeader)
		out = append(append(append(out, ftyp...), mdat...), build(dataOff)...)
	}
	if o.moof {
		out = append(out, isoBox("moof", fullBox("mfhd", u32(1)))...)
	}
	return out
}

func TestStripQuickTime(t *testing.T) {
	cases := map[string]movieOpts{
		"udta xyz, moov first":          {brand: "qt  ", moovFirst: true, udtaXYZ: true},
		"mdta keys, moov last":          {brand: "qt  ", mdtaKeys: true},
		"mdir ilst xyz in mp4":          {brand: "mp42", moovFirst: true, mdirXYZ: true},
		"mebx track, stco, moov last":   {brand: "qt  ", mebx: true},
		"mebx track, co64, moov first":  {brand: "qt  ", moovFirst: true, co64: true, mebx: true},
		"live photo motion, everything": {brand: "qt  ", moovFirst: true, udtaXYZ: true, mdtaKeys: true, mebx: true},
		"classic movie without ftyp":    {moovFirst: true, udtaXYZ: true, mdtaKeys: true},
		"iphone mp4 co64, moov last":    {brand: "isom", co64: true, udtaXYZ: true, mdtaKeys: true, mdirXYZ: true, mebx: true},
	}
	for name, o := range cases {
		t.Run(name, func(t *testing.T) {
			in := movie(o)
			if !bytes.Contains(in, []byte("GPS")) {
				t.Fatal("fixture carries no location")
			}
			out := strip(t, in)
			if len(out) != len(in) {
				t.Fatalf("length %d, want %d: no box may move", len(out), len(in))
			}
			// The sample data stays where the chunk offsets point.
			at := bytes.Index(in, []byte(videoFrame))
			if !bytes.Equal(out[at:at+len(videoFrame)], []byte(videoFrame)) {
				t.Fatal("video sample data changed")
			}
			if bytes.Contains(out, []byte("\xa9xyz")) {
				t.Fatal("a ©xyz atom survived")
			}
			if o.udtaXYZ && !bytes.Contains(out, []byte(keptDate)) {
				t.Fatal("©day was removed")
			}
			if o.mdtaKeys && !bytes.Contains(out, []byte("com.apple.quicktime.creationdate")) {
				t.Fatal("keys box was damaged")
			}
			if o.mdirXYZ && !bytes.Contains(out, []byte("Holiday")) {
				t.Fatal("©nam was removed")
			}
			if o.mebx && bytes.Count(out, []byte(stillKey)) != 2 {
				t.Fatal("still-image-time samples were damaged")
			}
			// Everything else is byte-identical: a changed byte is zeroed or
			// part of a sensitive atom's type retyped to free.
			for i := range in {
				if in[i] == out[i] || out[i] == 0 {
					continue
				}
				lo := max(0, i-3)
				k := bytes.LastIndexByte(out[lo:i+1], 'f')
				if k < 0 || !bytes.HasPrefix(out[lo+k:], []byte("free")) || !sensitiveAtoms[string(in[lo+k:lo+k+4])] {
					t.Fatalf("byte %d rewritten to %#x", i, out[i])
				}
			}
		})
	}
}

func TestStripQuickTimeUnchangedAndRefused(t *testing.T) {
	plain := movie(movieOpts{brand: "qt  ", moovFirst: true})
	out := strip(t, plain)
	if !bytes.Equal(out, plain) {
		t.Fatal("a movie without location metadata changed")
	}
	cr3 := isoBox("ftyp", []byte("crx "), u32(0))
	cr3 = append(cr3, isoBox("moov")...)
	if v, err := Strip(bytes.NewReader(cr3), int64(len(cr3))); v != nil || err != nil {
		t.Fatalf("CR3: view=%v err=%v, want unchanged", v != nil, err)
	}

	full := movie(movieOpts{brand: "qt  ", udtaXYZ: true})
	cmov := append(isoBox("ftyp", []byte("qt  "), u32(0)), isoBox("moov", isoBox("cmov", make([]byte, 16)))...)
	refused := map[string][]byte{
		"truncated moov":                    full[:len(full)-10],
		"compressed movie header":           cmov,
		"fragmented timed location":         movie(movieOpts{brand: "isom", moovFirst: true, mebx: true, moof: true}),
		"mdat past end":                     append(isoBox("ftyp", []byte("qt  "), u32(0)), 0, 0, 1, 0, 'm', 'd', 'a', 't'),
		"udta child overruns its container": append(isoBox("ftyp", []byte("qt  "), u32(0)), isoBox("moov", isoBox("udta", u32(64), []byte("\xa9xyz")))...),
	}
	for name, in := range refused {
		if _, err := Strip(bytes.NewReader(in), int64(len(in))); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: err = %v, want ErrMalformed", name, err)
		}
	}
}
