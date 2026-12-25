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

// movieFirstBoxes are the box types a QuickTime/MP4 clip or fragment can open
// with: ftyp, styp, uuid, moof, or a classic QuickTime top-level atom in a file
// that predates ftyp.
var movieFirstBoxes = map[string]bool{
	"ftyp": true, "styp": true, "uuid": true, "moof": true,
	"moov": true, "mdat": true, "wide": true, "free": true, "skip": true, "pnot": true,
}

// timedMetadataTypes are handler and sample-entry fourCCs for non-AV timed
// metadata tracks that may carry telemetry, GPS, or private camera metadata.
var timedMetadataTypes = map[string]bool{
	"gpmd": true,
	"camm": true,
	"rtmd": true,
	"priv": true,
	"meta": true,
}

// StripMovie inspects the QuickTime/MP4 clip in src (size bytes) and returns
// a View that neutralises user-data and metadata boxes (moov/udta, moov/meta,
// moov/uuid, trak/udta, trak/meta, trak/uuid, moof/udta, moof/meta, moof/uuid,
// traf/udta, traf/meta, traf/uuid, top-level udta/meta and the top-level XMP
// uuid box) by renaming them "free" and zeroing their payload in place
// (CORE-4303, CORE-5045). Sample data (mdat) and every other box are untouched,
// and no byte offset moves. It returns (nil, nil) when the bytes do not open
// with a recognised QuickTime/MP4 top-level box, an error wrapping ErrMalformed
// when a recognised container does not parse or keeps its moov header
// zlib-compressed (cmov), and an error wrapping ErrUnsupported when the clip
// contains a non-AV timed metadata track (gpmd, camm, rtmd, priv, meta).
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
			id, err := readUUID(src, b)
			if err != nil {
				return nil, err
			}
			if bytes.Equal(id, xmpUUID) {
				targets = append(targets, b)
			}
		case "moov":
			if err := collectMovieContainer(src, b, "trak", true, &targets); err != nil {
				return nil, err
			}
		case "moof":
			if err := collectMovieContainer(src, b, "traf", false, &targets); err != nil {
				return nil, err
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

func readUUID(src io.ReaderAt, b box) ([]byte, error) {
	if b.end-b.body < 16 {
		return nil, malformed("clip uuid box too short")
	}
	return readAt(src, b.body, 16, "clip uuid")
}

func collectMovieContainer(src io.ReaderAt, parent box, childContainer string, checkMoov bool, targets *[]box) error {
	children, err := boxes(src, parent.body, parent.end)
	if err != nil {
		return err
	}
	for _, c := range children {
		switch c.typ {
		case "udta", "meta":
			*targets = append(*targets, c)
		case "uuid":
			if _, err := readUUID(src, c); err != nil {
				return err
			}
			*targets = append(*targets, c)
		case "cmov":
			if checkMoov {
				return malformed("clip compressed moov header")
			}
		case childContainer:
			subChildren, err := boxes(src, c.body, c.end)
			if err != nil {
				return err
			}
			for _, tc := range subChildren {
				switch tc.typ {
				case "udta", "meta":
					*targets = append(*targets, tc)
				case "uuid":
					if _, err := readUUID(src, tc); err != nil {
						return err
					}
					*targets = append(*targets, tc)
				case "mdia":
					if checkMoov {
						if err := checkTimedMetadataTrack(src, tc); err != nil {
							return err
						}
					}
				}
			}
		}
	}
	return nil
}

func checkTimedMetadataTrack(src io.ReaderAt, mdia box) error {
	children, err := boxes(src, mdia.body, mdia.end)
	if err != nil {
		return err
	}
	for _, c := range children {
		switch c.typ {
		case "hdlr":
			if c.end-c.body < 12 {
				return malformed("clip hdlr box too short")
			}
			ht, err := readAt(src, c.body+8, 4, "clip hdlr")
			if err != nil {
				return err
			}
			if typ := string(ht); timedMetadataTypes[typ] {
				return unsupported("clip contains timed metadata track (%s)", typ)
			}
		case "minf":
			minfChildren, err := boxes(src, c.body, c.end)
			if err != nil {
				return err
			}
			for _, mc := range minfChildren {
				if mc.typ != "stbl" {
					continue
				}
				stblChildren, err := boxes(src, mc.body, mc.end)
				if err != nil {
					return err
				}
				for _, sc := range stblChildren {
					if sc.typ != "stsd" {
						continue
					}
					if sc.end-sc.body < 8 {
						return malformed("clip stsd box too short")
					}
					entries, err := boxes(src, sc.body+8, sc.end)
					if err != nil {
						return err
					}
					for _, e := range entries {
						if timedMetadataTypes[e.typ] {
							return unsupported("clip contains timed metadata sample entry (%s)", e.typ)
						}
					}
				}
			}
		}
	}
	return nil
}
