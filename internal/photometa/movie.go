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
// or a classic QuickTime top-level atom in a file that predates ftyp.
var movieFirstBoxes = map[string]bool{
	"ftyp": true, "moov": true, "mdat": true, "wide": true, "free": true, "skip": true, "pnot": true,
}

// StripMovie inspects the QuickTime/MP4 clip in src (size bytes) and returns
// a View that neutralises user-data and metadata boxes (moov/udta, moov/meta,
// trak/udta, trak/meta, top-level udta/meta and the XMP uuid box) by renaming
// them "free" and zeroing their payload in place (CORE-4303). Sample data
// (mdat) and every other box are untouched, and no byte offset moves. It
// returns (nil, nil) when the bytes do not open with an ftyp box or a classic
// QuickTime top-level atom, so the caller serves them unchanged, and an error
// wrapping ErrMalformed when a recognised container does not parse or keeps
// its movie header zlib-compressed (cmov), where its metadata cannot be
// neutralised in place.
func StripMovie(src io.ReaderAt, size int64) (*View, error) {
	head := make([]byte, 8)
	n, err := src.ReadAt(head, 0)
	if err != nil && err != io.EOF {
		return nil, err
	}
	head = head[:n]
	if len(head) < 8 || !movieFirstBoxes[string(head[4:8])] {
		return nil, nil
	}

	top, err := boxes(src, 0, size)
	if err != nil {
		return nil, err
	}

	var targets []box
	for _, b := range top {
		switch b.typ {
		case "udta", "meta":
			targets = append(targets, b)
		case "uuid":
			if b.end-b.body < 16 {
				return nil, malformed("clip uuid box too short")
			}
			id, err := readAt(src, b.body, 16, "clip uuid")
			if err != nil {
				return nil, err
			}
			if bytes.Equal(id, xmpUUID) {
				targets = append(targets, b)
			}
		case "moov":
			children, err := boxes(src, b.body, b.end)
			if err != nil {
				return nil, err
			}
			for _, c := range children {
				switch c.typ {
				case "udta", "meta":
					targets = append(targets, c)
				case "cmov":
					return nil, malformed("clip compressed movie header")
				case "trak":
					trakChildren, err := boxes(src, c.body, c.end)
					if err != nil {
						return nil, err
					}
					for _, tc := range trakChildren {
						if tc.typ == "udta" || tc.typ == "meta" {
							targets = append(targets, tc)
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
