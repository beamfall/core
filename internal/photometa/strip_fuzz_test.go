package photometa

import (
	"bytes"
	"errors"
	"testing"
)

// FuzzStrip checks that hostile input never panics, hangs or fails with
// anything but the two errors that callers know, and that what comes out is a
// file that needs no more cleaning.
func FuzzStrip(f *testing.F) {
	live, _ := liveClip(nil)
	still, _, _ := heif()
	f.Add(live, true)
	f.Add(mp4(checkedMoov(), isoBox("moof", isoBox("traf", fullBox("tfhd", be32(1))), isoBox("emsg", secret))), true)
	f.Add(still, false)
	f.Add(secretJPEG(f), false)
	f.Add(webp(riffChunk("VP8X", make([]byte, 10)), riffChunk("ANMF", make([]byte, 24))), false)
	f.Add(tiffFileOf(func(put func([]byte) uint32) []tiffTagSpec {
		j := secretJPEG(f)
		return []tiffTagSpec{
			long(0x0103, 7), long(0x0111, put(j)), long(0x0117, size32(len(j))),
			long(tagExifIFD, putIFD(put, []tiffTagSpec{{tag: 0xA431, typ: 2, raw: secret}})),
			{tag: 0xC634, typ: 1, raw: be32(putIFD(put, []tiffTagSpec{long(0x7200, 1)}))},
		}
	}), false)
	f.Fuzz(func(t *testing.T, in []byte, movie bool) {
		run := stripStillBytes
		if movie {
			run = stripMovieBytes
		}
		out, err := run(in)
		if err != nil {
			if !errors.Is(err, ErrMalformed) && !errors.Is(err, ErrUnsupported) {
				t.Fatalf("unexpected error: %v", err)
			}
			return
		}
		if len(out) > len(in)+64 {
			t.Fatalf("%d bytes became %d", len(in), len(out))
		}
		if again, err := run(out); err == nil && !bytes.Equal(again, out) {
			t.Fatal("cleaning twice changed the file")
		}
	})
}
