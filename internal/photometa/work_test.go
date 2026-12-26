package photometa

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"runtime"
	"testing"
)

// meter counts what is asked of a source.
type meter struct {
	src          io.ReaderAt
	calls, bytes int64
}

func (m *meter) ReadAt(p []byte, off int64) (int, error) {
	m.calls++
	m.bytes += int64(len(p))
	return m.src.ReadAt(p, off)
}

// tiled is a file with a head followed by copies of one block.
type tiled struct {
	head, block []byte
	size        int64
}

func (f tiled) ReadAt(p []byte, off int64) (int, error) {
	n := 0
	for n < len(p) && off < f.size {
		from := f.head
		at := off
		if at >= int64(len(f.head)) {
			from, at = f.block, (at-int64(len(f.head)))%int64(len(f.block))
		}
		got := copy(p[n:], from[at:])
		n, off = n+got, off+int64(got)
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// work reports what cleaning a file costs.
type work struct {
	calls, read, allocated, allocations int64
	pieces                              int
	err                                 error
}

func measure(src io.ReaderAt, size int64, strip func(io.ReaderAt, int64) (*View, error)) work {
	m := &meter{src: src}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	v, err := strip(m, size)
	runtime.ReadMemStats(&after)
	w := work{
		calls: m.calls, read: m.bytes, err: err,
		allocated:   int64(after.TotalAlloc - before.TotalAlloc), //nolint:gosec // G115: far below the limit.
		allocations: int64(after.Mallocs - before.Mallocs),       //nolint:gosec // G115: far below the limit.
	}
	if v != nil {
		w.pieces = len(v.pieces)
	}
	return w
}

func repeat32(v uint32, n int) []byte { return bytes.Repeat(be32(v), n) }

// chainedTIFF has as many tables as asked, one after the other, each with the
// same entries. Values longer than four bytes are shared.
func chainedTIFF(tables int, entries func(put func([]byte) uint32) []tiffTagSpec) []byte {
	bo := binary.BigEndian
	b := []byte{'M', 'M', 0, 42, 0, 0, 0, 0}
	put := func(data []byte) uint32 {
		off := size32(len(b))
		b = append(b, data...)
		return off
	}
	specs := entries(put)
	for i, e := range specs {
		if !e.isPtr && len(e.raw) > 4 {
			unit := int(tiffTypeSize[e.typ])
			specs[i] = tiffTagSpec{tag: e.tag, typ: e.typ, count: size32(len(e.raw) / unit), isPtr: true, valBytes: put(e.raw)}
		}
	}
	link := 4
	for range tables {
		at := putIFD(put, specs)
		bo.PutUint32(b[link:], at)
		link = len(b) - 4
	}
	return b
}

// chunkTracks is a clip with a picture track and as many removed ones as asked, each
// with one-byte samples in chunks of their own, step bytes apart.
func chunkTracks(removed, chunks int, step uint32) []byte {
	mdat := make([]byte, 4<<20)
	ftyp := isoBox("ftyp", []byte("qt  \x00\x00\x00\x00qt  "))
	first := size32(len(ftyp) + 8)
	track := func(handler, entry string, offsets []uint32) []byte {
		return isoBox("trak", isoBox("tkhd", make([]byte, 84)),
			isoBox("mdia", fullBox("mdhd", be32(0, 0, 100, 100, 0)),
				fullBox("hdlr", be32(0), []byte(handler), make([]byte, 12)),
				isoBox("minf", isoBox("stbl",
					fullBox("stsd", be32(1), isoBox(entry, make([]byte, 78))),
					fullBox("stsz", be32(1, size32(len(offsets)))),
					fullBox("stsc", be32(1, 1, 1, 1)),
					fullBox("stco", be32(size32(len(offsets))), be32(offsets...))))))
	}
	offsets := make([]uint32, chunks)
	for i := range offsets {
		offsets[i] = first + 1 + size32(i)*step
	}
	tracks := [][]byte{track("vide", "avc1", []uint32{first})}
	for range removed {
		tracks = append(tracks, track("meta", "mebx", offsets))
	}
	return cat(ftyp, isoBox("mdat", mdat), isoBox("moov", tracks...))
}

func sharedTiles(tile []byte) []byte {
	return chainedTIFF(8, func(put func([]byte) uint32) []tiffTagSpec {
		at := put(tile)
		return []tiffTagSpec{{tag: 0x0144, typ: 4, raw: repeat32(at, 10_000)}, {tag: 0x0145, typ: 4, raw: repeat32(size32(len(tile)), 10_000)}}
	})
}

func jpegTrack(size uint32, samples, offset int) []byte {
	return isoBox("trak", isoBox("tkhd", make([]byte, 84)),
		isoBox("mdia", fullBox("mdhd", be32(0, 0, 100, 100, 0)),
			fullBox("hdlr", be32(0), []byte("vide"), make([]byte, 12)),
			isoBox("minf", isoBox("stbl",
				fullBox("stsd", be32(1), isoBox("jpeg", make([]byte, 78))),
				fullBox("stsz", be32(size, size32(samples))),
				fullBox("stsc", be32(1, 1, size32(samples), 1)),
				fullBox("stco", be32(1, size32(offset)))))))
}

// TestHostileWorkIsBounded: no list, count or offset may make the work grow
// beyond a small multiple of the size of the file.
func TestHostileWorkIsBounded(t *testing.T) {
	soi := []byte{0xFF, 0xD8, 0xFF, 0xD9}
	frames := func(sample uint32, unit []byte) []byte {
		const samples = 4_190_000
		return mp4(isoBox("moov", jpegTrack(sample, samples, 0x200)), isoBox("mdat", bytes.Repeat(unit, samples*int(sample)/len(unit)+0x400)))
	}
	segment := []byte{0xFF, 0xFE, 0, 3, 'x'}
	cases := map[string]struct {
		in    []byte
		movie bool
		serve bool
	}{
		"tables sharing strips without a length": {in: chainedTIFF(40, func(put func([]byte) uint32) []tiffTagSpec {
			at := put(soi)
			return []tiffTagSpec{long(0x00FE, 1), long(0x0103, 7), {tag: 0x0111, typ: 4, raw: repeat32(at, 1<<18)}, {tag: 0x0117, typ: 3, raw: make([]byte, 1<<19)}}
		})},
		"tables sharing damaged strips": {in: chainedTIFF(40, func(put func([]byte) uint32) []tiffTagSpec {
			at := put(cat([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0xFF, 0xFF}, make([]byte, 100)))
			return []tiffTagSpec{long(0x00FE, 1), long(0x0103, 7), {tag: 0x0111, typ: 4, raw: repeat32(at, 1<<17)}, {tag: 0x0117, typ: 3, raw: bytes.Repeat([]byte{0, 100}, 1<<17)}}
		})},
		"tables sharing strips that are no JPEG": {in: chainedTIFF(60, func(func([]byte) uint32) []tiffTagSpec {
			return []tiffTagSpec{long(0x0103, 7), {tag: 0x0111, typ: 4, raw: repeat32(8, 1<<18)}}
		})},
		"minolta blocks read again and again": {in: tiffFileOf(func(put func([]byte) uint32) []tiffTagSpec {
			block := bytes.Repeat([]byte("\x00PRD\x00\x00\x00\x00"), 60)
			at := put(cat([]byte("\x00MRM"), be32(size32(len(block))), block))
			var entries []tiffTagSpec
			for range 4000 {
				entries = append(entries, tiffTagSpec{tag: tagSonyMRWInfo, typ: 7, count: size32(len(block) + 8), isPtr: true, valBytes: at})
			}
			return []tiffTagSpec{{tag: tagDNGPrivateData, typ: 1, raw: be32(putIFD(put, entries))}}
		}), serve: true},
		"one-byte frames":             {in: frames(1, []byte{0xFF}), movie: true},
		"four-byte frames":            {in: frames(4, soi), movie: true},
		"four-byte damaged frames":    {in: frames(4, []byte{0xFF, 0xD8, 0xFF, 0xE1}), movie: true},
		"jpeg of markers":             {in: cat([]byte{0xFF, 0xD8}, bytes.Repeat([]byte{0xFF, 0x01}, 5_000_000), []byte{0xFF, 0xD9}), serve: true},
		"jpeg of comments":            {in: cat([]byte{0xFF, 0xD8}, bytes.Repeat(segment, 2_000_000), []byte{0xFF, 0xD9}), serve: true},
		"jpeg of comments and tables": {in: cat([]byte{0xFF, 0xD8}, bytes.Repeat(cat(segment, []byte{0xFF, 0xDD, 0, 4, 0, 1}), 1_000_000), []byte{0xFF, 0xD9})},
		"preview of comments": {in: tiffFileOf(func(put func([]byte) uint32) []tiffTagSpec {
			j := cat([]byte{0xFF, 0xD8}, bytes.Repeat(segment, 2_000_000), []byte{0xFF, 0xD9})
			return []tiffTagSpec{long(0x0201, put(j)), long(0x0202, size32(len(j)))}
		})},
		"removed tracks sharing a sample": {in: chunkTracks(9, 250_000, 0), movie: true},
		"removed track sharing a sample":  {in: chunkTracks(1, 250_000, 0), movie: true, serve: true},
		"removed tracks sharing samples":  {in: chunkTracks(2, 250_000, 7), movie: true, serve: true},
		"many pictures in a sample":       {in: cat(isoBox("mdat", bytes.Repeat(soi, 5<<20)), isoBox("moov", jpegTrack(20<<20, 1, 8))), movie: true},
		"tables sharing WebP tiles":       {in: sharedTiles(webp(riffChunk("VP8L", make([]byte, 100_000))))},
		"tables sharing JPEG XL tiles":    {in: sharedTiles(cat([]byte(jxlSignature), bytes.Repeat(isoBox("jxlp"), 10_000)))},
		"webp frame of empty chunks":      {in: webp(riffChunk("VP8X", make([]byte, 10)), riffChunk("ANMF", cat(make([]byte, 16), bytes.Repeat([]byte("ABCD\x00\x00\x00\x00VP8 \x00\x00\x00\x00"), 1<<20))))},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			strip := Strip
			if tc.movie {
				strip = StripMovie
			}
			size := int64(len(tc.in))
			w := measure(bytes.NewReader(tc.in), size, strip)
			t.Logf("%.1f MB: %d reads of %.1f MB, %.1f MB in %d allocations, %d pieces, %v",
				float64(size)/1e6, w.calls, float64(w.read)/1e6, float64(w.allocated)/1e6, w.allocations, w.pieces, w.err)
			if tc.serve != (w.err == nil) || w.err != nil && !errors.Is(w.err, ErrUnsupported) && !errors.Is(w.err, ErrMalformed) {
				t.Errorf("err = %v", w.err)
			}
			if w.read > 6*size+4<<20 {
				t.Errorf("read %d bytes of %d", w.read, size)
			}
			if w.calls > 3<<20 {
				t.Errorf("%d reads", w.calls)
			}
			if w.allocated > 12*size+8<<20 {
				t.Errorf("allocated %d bytes for %d", w.allocated, size)
			}
		})
	}
}

// TestLongMotionJPEGPasses: two hours at 60 frames a second must stay within the
// limits that stop a hostile clip.
func TestLongMotionJPEGPasses(t *testing.T) {
	const count = 2 * 60 * 60 * 60
	frame := cat([]byte{0xFF, 0xD8}, jpegSegment(0xE0, "AVI1"+secretText), jpegSegment(0xFE, secretText), encodedJPEG(t)[2:])
	frame = append(frame, make([]byte, 1024-len(frame))...)
	ftyp := isoBox("ftyp", []byte("qt  \x00\x00\x00\x00qt  "))
	head := cat(ftyp, isoBox("moov", jpegTrack(1024, count, 0)), be32(8+count*1024), []byte("mdat"))
	head = cat(ftyp, isoBox("moov", jpegTrack(1024, count, len(head))), be32(8+count*1024), []byte("mdat"))
	file := tiled{head: head, block: frame, size: int64(len(head)) + count*1024}
	w := measure(file, file.size, func(src io.ReaderAt, size int64) (*View, error) {
		v, err := StripMovie(src, size)
		if err != nil {
			return nil, err
		}
		last := make([]byte, 1024)
		if _, err := v.Seek(-1024, io.SeekEnd); err != nil {
			return nil, err
		}
		if _, err := io.ReadFull(v, last); err != nil {
			return nil, err
		}
		if leaks(last) || !bytes.HasPrefix(last, []byte{0xFF, 0xD8, 0xFF}) {
			return nil, errors.New("the last frame is not clean")
		}
		return v, nil
	})
	t.Logf("%d reads of %d MB, %d MB in %d allocations", w.calls, w.read>>20, w.allocated>>20, w.allocations)
	if w.err != nil {
		t.Fatal(w.err)
	}
	if w.allocations > count/10 || w.read > 2*file.size {
		t.Fatalf("%d allocations and %d bytes read for %d frames", w.allocations, w.read, count)
	}
}

// TestManyTilesPass: a big tiled RAW stays within the limits as well.
func TestManyTilesPass(t *testing.T) {
	tile := encodedJPEG(t)
	in := tiffFileOf(func(put func([]byte) uint32) []tiffTagSpec {
		var offs, lens []uint32
		for range 5000 {
			offs, lens = append(offs, put(tile)), append(lens, size32(len(tile)))
		}
		return []tiffTagSpec{long(0x0103, 7), {tag: 0x0144, typ: 4, raw: be32(offs...)}, {tag: 0x0145, typ: 4, raw: be32(lens...)}}
	})
	if out := strip(t, in); !bytes.Equal(out, in) {
		t.Fatal("clean tiles were changed")
	}
}

// frames64 is a source that has to decrypt a whole frame for every read, like that
// of an encrypted library.
type frames64 struct {
	src   []byte
	reads int
}

func (f *frames64) ReadAt(p []byte, off int64) (int, error) {
	f.reads += int((off+int64(len(p))-1)>>16-off>>16) + 1
	return bytes.NewReader(f.src).ReadAt(p, off)
}

// TestEncryptedFramesAreReadOnce: small reads all over a file must not have the
// same frame decrypted again and again.
func TestEncryptedFramesAreReadOnce(t *testing.T) {
	// Offsets that jump back and forth over the file.
	jumping := func(count, size, tile int, open []byte) []byte {
		return tiffFileOf(func(put func([]byte) uint32) []tiffTagSpec {
			body := make([]byte, size)
			for i := 0; i+len(open) < size && len(open) > 0; i += tile {
				copy(body[i:], open)
			}
			first := put(body)
			offs, lens := make([]uint32, count), make([]uint32, count)
			for i := range offs {
				offs[i], lens[i] = first+size32((i*7919)%count*(size/count)), size32(tile)
			}
			return []tiffTagSpec{long(0x0103, 7), {tag: 0x0144, typ: 4, raw: be32(offs...)}, {tag: 0x0145, typ: 4, raw: be32(lens...)}}
		})
	}
	tile := encodedJPEG(t)
	cases := map[string][]byte{
		"many offsets":   jumping(262_000, 2<<20, 8, nil),
		"ordinary tiles": jumping(8000, 32<<20, 4<<10, tile),
		"png chunks":     pngWithChunks(t, bytes.Repeat(cat(be32(size32(len(secret))), []byte("tEXt"), secret, be32(0)), 100_000)),
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			src := &frames64{src: in}
			v, err := Strip(src, int64(len(in)))
			if err != nil {
				t.Fatal(err)
			}
			frames := len(in)>>16 + 1
			t.Logf("%d reads for %d frames", src.reads, frames)
			if src.reads > 4*frames+16 {
				t.Errorf("%d frames were decrypted for a file of %d", src.reads, frames)
			}
			src.reads = 0
			if _, err := io.CopyBuffer(struct{ io.Writer }{io.Discard}, struct{ io.Reader }{v}, make([]byte, 4<<10)); err != nil {
				t.Fatal(err)
			}
			if src.reads > 2*frames+16 {
				t.Errorf("serving decrypted %d frames of %d", src.reads, frames)
			}
		})
	}

	// Tables that each touch the whole file must not have it read each time.
	const size = 8 << 20
	in := chainedTIFF(60, func(put func([]byte) uint32) []tiffTagSpec {
		first := put(make([]byte, size))
		var offs []uint32
		for at := uint32(0); at < size; at += 32 << 10 {
			offs = append(offs, first+at)
		}
		return []tiffTagSpec{{tag: 0x0111, typ: 4, raw: be32(offs...)}}
	})
	w := measure(bytes.NewReader(in), int64(len(in)), Strip)
	if !errors.Is(w.err, ErrUnsupported) || w.read > 8*int64(len(in))+16<<20 {
		t.Errorf("read %d bytes of %d, err = %v", w.read, len(in), w.err)
	}
}

func TestBlockCacheReads(t *testing.T) {
	data := make([]byte, 5*blockSize+123)
	for i := range data {
		data[i] = byte(i * 31 >> 3)
	}
	c := newBlockCache(bytes.NewReader(data), int64(len(data)))
	c.unlimited = true
	for i := range 4000 {
		off, n := i*104729%(len(data)+50), i*7907%(3*blockSize)
		got := make([]byte, n)
		read, err := c.ReadAt(got, int64(off))
		want := make([]byte, n)
		wanted, wantErr := bytes.NewReader(data).ReadAt(want, int64(off))
		if n > 0 && (read != wanted || !bytes.Equal(got, want) || (err == nil) != (wantErr == nil && wanted == n)) {
			t.Fatalf("ReadAt(%d bytes, %d) = %d, %v, want %d, %v", n, off, read, err, wanted, wantErr)
		}
	}
	broken := errors.New("broken")
	c = newBlockCache(failingAt{bytes.NewReader(data), broken}, int64(len(data)))
	for range 2 {
		if _, err := c.ReadAt(make([]byte, 10), blockSize+5); !errors.Is(err, broken) {
			t.Fatalf("err = %v, want the source's", err)
		}
	}
}

type failingAt struct {
	io.ReaderAt
	err error
}

func (f failingAt) ReadAt(p []byte, off int64) (int, error) {
	if off >= blockSize {
		return 0, f.err
	}
	return f.ReaderAt.ReadAt(p, off)
}
