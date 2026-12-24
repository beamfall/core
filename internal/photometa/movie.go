package photometa

import (
	"io"
)

var freeBoxType = []byte("free")

// movieFirstBoxes are the box types a QuickTime/MP4 clip can open with: ftyp,
// styp (fragmented MP4 segment), or a classic QuickTime top-level atom.
var movieFirstBoxes = map[string]bool{
	"ftyp": true, "styp": true, "moov": true, "mdat": true, "wide": true, "free": true, "skip": true, "pnot": true,
}

const maxMovieDepth = 16

// movieContainers are the boxes searched for nested metadata.
var movieContainers = map[string]bool{
	"moov": true, "trak": true, "mdia": true, "minf": true, "stbl": true, "edts": true,
	"dinf": true, "mvex": true, "moof": true, "traf": true, "mfra": true,
}

// movieMetadata returns every user-data, metadata and uuid box in the
// container span [off,end), refusing compressed headers and non-AV tracks.
func movieMetadata(src io.ReaderAt, off, end int64, parent string, depth int) ([]box, error) {
	if depth > maxMovieDepth {
		return nil, malformed("clip boxes nested too deeply")
	}
	children, err := boxes(src, off, end)
	if err != nil {
		return nil, err
	}
	var targets []box
	for _, b := range children {
		switch {
		case b.typ == "uuid":
			if b.end-b.body < 16 {
				return nil, malformed("clip uuid box too short")
			}
			targets = append(targets, b)
		case b.typ == "udta" || b.typ == "meta":
			targets = append(targets, b)
		case b.typ == "cmov":
			return nil, malformed("clip compressed moov header")
		case b.typ == "hdlr" && parent == "mdia":
			if b.end-b.body < 12 {
				return nil, malformed("clip hdlr box too short")
			}
			handler, err := readAt(src, b.body+8, 4, "clip hdlr")
			if err != nil {
				return nil, err
			}
			switch string(handler) {
			case "vide", "soun", "auxv":
			default:
				return nil, unstrippable("clip non-AV track %q", string(handler))
			}
		case movieContainers[b.typ]:
			nested, err := movieMetadata(src, b.body, b.end, b.typ, depth+1)
			if err != nil {
				return nil, err
			}
			targets = append(targets, nested...)
		}
	}
	return targets, nil
}

// StripMovie inspects the QuickTime/MP4 clip in src (size bytes) and returns
// a View that neutralises every udta, meta and uuid box, at the top level or
// nested in the header and fragment containers (CORE-4303, CORE-5045),
// by renaming them "free" and zeroing their payload in place (CORE-4303).
// Sample data (mdat) and every other box are untouched, and no byte offset
// moves. It returns ErrUnstrippable when the bytes do not open with a
// recognised QuickTime/MP4 box or contain a non-AV timed metadata/telemetry
// track, and ErrMalformed when a recognised container does not parse or keeps
// its moov header zlib-compressed (cmov).
func StripMovie(src io.ReaderAt, size int64) (*View, error) {
	head := make([]byte, 8)
	n, err := src.ReadAt(head, 0)
	if err != nil && err != io.EOF {
		return nil, err
	}
	head = head[:n]
	if len(head) < 8 || !movieFirstBoxes[string(head[4:8])] {
		return nil, unstrippable("clip: unrecognised container")
	}

	targets, err := movieMetadata(src, 0, size, "", 0)
	if err != nil {
		return nil, err
	}

	var p plan
	pos := int64(0)
	for _, t := range targets {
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
