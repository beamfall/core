package photometa

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// secret is a name and a place, as text and as the three rationals of a GPS
// latitude. Nothing of it may survive in any position of any format.
var (
	secretText   = "SECRET-OWNER"
	secretPlace  = "+48.8584+002.2945/"
	secretCoords = []byte{0, 0, 0, 48, 0, 0, 0, 1, 0, 0, 0, 51, 0, 0, 0, 1, 0, 0, 0x0B, 0x9A, 0, 0, 0, 100}
	secret       = append([]byte(secretText+secretPlace), secretCoords...)
)

func leaks(out []byte) bool {
	return bytes.Contains(out, []byte(secretText)) || bytes.Contains(out, []byte(secretPlace)) || bytes.Contains(out, secretCoords)
}

func cat(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func be32(values ...uint32) []byte {
	var b []byte
	for _, v := range values {
		b = binary.BigEndian.AppendUint32(b, v)
	}
	return b
}

func size32(n int) uint32 { return uint32(n) } //nolint:gosec // G115: test files are small.

func stripMovieBytes(in []byte) ([]byte, error) {
	v, err := StripMovie(bytes.NewReader(in), int64(len(in)))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(v)
}

func stripStillBytes(in []byte) ([]byte, error) {
	v, err := Strip(bytes.NewReader(in), int64(len(in)))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(v)
}

func encodedJPEG(t testing.TB) []byte {
	t.Helper()
	var enc bytes.Buffer
	if err := jpeg.Encode(&enc, tinyImage(), nil); err != nil {
		t.Fatal(err)
	}
	return enc.Bytes()
}

// secretExif is an Exif payload with an orientation and the secret.
func secretExif(orientation uint16) []byte {
	return append([]byte("Exif\x00\x00"), buildTIFF(binary.BigEndian, func(emit func([]tiffTagSpec, uint32) uint32, _ func([]byte) uint32) {
		emit([]tiffTagSpec{
			shortEntry(binary.BigEndian, tagOrientation, orientation),
			{tag: 0x013B, typ: 2, raw: secret},
		}, 0)
	})...)
}

// secretJPEG is a decodable JPEG with the secret in every kind of place outside
// the pixels, as the previews inside a RAW file can be.
func secretJPEG(t testing.TB) []byte {
	return cat([]byte{0xFF, 0xD8},
		jpegSegment(0xE0, "JFIF\x00\x01\x01\x00\x00\x01\x00\x01\x00\x00"+string(secret)),
		jpegSegment(0xE0, "JFXX\x00\x10"+string(secret)),
		jpegSegment(0xE1, string(secretExif(6))),
		jpegSegment(0xE1, "http://ns.adobe.com/xap/1.0/\x00"+string(secret)),
		jpegSegment(0xE2, "MPF\x00"+string(secret)),
		jpegSegment(0xED, "Photoshop 3.0\x00"+string(secret)),
		jpegSegment(0xEE, "Adobe\x00\x64\x00\x00\x00\x00\x01"+string(secret)),
		jpegSegment(0xEE, string(secret)),
		jpegSegment(0xFE, string(secret)),
		encodedJPEG(t)[2:],
		[]byte{0xFF, 0xD8}, jpegSegment(0xE1, string(secretExif(1))), []byte{0xFF, 0xD9}, secret)
}

func tiffFileOf(entries func(put func([]byte) uint32) []tiffTagSpec) []byte {
	bo := binary.BigEndian
	b := []byte{'M', 'M', 0, 42, 0, 0, 0, 0}
	put := func(data []byte) uint32 {
		off := size32(len(b))
		b = append(b, data...)
		return off
	}
	specs := entries(put)
	ifd := putIFD(put, specs)
	bo.PutUint32(b[4:], ifd)
	return b
}

// putIFD adds the values of a big-endian table, then the table, and returns its
// offset.
func putIFD(put func([]byte) uint32, specs []tiffTagSpec) uint32 {
	bo := binary.BigEndian
	table := bo.AppendUint16(nil, uint16(len(specs))) //nolint:gosec // G115: a test table is small.
	for _, e := range specs {
		table = bo.AppendUint16(bo.AppendUint16(table, e.tag), e.typ)
		count, value := e.count, make([]byte, 4)
		switch {
		case e.isPtr:
			bo.PutUint32(value, e.valBytes)
		case count == 0:
			unit := 1
			if int(e.typ) < len(tiffTypeSize) && tiffTypeSize[e.typ] > 0 {
				unit = int(tiffTypeSize[e.typ])
			}
			count = size32(len(e.raw) / unit)
		}
		if !e.isPtr && len(e.raw) <= 4 {
			copy(value, e.raw)
		} else if !e.isPtr {
			bo.PutUint32(value, put(e.raw))
		}
		table = append(bo.AppendUint32(table, count), value...)
	}
	return put(append(table, 0, 0, 0, 0))
}

func long(tag uint16, v uint32) tiffTagSpec { return ptrEntry(tag, v) }

func fullBox(typ string, payload ...[]byte) []byte {
	return isoBox(typ, append([][]byte{{0, 0, 0, 0}}, payload...)...)
}

// movieTrackSpec describes a track of a synthetic clip.
type movieTrackSpec struct {
	id            uint32
	handler       string
	entry         []byte
	samples       []uint32 // sizes, all in one chunk
	offset        uint32
	extraTrak     []byte
	extraStbl     []byte
	dref          []byte
	refTyp        string
	refs          []uint32
	omitPlacement bool
}

func (m movieTrackSpec) box() []byte {
	dref := m.dref
	if dref == nil {
		dref = isoBox("url ", []byte{0, 0, 0, 1})
	}
	tkhd := make([]byte, 84)
	copy(tkhd[12:], be32(m.id))
	stbl := [][]byte{
		fullBox("stsd", be32(1), m.entry),
		fullBox("stts", be32(1, size32(len(m.samples)), 100)),
		fullBox("stsz", be32(append([]uint32{0, size32(len(m.samples))}, m.samples...)...)),
		m.extraStbl,
	}
	if !m.omitPlacement {
		stbl = append(stbl, fullBox("stsc", be32(1, 1, size32(len(m.samples)), 1)), fullBox("stco", be32(1, m.offset)))
	}
	var tref []byte
	if m.refTyp != "" {
		tref = isoBox("tref", isoBox(m.refTyp, be32(m.refs...)))
	}
	return isoBox("trak", isoBox("tkhd", tkhd), tref,
		isoBox("mdia", fullBox("mdhd", be32(0, 0, 100, 100, 0)),
			fullBox("hdlr", be32(0), []byte(m.handler), make([]byte, 12), []byte("\x0cCore Media\x00\x00")),
			isoBox("minf", isoBox("dinf", fullBox("dref", be32(1), dref)), isoBox("stbl", stbl...))),
		m.extraTrak)
}

// videoEntry is an avc1 sample entry with a compressor name and more boxes.
func videoEntry(name []byte, extra ...[]byte) []byte {
	fields := make([]byte, 78)
	copy(fields[24:], []byte{0, 8, 0, 8})
	copy(fields[42:74], name)
	return isoBox("avc1", append([][]byte{fields, isoBox("avcC", []byte("AVC-CONFIG"))}, extra...)...)
}

// liveClip is shaped like a Live Photo's clip: a picture track, and one of timed
// metadata (handler meta, sample entry mebx) whose samples lie between the
// frames. It returns the frames as they must survive.
func liveClip(change func(video, timed *movieTrackSpec)) (clip, frames []byte) {
	ftyp := isoBox("ftyp", []byte("qt  \x00\x00\x00\x00qt  "))
	frames = []byte("FRAME-ONE:FRAME-TWO!")
	first := size32(len(ftyp) + 8)
	video := movieTrackSpec{
		id: 1, handler: "vide", entry: videoEntry(nil), samples: []uint32{10, 10},
		offset: first + size32(len(secret)), refTyp: "cdsc", refs: []uint32{1, 2},
	}
	timed := movieTrackSpec{
		id: 2, handler: "meta", samples: []uint32{size32(len(secret))}, offset: first,
		entry:  isoBox("mebx", make([]byte, 8), isoBox("keys", isoBox("\x00\x00\x00\x01", isoBox("keyd", []byte("mdta"), secret)))),
		refTyp: "cdsc", refs: []uint32{1},
	}
	if change != nil {
		change(&video, &timed)
	}
	return cat(ftyp, isoBox("mdat", secret, frames),
		isoBox("moov", fullBox("mvhd", make([]byte, 96)), video.box(), timed.box())), frames
}

func mp4(boxes ...[]byte) []byte {
	return cat(append([][]byte{isoBox("ftyp", []byte("mp42\x00\x00\x00\x00mp42"))}, boxes...)...)
}

func checkedMoov(extra ...[]byte) []byte {
	return isoBox("moov", append([][]byte{movieTrackSpec{id: 1, handler: "vide", entry: videoEntry(nil)}.box()}, extra...)...)
}

// TestNoSecretSurvives puts the same name and place in every position that is
// known to hold metadata, or that is not known at all, and expects it gone while
// the picture stays.
func TestNoSecretSurvives(t *testing.T) {
	type leak struct {
		name  string
		in    []byte
		movie bool
		keep  string // must survive
	}
	var cases []leak

	for _, tag := range []uint16{
		0x010D, 0x010E, 0x011D, 0x0131, 0x0132, 0x013B, 0x013C, 0x0151, 0x02BC, 0x0320, 0x800D, 0x80A4,
		0x8298, 0x82A5, 0x82A9, 0x82AA, 0x830E, 0x8480, 0x8482, 0x83BB, 0x85D8, 0x8649, 0x87AF, 0x87B0, 0x87B1,
		0x9211, 0x9213, 0x923A, 0x927C, 0x9286, 0x932F, 0x935C, 0x9402, 0x9C9B, 0x9C9C, 0x9C9D, 0x9C9E, 0x9C9F,
		0xA004, 0xA40B, 0xA420, 0xA430, 0xA431, 0xA435, 0xA436, 0xA437, 0xA43C, 0xA480, 0xC427, 0xC429, 0xC62F, 0xC634,
		0xC65D, 0xC68B, 0xC68C, 0xC6D2, 0xC716, 0xC71B, 0xC763, 0xC789, 0xC7A1, 0xCD31, 0xEA1C, 0xFDE8, 0xFDE9, 0xFE4C,
	} {
		for _, typ := range []uint16{2, 7} {
			cases = append(cases, leak{
				name: fmt.Sprintf("tiff tag %#04x type %d", tag, typ),
				in: tiffFileOf(func(func([]byte) uint32) []tiffTagSpec {
					return []tiffTagSpec{{tag: tag, typ: typ, raw: secret}, asciiEntry(0x0110, "MODEL-KEEP")}
				}),
				keep: "MODEL-KEEP",
			})
		}
	}
	for name, entry := range map[string]func(put func([]byte) uint32) []tiffTagSpec{
		"tiff unregistered text tag": func(func([]byte) uint32) []tiffTagSpec {
			return []tiffTagSpec{{tag: 0xFD00, typ: 2, raw: secret}}
		},
		"tiff Exif pointer that claims no values": func(put func([]byte) uint32) []tiffTagSpec {
			return []tiffTagSpec{{tag: tagExifIFD, typ: 4, isPtr: true, valBytes: putIFD(put, []tiffTagSpec{{tag: 0xA431, typ: 2, raw: secret}})}}
		},
		"tiff SubIFD pointer that claims no values": func(put func([]byte) uint32) []tiffTagSpec {
			return []tiffTagSpec{{tag: tagSubIFDs, typ: 4, isPtr: true, valBytes: putIFD(put, []tiffTagSpec{{tag: 0xA431, typ: 2, raw: secret}})}}
		},
		"tiff Interop pointer that claims no values": func(put func([]byte) uint32) []tiffTagSpec {
			return []tiffTagSpec{{tag: tagInteropIFD, typ: 4, isPtr: true, valBytes: putIFD(put, []tiffTagSpec{{tag: 0xA431, typ: 2, raw: secret}})}}
		},
		"tiff private table": func(put func([]byte) uint32) []tiffTagSpec {
			return []tiffTagSpec{long(0xFE00, putIFD(put, []tiffTagSpec{{tag: 0xFA00, typ: 2, raw: secret}}))}
		},
		"tiff private table of IFD type": func(put func([]byte) uint32) []tiffTagSpec {
			return []tiffTagSpec{{tag: 0xABCD, typ: 13, count: 1, isPtr: true, valBytes: putIFD(put, []tiffTagSpec{{tag: 0xA431, typ: 2, raw: secret}})}}
		},
		"dng private data": func(func([]byte) uint32) []tiffTagSpec {
			return []tiffTagSpec{{tag: 0xC612, typ: 1, raw: []byte{1, 6, 0, 0}}, {tag: 0xC634, typ: 1, raw: secret}}
		},
		"sony private table": func(put func([]byte) uint32) []tiffTagSpec {
			preview := secretJPEG(t)
			idc := putIFD(put, []tiffTagSpec{long(0x0201, put(preview)), long(0x0202, size32(len(preview)))})
			sr2 := putIFD(put, []tiffTagSpec{long(0x7200, 1234), {tag: 0xA431, typ: 2, raw: secret}, long(0x7240, idc)})
			return []tiffTagSpec{{tag: 0xC634, typ: 1, raw: be32(sr2)}}
		},
		"minolta private block": func(put func([]byte) uint32) []tiffTagSpec {
			block := cat([]byte("\x00TTW"), be32(size32(len(secret))), secret, []byte("\x00WBG"), be32(4), []byte("GAIN"))
			off := put(cat([]byte("\x00MRM"), be32(size32(len(block))), block))
			return []tiffTagSpec{{tag: 0xC634, typ: 1, raw: be32(off)}}
		},
	} {
		cases = append(cases, leak{name: name, in: tiffFileOf(entry)})
	}
	for name, entry := range map[string]func(put func([]byte) uint32, j []byte) []tiffTagSpec{
		"tiff thumbnail": func(put func([]byte) uint32, j []byte) []tiffTagSpec {
			return []tiffTagSpec{long(0x0201, put(j)), long(0x0202, size32(len(j)))}
		},
		"tiff preview strip": func(put func([]byte) uint32, j []byte) []tiffTagSpec {
			return []tiffTagSpec{long(0x0103, 6), long(0x0111, put(j)), long(0x0117, size32(len(j)))}
		},
		"tiff preview strip without compression": func(put func([]byte) uint32, j []byte) []tiffTagSpec {
			return []tiffTagSpec{long(0x0111, put(j)), long(0x0117, size32(len(j)))}
		},
		"tiff JPEG tiles": func(put func([]byte) uint32, j []byte) []tiffTagSpec {
			return []tiffTagSpec{
				long(0x0103, 7),
				{tag: 0x0144, typ: 4, raw: be32(put(j), put(j))},
				{tag: 0x0145, typ: 4, raw: be32(size32(len(j)), size32(len(j)))},
			}
		},
		"tiff JPEG tables": func(_ func([]byte) uint32, j []byte) []tiffTagSpec {
			return []tiffTagSpec{long(0x0103, 7), {tag: 0x015B, typ: 7, raw: j}}
		},
		"tiff damaged preview": func(put func([]byte) uint32, j []byte) []tiffTagSpec {
			bad := cat([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0xFF, 0xFF}, j)
			return []tiffTagSpec{long(0x00FE, 1), long(0x0201, put(bad)), long(0x0202, size32(len(bad)))}
		},
		"tiff preview in SubIFD": func(put func([]byte) uint32, j []byte) []tiffTagSpec {
			return []tiffTagSpec{long(tagSubIFDs, putIFD(put, []tiffTagSpec{long(0x0103, 7), long(0x0111, put(j)), long(0x0117, size32(len(j)))}))}
		},
	} {
		cases = append(cases, leak{name: name, in: tiffFileOf(func(put func([]byte) uint32) []tiffTagSpec { return entry(put, secretJPEG(t)) })})
	}
	rw2 := tiffFileOf(func(func([]byte) uint32) []tiffTagSpec {
		return []tiffTagSpec{{tag: 0x002E, typ: 7, raw: secretJPEG(t)}}
	})
	rw2[3] = 0x55
	cases = append(cases, leak{name: "panasonic JpgFromRaw", in: rw2}, leak{name: "jpeg", in: secretJPEG(t)},
		leak{name: "jpeg reserved marker", in: cat([]byte{0xFF, 0xD8}, jpegSegment(0xF0, string(secret)), encodedJPEG(t)[2:])})

	for _, typ := range []string{"tEXt", "eXIf", "caBX", "zxIf", "sPLT", "iDOT"} {
		cases = append(cases, leak{name: "png " + typ, in: pngWithChunks(t, pngChunk(typ, secret))})
	}
	cases = append(cases, leak{name: "png oversized gAMA", in: pngWithChunks(t, pngChunk("gAMA", secret))})

	vp8x := riffChunk("VP8X", []byte{0, 0, 0, 0, 7, 0, 0, 7, 0, 0})
	pixels := riffChunk("VP8L", []byte("KEEP-PIXELS!"))
	cases = append(
		cases,
		leak{name: "webp unknown chunk", in: webp(vp8x, pixels, riffChunk("ABCD", secret)), keep: "KEEP-PIXELS!"},
		leak{name: "webp unknown chunk in frame", in: webp(vp8x, riffChunk("ANMF", cat(make([]byte, 16), pixels, riffChunk("ABCD", secret)))), keep: "KEEP-PIXELS!"},
		leak{name: "webp long VP8X", in: webp(riffChunk("VP8X", append([]byte{0, 0, 0, 0, 7, 0, 0, 7, 0, 0}, secret...)), pixels), keep: "KEEP-PIXELS!"},
	)

	vendor := bytes.Repeat([]byte{0x42}, 16)
	for _, typ := range []string{"emsg", "free", "skip", "gps ", "ABCD", "prft", "udta", "meta", "uuid", "pnot", "mpvd", "PICT", "wide"} {
		b := isoBox(typ, vendor, secret)
		add := func(where string, in []byte) {
			cases = append(cases, leak{name: "clip " + typ + " " + where, in: in, movie: true})
		}
		add("top", mp4(checkedMoov(), b))
		add("in moov", mp4(checkedMoov(b)))
		add("in trak", mp4(checkedMoov(movieTrackSpec{id: 2, handler: "soun", extraTrak: b}.box())))
		add("in stbl", mp4(checkedMoov(movieTrackSpec{id: 2, handler: "soun", extraStbl: b}.box())))
		add("in sample entry", mp4(isoBox("moov", movieTrackSpec{id: 1, handler: "vide", entry: videoEntry(nil, b, []byte{0, 0, 0, 0})}.box())))
		add("in moof", mp4(checkedMoov(), isoBox("moof", b)))
		add("in traf", mp4(checkedMoov(), isoBox("moof", isoBox("traf", fullBox("tfhd", be32(1)), b))))
	}
	live, frames := liveClip(nil)
	cases = append(
		cases,
		leak{name: "clip compressor name", in: mp4(isoBox("moov", movieTrackSpec{id: 1, handler: "vide", entry: videoEntry([]byte(secretText))}.box())), movie: true},
		leak{name: "clip data reference", in: mp4(isoBox("moov", movieTrackSpec{id: 1, handler: "vide", entry: videoEntry(nil), dref: isoBox("alis", []byte{0, 0, 0, 1}, secret)}.box())), movie: true},
		leak{name: "clip table tail", in: mp4(checkedMoov(movieTrackSpec{id: 2, handler: "soun", extraStbl: fullBox("stss", be32(1, 1), secret)}.box())), movie: true},
		leak{name: "clip timed metadata", in: live, movie: true, keep: string(frames)},
	)

	jpegEntry := isoBox("jpeg", make([]byte, 78))
	jpegClip := func(frames ...[]byte) []byte {
		sizes := []uint32{}
		for _, f := range frames {
			sizes = append(sizes, size32(len(f)))
		}
		return mp4(isoBox("mdat", frames...), isoBox("moov", movieTrackSpec{id: 1, handler: "vide", entry: jpegEntry, samples: sizes, offset: 28}.box()))
	}
	cases = append(
		cases,
		leak{name: "clip of JPEG frames", in: jpegClip(secretJPEG(t), secretJPEG(t)), movie: true},
		leak{name: "clip with a damaged JPEG frame", in: jpegClip(encodedJPEG(t), secret, encodedJPEG(t)), movie: true},
		leak{name: "clip with bytes no sample uses", in: cat(live, isoBox("mdat", secret)), movie: true},
	)

	still, imageData, _ := heif()
	sequence := func(boxes ...[]byte) []byte {
		return cat(append([][]byte{isoBox("ftyp", []byte("avis\x00\x00\x00\x00avis"))}, boxes...)...)
	}
	pict := movieTrackSpec{id: 1, handler: "pict", entry: videoEntry(nil)}.box()
	cases = append(
		cases,
		leak{name: "heif top-level uuid", in: cat(still, isoBox("uuid", vendor, secret)), keep: string(imageData)},
		leak{name: "heif top-level clip", in: cat(still, isoBox("mpvd", secret)), keep: string(imageData)},
		leak{name: "heif movie next to items", in: cat(still, isoBox("moov", pict, isoBox("udta", secret))), keep: string(imageData)},
		leak{name: "heif sequence without items", in: sequence(isoBox("moov", pict, isoBox("udta", secret)), isoBox("uuid", vendor, secret))},
	)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !leaks(tc.in) {
				t.Fatal("the fixture does not hold the secret")
			}
			run := stripStillBytes
			if tc.movie {
				run = stripMovieBytes
			}
			out, err := run(tc.in)
			if err != nil {
				t.Fatalf("refused: %v", err)
			}
			if leaks(out) {
				t.Fatal("the secret survived")
			}
			if !bytes.Contains(out, []byte(tc.keep)) {
				t.Fatalf("lost %q", tc.keep)
			}
			if again, err := run(out); err != nil || !bytes.Equal(again, out) {
				t.Fatalf("cleaning twice changed the file: %v", err)
			}
		})
	}
}

// TestLiveClipTimedMetadata checks that removing the timed metadata of a Live
// Photo's clip moves nothing, and that what cannot be told apart is refused.
func TestLiveClipTimedMetadata(t *testing.T) {
	in, frames := liveClip(nil)
	out, err := stripMovieBytes(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(in) || bytes.Index(out, frames) != bytes.Index(in, frames) {
		t.Fatal("the frames moved")
	}
	if bytes.Contains(out, []byte("mebx")) || bytes.Count(out, []byte("trak")) != 1 {
		t.Fatal("the metadata track is still described")
	}
	if !bytes.Contains(out, isoBox("cdsc", be32(1, 0))) {
		t.Fatal("the reference to the removed track is still there")
	}

	for name, change := range map[string]func(video, timed *movieTrackSpec){
		"overlaps the picture":     func(_, timed *movieTrackSpec) { timed.samples[0]++ },
		"outside the media data":   func(_, timed *movieTrackSpec) { timed.offset = 0 },
		"without places":           func(_, timed *movieTrackSpec) { timed.omitPlacement = true },
		"picture without places":   func(video, _ *movieTrackSpec) { video.omitPlacement = true },
		"samples in another file":  func(_, timed *movieTrackSpec) { timed.dref = isoBox("url ", []byte{0, 0, 0, 0}) },
		"past the end of the file": func(_, timed *movieTrackSpec) { timed.offset = 1 << 30 },
	} {
		t.Run(name, func(t *testing.T) {
			in, _ := liveClip(change)
			if _, err := stripMovieBytes(in); !errors.Is(err, ErrUnsupported) {
				t.Fatalf("err = %v, want ErrUnsupported", err)
			}
		})
	}
	t.Run("in a fragmented clip", func(t *testing.T) {
		moof := isoBox("moof", isoBox("traf", fullBox("tfhd", be32(1))))
		if _, err := stripMovieBytes(cat(in, moof)); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("err = %v, want ErrUnsupported", err)
		}
	})
}

// TestFragmentNeedsTopLevelMoov: only the moov that players read can vouch for
// the track of a fragment.
func TestFragmentNeedsTopLevelMoov(t *testing.T) {
	moof := isoBox("moof", isoBox("traf", fullBox("tfhd", be32(1))))
	for name, in := range map[string][]byte{
		"moov inside moov": mp4(isoBox("moov", checkedMoov()), moof),
		"moov inside trak": mp4(isoBox("moov", isoBox("trak", checkedMoov())), moof),
		"two moov boxes":   mp4(isoBox("moov"), checkedMoov(), moof),
	} {
		if _, err := stripMovieBytes(in); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: err = %v, want ErrUnsupported", name, err)
		}
	}
}

// TestStripWorkIsBounded feeds input whose cost would explode if work grew
// faster than size. The bound is far above what any machine needs.
func TestStripWorkIsBounded(t *testing.T) {
	bo := binary.BigEndian
	// Chained GPS tables, each value placed before the last one.
	const tables, entries = 60, 4000
	gps := []byte{'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1, 0x88, 0x25, 0, 4, 0, 0, 0, 1, 0, 0, 0, 26, 0, 0, 0, 0}
	size := len(gps) + tables*(2+12*entries+4)
	for i := range tables {
		gps = bo.AppendUint16(gps, entries)
		for j := range entries {
			gps = append(gps, 0, 2, 0, 5, 0, 0, 0, 1)
			gps = bo.AppendUint32(gps, size32(size-8*(i*entries+j+1)))
		}
		next := uint32(0)
		if i+1 < tables {
			next = size32(len(gps) + 4)
		}
		gps = bo.AppendUint32(gps, next)
	}
	// An iloc whose extents take up no bytes.
	iloc := []byte{0, 0, 0, 0, 0, 0, 0xFF, 0xFF}
	for range 0xFFFF {
		iloc = append(iloc, 0, 1, 0, 0, 0xFF, 0xFF)
	}
	heic := cat(isoBox("ftyp", []byte("heic\x00\x00\x00\x00mif1heic")),
		isoBox("meta", []byte{0, 0, 0, 0}, isoBox("iinf", []byte{0, 0, 0, 0, 0, 1}, infe(1, "Exif", "")), isoBox("iloc", iloc)))
	// Many strips that all name the same JPEG, one byte shorter each time.
	picture := cat([]byte{0xFF, 0xD8}, jpegSegment(0xDA, "\x01"), bytes.Repeat([]byte{0x55}, 1<<20))
	strips := tiffFileOf(func(put func([]byte) uint32) []tiffTagSpec {
		off := put(picture)
		var offs, lens []uint32
		for i := range 1 << 16 {
			offs, lens = append(offs, off), append(lens, size32(len(picture)-i))
		}
		return []tiffTagSpec{long(0x0103, 7), {tag: 0x0111, typ: 4, raw: be32(offs...)}, {tag: 0x0117, typ: 4, raw: be32(lens...)}}
	})
	for name, in := range map[string][]byte{"gps chain": gps, "heif extents": heic, "strips": strips} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = stripStillBytes(in)
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: %d bytes took more than 10 s", name, len(in))
		}
	}
}

func TestStrippedPicturesStillDecode(t *testing.T) {
	want, err := jpeg.Decode(bytes.NewReader(encodedJPEG(t)))
	if err != nil {
		t.Fatal(err)
	}
	preview := secretJPEG(t)
	var at uint32
	in := tiffFileOf(func(put func([]byte) uint32) []tiffTagSpec {
		at = put(preview)
		return []tiffTagSpec{long(0x0201, at), long(0x0202, size32(len(preview)))}
	})
	out := strip(t, in)
	got, err := jpeg.Decode(bytes.NewReader(out[at:]))
	if err != nil || got.Bounds() != want.Bounds() || got.At(3, 5) != want.At(3, 5) {
		t.Fatalf("preview does not decode alike: %v", err)
	}
	if exif := bytes.Index(out[at:], []byte("Exif\x00\x00")); exif < 0 || exifOrientation(out[int(at)+exif:]) != 6 {
		t.Fatal("preview lost its orientation")
	}
	if _, err := png.Decode(bytes.NewReader(strip(t, pngWithChunks(t, pngChunk("caBX", secret))))); err != nil {
		t.Fatalf("png does not decode: %v", err)
	}
	leaf := tiffFileOf(func(func([]byte) uint32) []tiffTagSpec { return []tiffTagSpec{{tag: 0x8606, typ: 7, raw: secret}} })
	if _, err := stripStillBytes(leaf); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Leaf private data: err = %v, want ErrUnsupported", err)
	}
	if _, err := stripStillBytes(pngWithChunks(t, pngChunk("ABCD", secret))); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unknown critical png chunk: err = %v, want ErrUnsupported", err)
	}
}

// TestSonyPrivateTableStaysReadable: decoders find the white balance through
// this table, so its pointer and its other entries must not change.
func TestSonyPrivateTableStaysReadable(t *testing.T) {
	var sr2 uint32
	in := tiffFileOf(func(put func([]byte) uint32) []tiffTagSpec {
		sr2 = putIFD(put, []tiffTagSpec{long(0x7200, 0x1234), long(0x7201, 0x5678), long(0x7221, 0x9ABC)})
		return []tiffTagSpec{asciiEntry(0x010F, "SONY"), {tag: 0xC634, typ: 1, raw: be32(sr2)}}
	})
	if out := strip(t, in); !bytes.Equal(out, in) {
		t.Fatal("a Sony table without anything to hide was changed")
	}
	link := sr2 + 2 + 3*12
	binary.BigEndian.PutUint32(in[link:], 0xFFFFFF00)
	want := bytes.Clone(in)
	clear(want[link : link+4])
	if out := strip(t, in); !bytes.Equal(out, want) {
		t.Fatal("a stray value after a Sony table was not cleared")
	}
}

// TestCleanedClipPlays builds a clip with ffmpeg, adds a Live Photo's metadata
// track to it, and compares what ffmpeg decodes before and after.
func TestCleanedClipPlays(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is not installed")
	}
	dir := t.TempDir()
	run := func(args ...string) []byte {
		t.Helper()
		var stderr bytes.Buffer
		cmd := exec.CommandContext(t.Context(), ff, append([]string{"-v", "error", "-y"}, args...)...) //nolint:gosec // G204: ffmpeg from PATH on test files.
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil || stderr.Len() > 0 {
			t.Fatalf("ffmpeg %v: %v %s", args, err, stderr.Bytes())
		}
		return out
	}
	for _, audio := range []string{"aac", "pcm_s16le", "pcm_s16be", "alac"} {
		t.Run(audio, func(t *testing.T) {
			path := filepath.Join(dir, audio+".mov")
			run("-f", "lavfi", "-i", "testsrc=size=64x64:rate=10:duration=2", "-f", "lavfi", "-i", "sine=duration=2",
				"-c:v", "mpeg4", "-c:a", audio, "-ac", "2", "-timecode", "01:02:03:04",
				"-metadata", "location="+secretPlace, "-metadata", "comment="+secretText, path)
			clip, err := os.ReadFile(path) //nolint:gosec // G304: a file this test wrote.
			if err != nil {
				t.Fatal(err)
			}
			in := addTimedMetadata(t, clip)
			if !leaks(in) {
				t.Fatal("the fixture does not hold the secret")
			}
			out, err := stripMovieBytes(in)
			if err != nil {
				t.Fatal(err)
			}
			if leaks(out) || len(out) != len(in) {
				t.Fatalf("leaks %v, %d bytes from %d", leaks(out), len(out), len(in))
			}
			frames := func(name string, data []byte) []byte {
				path := filepath.Join(dir, name)
				if err := os.WriteFile(path, data, 0o600); err != nil {
					t.Fatal(err)
				}
				return run("-i", path, "-map", "0:v", "-map", "0:a", "-f", "framemd5", "-")
			}
			before, after := frames("before.mov", in), frames("after.mov", out)
			if bytes.Count(after, []byte("\n0,")) != 20 || !bytes.Equal(before, after) {
				t.Fatalf("decoded differently:\n%s\n%s", before, after)
			}
		})
	}
}

// addTimedMetadata adds a metadata track to a clip whose moov comes last.
func addTimedMetadata(t *testing.T, clip []byte) []byte {
	t.Helper()
	at := bytes.LastIndex(clip, []byte("moov")) - 4
	if at < 0 || int(binary.BigEndian.Uint32(clip[at:])) != len(clip)-at {
		t.Fatal("the moov box is not the last one")
	}
	mdat := isoBox("mdat", secret, secret)
	_, moovBody := clip[:at], clip[at+8:]
	timed := movieTrackSpec{
		id: 9, handler: "meta", samples: []uint32{size32(len(secret)), size32(len(secret))}, offset: size32(at + 8),
		entry:  isoBox("mebx", make([]byte, 8), isoBox("keys", isoBox("\x00\x00\x00\x01", isoBox("keyd", []byte("mdta"), secret)))),
		refTyp: "cdsc", refs: []uint32{1},
	}
	return cat(clip[:at], mdat, isoBox("moov", moovBody, timed.box()))
}

// TestEmptyTrackReferenceGoes: a reference left without a track would make
// players look for one.
func TestEmptyTrackReferenceGoes(t *testing.T) {
	in, _ := liveClip(func(video, _ *movieTrackSpec) { video.refTyp, video.refs = "chap", []uint32{2} })
	out, err := stripMovieBytes(in)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out, []byte("chap")) || !bytes.Contains(out, isoBox("free", be32(0))) {
		t.Fatal("the reference to the removed track is still there")
	}
}
