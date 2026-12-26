package photometa

import (
	"encoding/binary"
	"io"
)

// movieFirstBoxes are the box types a QuickTime/MP4 clip or fragment can open
// with: ftyp, styp, uuid, moof, or a classic QuickTime top-level atom in a file
// that predates ftyp.
var movieFirstBoxes = map[string]bool{
	"ftyp": true, "styp": true, "uuid": true, "moof": true,
	"moov": true, "mdat": true, "wide": true, "free": true, "skip": true, "pnot": true,
}

// safeAVHandlers is the allowlist of track handler types whose samples are
// pure audio or video; auxv is an auxiliary picture track such as alpha or
// depth, and pict an image sequence. Any other track (including meta, mdta,
// gpmd, camm, rtmd, priv, text, subt, tmcd) is removed.
var safeAVHandlers = boxSet("vide", "auxv", "pict", "soun")

// safeVideoEntries and safeAudioEntries are the allowlists of sample-entry
// fourCCs accepted inside the stsd of such a track. Others (including gpmd,
// camm, rtmd, priv, meta, mebx, mdta) fail closed with ErrUnsupported.
var (
	safeVideoEntries = boxSet("avc1", "avc2", "avc3", "avc4", "hvc1", "hev1", "dvh1", "dvhe",
		"av01", "vp08", "vp09", "mp4v", "jpeg", "mjpa", "mjpb",
		"apch", "apcn", "apcs", "apco", "ap4h", "ap4x", "encv")
	safeAudioEntries = boxSet("mp4a", "ac-3", "ec-3", "alac", "flac", "Opus",
		"lpcm", "sowt", "twos", "ulaw", "alaw", "samr", "sawb", "in24", "in32", "fl32", "fl64", "enca")
)

// uncompressedAudio maps the sample entries of plain sound to the bytes of one
// sample of one channel, or 0 where the entry says how many bits it has.
var uncompressedAudio = map[string]int64{
	"lpcm": 0, "sowt": 0, "twos": 0, "ulaw": 1, "alaw": 1, "in24": 3, "in32": 4, "fl32": 4, "fl64": 8,
}

// StripMovie inspects the QuickTime/MP4 clip in source (size bytes) and returns a
// View that keeps only the boxes playback needs. Every other box (udta, meta,
// uuid, emsg, free, anything unknown) is renamed "free" and zeroed in place, at
// the top level or nested, so no byte offset moves (CORE-4303, CORE-5045). A
// track that is neither picture nor sound, such as the timed metadata in a Live
// Photo's clip, is removed the same way and its samples are zeroed, as is media
// data that no remaining sample uses. It returns an error wrapping
// ErrUnsupported when the bytes do not open with a recognised QuickTime/MP4
// box, when a track has a sample entry outside the allowlist, when the samples
// of a removed track cannot be told apart from those that stay, or when a
// fragment (moof) references a track without a verified definition in the
// top-level moov, and an error wrapping ErrMalformed when a recognised container
// does not parse or keeps its moov header zlib-compressed (cmov).
func StripMovie(source io.ReaderAt, size int64) (*View, error) {
	src := newBlockCache(source, size)
	head := make([]byte, 8)
	n, err := src.ReadAt(head, 0)
	if err != nil && err != io.EOF {
		return nil, err
	}
	head = head[:n]
	if len(head) < 8 || !movieFirstBoxes[string(head[4:8])] {
		return nil, unsupported("clip: unrecognised container")
	}
	s := newISOScan(src, size)
	if err := s.walk(0, size, "", newISOTrack()); err != nil {
		return nil, err
	}
	if err := s.finish(); err != nil {
		return nil, err
	}
	return src.view(applyEdits(size, s.edits)), nil
}

func readTKHDTrackID(src io.ReaderAt, tkhd box) (uint32, error) {
	if tkhd.end-tkhd.body < 16 {
		return 0, malformed("clip tkhd box too short")
	}
	ver, err := readAt(src, tkhd.body, 1, "clip tkhd version")
	if err != nil {
		return 0, err
	}
	off := int64(12)
	if ver[0] == 1 {
		if tkhd.end-tkhd.body < 24 {
			return 0, malformed("clip tkhd box too short")
		}
		off = 20
	} else if ver[0] != 0 {
		return 0, malformed("clip tkhd version %d", ver[0])
	}
	raw, err := readAt(src, tkhd.body+off, 4, "clip tkhd track_ID")
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(raw), nil
}

func readTFHDTrackID(src io.ReaderAt, tfhd box) (uint32, error) {
	if tfhd.end-tfhd.body < 8 {
		return 0, malformed("clip tfhd box too short")
	}
	raw, err := readAt(src, tfhd.body+4, 4, "clip tfhd track_ID")
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(raw), nil
}
