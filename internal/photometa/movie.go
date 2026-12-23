package photometa

import (
	"bytes"
	"io"
)

// xmpUUID is the Adobe XMP extended box type (BE7ACFCB-97A9-42E8-9C71-999491E3AFAC)
// carried in ISO BMFF/QuickTime top-level uuid boxes.
var xmpUUID = []byte{
	0xBE, 0x7A, 0xCF, 0xCB,
	0x97, 0xA9, 0x42, 0xE8,
	0x9C, 0x71, 0x99, 0x94,
	0x91, 0xE3, 0xAF, 0xAC,
}

var freeBoxType = []byte("free")

// movieFirstBoxes are the box types a QuickTime/MP4 clip can open with: ftyp,
// styp (fragmented MP4 segment), or a classic QuickTime top-level atom.
var movieFirstBoxes = map[string]bool{
	"ftyp": true, "styp": true, "moov": true, "mdat": true, "wide": true, "free": true, "skip": true, "pnot": true,
}

func isMetadataUUID(src io.ReaderAt, b box) (bool, error) {
	if b.end-b.body < 16 {
		return false, malformed("clip uuid box too short")
	}
	id, err := readAt(src, b.body, 16, "clip uuid")
	if err != nil {
		return false, err
	}
	return bytes.Equal(id, xmpUUID), nil
}

// StripMovie inspects the QuickTime/MP4 clip in src (size bytes) and returns
// a View that neutralises user-data and metadata boxes (moov/udta, moov/meta,
// moov/uuid, trak/udta, trak/meta, trak/uuid, moof/udta, moof/meta, moof/uuid,
// traf/udta, traf/meta, traf/uuid, top-level udta/meta and the XMP uuid box)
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
		return nil, unstrippable("movie: unrecognised container")
	}

	top, err := boxes(src, 0, size)
	if err != nil {
		return nil, err
	}

	var targets []box
	collectMeta := func(b box) (bool, error) {
		switch b.typ {
		case "udta", "meta":
			targets = append(targets, b)
			return true, nil
		case "uuid":
			ok, err := isMetadataUUID(src, b)
			if err != nil {
				return false, err
			}
			if ok {
				targets = append(targets, b)
			}
			return true, nil
		}
		return false, nil
	}

	for _, b := range top {
		if handled, err := collectMeta(b); err != nil {
			return nil, err
		} else if handled {
			continue
		}
		switch b.typ {
		case "moov":
			children, err := boxes(src, b.body, b.end)
			if err != nil {
				return nil, err
			}
			for _, c := range children {
				if handled, err := collectMeta(c); err != nil {
					return nil, err
				} else if handled {
					continue
				}
				switch c.typ {
				case "cmov":
					return nil, malformed("clip compressed moov header")
				case "trak":
					trakChildren, err := boxes(src, c.body, c.end)
					if err != nil {
						return nil, err
					}
					for _, tc := range trakChildren {
						if handled, err := collectMeta(tc); err != nil {
							return nil, err
						} else if handled {
							continue
						}
						if tc.typ == "mdia" {
							mdiaChildren, err := boxes(src, tc.body, tc.end)
							if err != nil {
								return nil, err
							}
							for _, mc := range mdiaChildren {
								if mc.typ != "hdlr" {
									continue
								}
								if mc.end-mc.body < 12 {
									return nil, malformed("clip hdlr box too short")
								}
								handler, err := readAt(src, mc.body+8, 4, "clip hdlr")
								if err != nil {
									return nil, err
								}
								switch string(handler) {
								case "vide", "soun", "auxv":
								default:
									return nil, unstrippable("clip non-AV track %q", string(handler))
								}
							}
						}
					}
				}
			}
		case "moof":
			children, err := boxes(src, b.body, b.end)
			if err != nil {
				return nil, err
			}
			for _, c := range children {
				if handled, err := collectMeta(c); err != nil {
					return nil, err
				} else if handled {
					continue
				}
				if c.typ == "traf" {
					trafChildren, err := boxes(src, c.body, c.end)
					if err != nil {
						return nil, err
					}
					for _, tc := range trafChildren {
						if _, err := collectMeta(tc); err != nil {
							return nil, err
						}
					}
				}
			}
		}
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
