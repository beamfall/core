package photometa

import (
	"encoding/binary"
	"io"
)

var freeBoxType = []byte("free")

// movieFirstBoxes are the box types a QuickTime/MP4 clip or fragment can open
// with: ftyp, styp, uuid, moof, or a classic QuickTime top-level atom in a file
// that predates ftyp.
var movieFirstBoxes = map[string]bool{
	"ftyp": true, "styp": true, "uuid": true, "moof": true,
	"moov": true, "mdat": true, "wide": true, "free": true, "skip": true, "pnot": true,
}

const maxMovieDepth = 16

// movieContainers are the boxes searched for nested metadata.
var movieContainers = map[string]bool{
	"moov": true, "trak": true, "mdia": true, "minf": true, "stbl": true, "edts": true,
	"dinf": true, "mvex": true, "moof": true, "traf": true, "mfra": true,
}

// safeAVHandlers is the allowlist of track handler types whose samples are
// pure audio or video; auxv is an auxiliary picture track such as alpha or
// depth. Everything else (including gpmd, camm, rtmd, priv, meta, mdta, text,
// subt, tmcd) fails closed with ErrUnsupported.
var safeAVHandlers = map[string]bool{
	"vide": true, "auxv": true,
	"soun": true,
}

// safeAVSampleEntries is the allowlist of audio/video sample-entry fourCCs
// accepted inside stsd. Non-AV or private sample entries (including gpmd, camm,
// rtmd, priv, meta, mebx, mdta) fail closed with ErrUnsupported.
var safeAVSampleEntries = map[string]bool{
	// Video
	"avc1": true, "avc2": true, "avc3": true, "avc4": true,
	"hvc1": true, "hev1": true, "dvh1": true, "dvhe": true,
	"av01": true, "vp08": true, "vp09": true, "mp4v": true,
	"jpeg": true, "mjpa": true, "mjpb": true,
	"apch": true, "apcn": true, "apcs": true, "apco": true, "ap4h": true, "ap4x": true,
	"encv": true,
	// Audio
	"mp4a": true, "ac-3": true, "ec-3": true, "alac": true, "flac": true, "Opus": true,
	"lpcm": true, "sowt": true, "twos": true, "ulaw": true, "alaw": true,
	"samr": true, "sawb": true, "in24": true, "in32": true, "fl32": true, "fl64": true,
	"enca": true,
}

// StripMovie inspects the QuickTime/MP4 clip in src (size bytes) and returns
// a View that neutralises every udta, meta and uuid box, at the top level or
// nested in the header and fragment containers, by renaming them "free" and
// zeroing their payload in place (CORE-4303, CORE-5045). Sample data (mdat) and
// every other box are untouched, and no byte offset moves. It returns an error
// wrapping ErrUnsupported when the bytes do not open with a recognised
// QuickTime/MP4 box, when a track's handler or sample entry is not in the
// audio/video allowlist, or when a fragment (moof) references a track without a
// verified moov definition, and an error wrapping ErrMalformed when a recognised
// container does not parse or keeps its moov header zlib-compressed (cmov).
func StripMovie(src io.ReaderAt, size int64) (*View, error) {
	head := make([]byte, 8)
	n, err := src.ReadAt(head, 0)
	if err != nil && err != io.EOF {
		return nil, err
	}
	head = head[:n]
	if len(head) < 8 || !movieFirstBoxes[string(head[4:8])] {
		return nil, unsupported("clip: unrecognised container")
	}

	scan := &movieScan{src: src, checkedTracks: map[uint32]bool{}, referencedTracks: map[uint32]bool{}}
	if err := scan.walk(0, size, "", 0, &movieTrack{}); err != nil {
		return nil, err
	}
	for id := range scan.referencedTracks {
		if !scan.checkedTracks[id] {
			return nil, unsupported("fragment references unchecked track %d", id)
		}
	}
	if scan.hasMoof && !scan.hasMoov {
		return nil, unsupported("fragmented clip lacks moov track definitions")
	}

	var p plan
	pos := int64(0)
	for _, t := range scan.targets {
		p.copyRange(pos, t.start-pos)
		p.copyRange(t.start, 4)
		p.literal(freeBoxType)
		p.copyRange(t.start+8, t.body-(t.start+8))
		p.zeros(t.end - t.body)
		pos = t.end
	}
	p.copyRange(pos, size-pos)
	return &View{src: src, pieces: p.pieces, size: p.size}, nil
}

// movieScan collects the metadata boxes of a clip and which tracks its
// fragments use.
type movieScan struct {
	src     io.ReaderAt
	targets []box
	hasMoov bool
	hasMoof bool
	// checkedTracks have a declared handler and sample entries, all allowed.
	checkedTracks    map[uint32]bool
	referencedTracks map[uint32]bool
}

// movieTrack is what the boxes of one trak or traf declare.
type movieTrack struct {
	id                       uint32
	hasID, hasHDLR, hasEntry bool
}

// walk searches the container span [off,end) of type parent for metadata, and
// refuses compressed headers and tracks that are not pure audio or video.
func (s *movieScan) walk(off, end int64, parent string, depth int, track *movieTrack) error {
	if depth > maxMovieDepth {
		return malformed("clip boxes nested too deeply")
	}
	children, err := boxes(s.src, off, end)
	if err != nil {
		return err
	}
	for _, b := range children {
		switch {
		case b.typ == "uuid" && b.end-b.body < 16:
			return malformed("clip uuid box too short")
		case b.typ == "uuid" || b.typ == "udta" || b.typ == "meta":
			s.targets = append(s.targets, b)
		case b.typ == "cmov":
			return malformed("clip compressed moov header")
		case b.typ == "tkhd" && parent == "trak":
			// A track without a readable number stays unverified, which only
			// matters to a fragment.
			if id, err := readTKHDTrackID(s.src, b); err == nil {
				track.id, track.hasID = id, true
			}
		case b.typ == "tfhd" && parent == "traf":
			if track.id, err = readTFHDTrackID(s.src, b); err != nil {
				return err
			}
			track.hasID = true
			s.referencedTracks[track.id] = true
		case b.typ == "hdlr" && parent == "mdia":
			if err := s.checkHandler(b); err != nil {
				return err
			}
			track.hasHDLR = true
		case b.typ == "stsd" && parent == "stbl":
			if err := s.checkSampleEntries(b, track); err != nil {
				return err
			}
		case movieContainers[b.typ]:
			if err := s.container(b, parent, depth, track); err != nil {
				return err
			}
		}
	}
	return nil
}

// container walks b and checks what its boxes had to declare.
func (s *movieScan) container(b box, parent string, depth int, track *movieTrack) error {
	switch b.typ {
	case "moov":
		s.hasMoov = s.hasMoov || parent == ""
	case "moof":
		s.hasMoof = true
	case "trak", "traf":
		track = &movieTrack{}
	case "mdia":
		track.hasHDLR, track.hasEntry = false, false
	}
	if err := s.walk(b.body, b.end, b.typ, depth+1, track); err != nil {
		return err
	}
	switch {
	case b.typ == "mdia" && !track.hasHDLR:
		return unsupported("clip track missing hdlr box")
	case b.typ == "traf" && !track.hasID:
		return malformed("clip traf missing tfhd")
	case b.typ == "trak" && parent == "moov" && track.hasID && track.hasHDLR && track.hasEntry:
		s.checkedTracks[track.id] = true
	}
	return nil
}

// checkHandler refuses a track whose handler is not in the allowlist.
func (s *movieScan) checkHandler(hdlr box) error {
	if hdlr.end-hdlr.body < 12 {
		return malformed("clip hdlr box too short")
	}
	handler, err := readAt(s.src, hdlr.body+8, 4, "clip hdlr")
	if err != nil {
		return err
	}
	if !safeAVHandlers[string(handler)] {
		return unsupported("clip non-AV track handler %q", handler)
	}
	return nil
}

// checkSampleEntries refuses a track with a sample entry that is not in the
// allowlist.
func (s *movieScan) checkSampleEntries(stsd box, track *movieTrack) error {
	if stsd.end-stsd.body < 8 {
		return malformed("clip stsd box too short")
	}
	entries, err := boxes(s.src, stsd.body+8, stsd.end)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !safeAVSampleEntries[e.typ] {
			return unsupported("clip non-AV sample entry %q", e.typ)
		}
	}
	track.hasEntry = len(entries) > 0
	return nil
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
