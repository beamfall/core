package ffmpeg

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestStartHLSSegmentsRestartKeepsAbsoluteDecodeTime restarts an encode at a
// later segment and checks every segment's video tfdt baseMediaDecodeTime sits
// at its playlist position on one absolute timeline, and that the restart
// rewrites a byte-identical init.mp4 (CORE-2698). Before frag_discont each
// process started tfdt at 0, so the restarted segment 3 claimed decode time 0.
func TestStartHLSSegmentsRestartKeepsAbsoluteDecodeTime(t *testing.T) {
	requireSegmentFFmpeg(t)
	root := t.TempDir()
	src := filepath.Join(root, "film.mp4")
	synthesizeSegmentSource(t, src,
		"-f", "lavfi", "-i", "testsrc=size=64x64:rate=25:duration=12",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=12",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac")
	const segmentSeconds = 2
	initFiles := map[int][]byte{}
	for _, start := range []int{0, 3} {
		// A restart's offset keeps every timestamp positive, so its tfdt is
		// the segment's exact position (within a 25 fps frame). The first run
		// starts at 0, where FFmpeg shifts the whole output later by the
		// largest negative decode time (B-frame reorder, AAC priming), about
		// 0.1s for this encode.
		tolerance := 0.04
		if start == 0 {
			tolerance = 0.25
		}
		dir := filepath.Join(root, fmt.Sprintf("run%d", start))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		proc, err := New().StartHLSSegments(context.Background(), src, dir, start, segmentSeconds, Rendition{Height: 64})
		if err != nil {
			t.Fatal(err)
		}
		if err := proc.Wait(); err != nil {
			t.Fatalf("encode from segment %d: %v", start, err)
		}
		initData, err := os.ReadFile(filepath.Join(dir, "init.mp4")) // #nosec G304 -- output under this test's t.TempDir()
		if err != nil {
			t.Fatal(err)
		}
		initFiles[start] = initData
		videoTrack, timescale := initVideoTrack(t, initData)
		previous := -1.0
		for segment := start; segment < start+3; segment++ {
			data, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("seg%05d.m4s", segment))) // #nosec G304 -- output under this test's t.TempDir()
			if err != nil {
				t.Fatalf("run from %d: %v", start, err)
			}
			decodeTime, ok := fragmentDecodeTimes(t, data)[videoTrack]
			if !ok {
				t.Fatalf("run from %d: segment %d has no video tfdt", start, segment)
			}
			seconds := float64(decodeTime) / float64(timescale)
			if want := float64(segment * segmentSeconds); seconds < want || seconds-want > tolerance {
				t.Fatalf("run from %d: segment %d video tfdt = %.3fs, want its playlist position %.3fs", start, segment, seconds, want)
			}
			if seconds <= previous {
				t.Fatalf("run from %d: segment %d tfdt %.3fs does not follow %.3fs", start, segment, seconds, previous)
			}
			previous = seconds
		}
	}
	if !bytes.Equal(initFiles[0], initFiles[3]) {
		t.Fatal("the restarted run wrote an init.mp4 that differs from the first run's")
	}
}

// eachMP4Box calls fn with the type and payload of each box in b.
func eachMP4Box(t *testing.T, b []byte, fn func(typ string, payload []byte)) {
	t.Helper()
	for len(b) >= 8 {
		size, header := uint64(binary.BigEndian.Uint32(b)), uint64(8)
		if size == 1 && len(b) >= 16 {
			size, header = binary.BigEndian.Uint64(b[8:]), 16
		} else if size == 0 {
			size = uint64(len(b))
		}
		if size < header || size > uint64(len(b)) {
			t.Fatalf("malformed %q box of size %d in %d bytes", b[4:8], size, len(b))
		}
		fn(string(b[4:8]), b[header:size])
		b = b[size:]
	}
}

// initVideoTrack returns the track ID and media timescale of the video track
// in an fMP4 init segment.
func initVideoTrack(t *testing.T, init []byte) (uint32, uint32) {
	t.Helper()
	var track, timescale uint32
	eachMP4Box(t, init, func(typ string, moov []byte) {
		if typ != "moov" {
			return
		}
		eachMP4Box(t, moov, func(typ string, trak []byte) {
			if typ != "trak" {
				return
			}
			var id, scale uint32
			var video bool
			eachMP4Box(t, trak, func(typ string, body []byte) {
				switch typ {
				case "tkhd":
					id = binary.BigEndian.Uint32(body[fullBoxField(body, 12, 20):])
				case "mdia":
					eachMP4Box(t, body, func(typ string, body []byte) {
						switch typ {
						case "mdhd":
							scale = binary.BigEndian.Uint32(body[fullBoxField(body, 12, 20):])
						case "hdlr":
							video = string(body[8:12]) == "vide"
						}
					})
				}
			})
			if video {
				track, timescale = id, scale
			}
		})
	})
	if timescale == 0 {
		t.Fatal("init.mp4 has no video track")
	}
	return track, timescale
}

// fullBoxField is the payload offset of a tkhd/mdhd field that sits at v0 in a
// version-0 box and at v1 in a version-1 box.
func fullBoxField(body []byte, v0, v1 int) int {
	if body[0] == 1 {
		return v1
	}
	return v0
}

// fragmentDecodeTimes maps each track ID to the tfdt of its first fragment in
// a media segment.
func fragmentDecodeTimes(t *testing.T, segment []byte) map[uint32]uint64 {
	t.Helper()
	times := map[uint32]uint64{}
	eachMP4Box(t, segment, func(typ string, moof []byte) {
		if typ != "moof" {
			return
		}
		eachMP4Box(t, moof, func(typ string, traf []byte) {
			if typ != "traf" {
				return
			}
			var id uint32
			eachMP4Box(t, traf, func(typ string, body []byte) {
				switch typ {
				case "tfhd":
					id = binary.BigEndian.Uint32(body[4:])
				case "tfdt":
					if _, seen := times[id]; seen {
						return
					}
					if body[0] == 1 {
						times[id] = binary.BigEndian.Uint64(body[4:])
					} else {
						times[id] = uint64(binary.BigEndian.Uint32(body[4:]))
					}
				}
			})
		})
	})
	return times
}
