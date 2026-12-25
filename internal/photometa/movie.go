package photometa

import (
	"bytes"
	"encoding/binary"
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

// safeAVHandlers is the allowlist of track handler types whose samples are
// pure audio or video. Everything else (including gpmd, camm, rtmd, priv,
// meta, mdta, text, subt, tmcd) fails closed with ErrUnsupported.
var safeAVHandlers = map[string]bool{
	"vide": true,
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
// a View that neutralises user-data and metadata boxes (moov/udta, moov/meta,
// moov/uuid, trak/udta, trak/meta, trak/uuid, moof/udta, moof/meta, moof/uuid,
// traf/udta, traf/meta, traf/uuid, top-level udta/meta and the top-level XMP
// uuid box) by renaming them "free" and zeroing their payload in place
// (CORE-4303, CORE-5045). Sample data (mdat) and every other box are untouched,
// and no byte offset moves. It returns (nil, nil) when the bytes do not open
// with a recognised QuickTime/MP4 top-level box, an error wrapping ErrMalformed
// when a recognised container does not parse or keeps its moov header
// zlib-compressed (cmov), and an error wrapping ErrUnsupported when a track's
// handler or sample entry is not in the audio/video allowlist or when a
// fragmented clip (moof) references tracks without verified moov definitions.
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

	state := &movieScanState{
		checkedTracks:    map[uint32]bool{},
		referencedTracks: map[uint32]bool{},
	}
	for _, b := range top {
		switch b.typ {
		case "udta", "meta":
			state.targets = append(state.targets, b)
		case "uuid":
			id, err := readUUID(src, b)
			if err != nil {
				return nil, err
			}
			if bytes.Equal(id, xmpUUID) {
				state.targets = append(state.targets, b)
			}
		case "moov":
			state.hasMoov = true
			if err := collectMoov(src, b, state); err != nil {
				return nil, err
			}
		case "moof":
			state.hasMoof = true
			if err := collectMoof(src, b, state); err != nil {
				return nil, err
			}
		}
	}

	if state.hasMoof {
		if !state.hasMoov {
			return nil, unsupported("fragmented clip lacks moov track definitions")
		}
		for id := range state.referencedTracks {
			if !state.checkedTracks[id] {
				return nil, unsupported("fragment references unchecked track %d", id)
			}
		}
	}

	var p plan
	pos := int64(0)
	for _, t := range state.targets {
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

type movieScanState struct {
	targets          []box
	hasMoov          bool
	hasMoof          bool
	checkedTracks    map[uint32]bool
	referencedTracks map[uint32]bool
}

func readUUID(src io.ReaderAt, b box) ([]byte, error) {
	if b.end-b.body < 16 {
		return nil, malformed("clip uuid box too short")
	}
	return readAt(src, b.body, 16, "clip uuid")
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

func collectMoov(src io.ReaderAt, moov box, state *movieScanState) error {
	children, err := boxes(src, moov.body, moov.end)
	if err != nil {
		return err
	}
	for _, c := range children {
		switch c.typ {
		case "udta", "meta":
			state.targets = append(state.targets, c)
		case "uuid":
			if _, err := readUUID(src, c); err != nil {
				return err
			}
			state.targets = append(state.targets, c)
		case "cmov":
			return malformed("clip compressed moov header")
		case "trak":
			if err := collectTrak(src, c, state); err != nil {
				return err
			}
		}
	}
	return nil
}

func collectTrak(src io.ReaderAt, trak box, state *movieScanState) error {
	subChildren, err := boxes(src, trak.body, trak.end)
	if err != nil {
		return err
	}
	var (
		hasTKHD  bool
		trackID  uint32
		verified bool
	)
	for _, tc := range subChildren {
		switch tc.typ {
		case "udta", "meta":
			state.targets = append(state.targets, tc)
		case "uuid":
			if _, err := readUUID(src, tc); err != nil {
				return err
			}
			state.targets = append(state.targets, tc)
		case "tkhd":
			if tc.end-tc.body >= 16 {
				if id, err := readTKHDTrackID(src, tc); err == nil {
					hasTKHD = true
					trackID = id
				}
			}
		case "mdia":
			ok, err := checkAVTrack(src, tc)
			if err != nil {
				return err
			}
			verified = ok
		}
	}
	if hasTKHD && verified {
		state.checkedTracks[trackID] = true
	}
	return nil
}

func collectMoof(src io.ReaderAt, moof box, state *movieScanState) error {
	children, err := boxes(src, moof.body, moof.end)
	if err != nil {
		return err
	}
	for _, c := range children {
		switch c.typ {
		case "udta", "meta":
			state.targets = append(state.targets, c)
		case "uuid":
			if _, err := readUUID(src, c); err != nil {
				return err
			}
			state.targets = append(state.targets, c)
		case "traf":
			subChildren, err := boxes(src, c.body, c.end)
			if err != nil {
				return err
			}
			hasTFHD := false
			for _, tc := range subChildren {
				switch tc.typ {
				case "udta", "meta":
					state.targets = append(state.targets, tc)
				case "uuid":
					if _, err := readUUID(src, tc); err != nil {
						return err
					}
					state.targets = append(state.targets, tc)
				case "tfhd":
					id, err := readTFHDTrackID(src, tc)
					if err != nil {
						return err
					}
					hasTFHD = true
					state.referencedTracks[id] = true
				}
			}
			if !hasTFHD {
				return malformed("clip traf missing tfhd")
			}
		}
	}
	return nil
}

// checkAVTrack verifies that an mdia box declares a safe audio/video handler
// and (when present) only safe audio/video sample entries in stsd. It returns
// true only when both hdlr and stsd were present and verified.
func checkAVTrack(src io.ReaderAt, mdia box) (bool, error) {
	children, err := boxes(src, mdia.body, mdia.end)
	if err != nil {
		return false, err
	}
	hasHDLR := false
	hasSTSD := false
	for _, c := range children {
		switch c.typ {
		case "hdlr":
			if c.end-c.body < 12 {
				return false, malformed("clip hdlr box too short")
			}
			ht, err := readAt(src, c.body+8, 4, "clip hdlr")
			if err != nil {
				return false, err
			}
			if typ := string(ht); !safeAVHandlers[typ] {
				return false, unsupported("clip contains non-AV track handler (%s)", typ)
			}
			hasHDLR = true
		case "minf":
			minfChildren, err := boxes(src, c.body, c.end)
			if err != nil {
				return false, err
			}
			for _, mc := range minfChildren {
				if mc.typ != "stbl" {
					continue
				}
				stblChildren, err := boxes(src, mc.body, mc.end)
				if err != nil {
					return false, err
				}
				for _, sc := range stblChildren {
					if sc.typ != "stsd" {
						continue
					}
					if sc.end-sc.body < 8 {
						return false, malformed("clip stsd box too short")
					}
					entries, err := boxes(src, sc.body+8, sc.end)
					if err != nil {
						return false, err
					}
					for _, e := range entries {
						if !safeAVSampleEntries[e.typ] {
							return false, unsupported("clip contains non-AV sample entry (%s)", e.typ)
						}
					}
					hasSTSD = len(entries) > 0
				}
			}
		}
	}
	if !hasHDLR {
		return false, unsupported("clip track missing hdlr box")
	}
	return hasHDLR && hasSTSD, nil
}
