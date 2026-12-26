package photometa

import (
	"encoding/binary"
	"errors"
	"io"
	"slices"
)

var freeBoxType = []byte("free")

const (
	// maxBoxes bounds the boxes of one file, and maxChunkRuns and maxSamples
	// the sample tables read from it.
	maxBoxes     = 1 << 18
	maxChunkRuns = 1 << 19
	maxSamples   = 1 << 22
)

func boxSet(types ...string) map[string]bool {
	set := make(map[string]bool, len(types))
	for _, typ := range types {
		set[typ] = true
	}
	return set
}

// isoKept lists, for each container, the boxes that playback or rendering needs.
// Every other box may carry metadata and is blanked in place, whether it is
// known to (udta, meta, uuid, emsg, free) or not known at all. "visual" and
// "audio" are the sample entries of a track, and "ipco" the properties of a
// still image.
var isoKept = map[string]map[string]bool{
	"":     boxSet("ftyp", "styp", "sidx", "ssix", "mdat", "moov", "moof", "mfra"),
	"moov": boxSet("mvhd", "trak", "mvex"),
	"mvex": boxSet("mehd", "trex", "leva"),
	"trak": boxSet("tkhd", "edts", "tref", "tapt", "mdia"),
	"tapt": boxSet("clef", "prof", "enof"),
	"edts": boxSet("elst"),
	"mdia": boxSet("mdhd", "hdlr", "minf"),
	"minf": boxSet("vmhd", "smhd", "nmhd", "gmhd", "hdlr", "dinf", "stbl"),
	"gmhd": boxSet("gmin"),
	"dinf": boxSet("dref"),
	"dref": boxSet("url ", "urn ", "alis"),
	"stbl": boxSet("stsd", "stts", "ctts", "cslg", "stsc", "stsz", "stz2", "stco", "co64", "stss", "stps",
		"stsh", "sdtp", "sbgp", "sgpd", "subs", "saiz", "saio", "senc", "padb", "stdp"),
	"moof": boxSet("mfhd", "traf"),
	"traf": boxSet("tfhd", "tfdt", "trun", "sbgp", "sgpd", "subs", "saiz", "saio", "senc", "sdtp"),
	"mfra": boxSet("tfra", "mfro"),
	"visual": boxSet("avcC", "hvcC", "lhvC", "dvcC", "dvvC", "dvwC", "hvcE", "avcE", "av1C", "vpcC", "esds",
		"btrt", "pasp", "clap", "colr", "pixi", "fiel", "gama", "mdcv", "clli", "SmDm", "CoLL", "amve", "cclv",
		"st3d", "sv3d", "vexu", "hfov", "almo", "ccst", "auxi", "mjqt", "mjht", "sinf"),
	"audio": boxSet("esds", "wave", "chan", "chnl", "dac3", "dec3", "alac", "dfLa", "dOps", "damr", "pcmC",
		"btrt", "srat", "sinf"),
	"wave": boxSet("frma", "mp4a", "enda", "esds", "chan", "alac", "dac3", "dec3", "damr"),
	// How 360 degree and spatial pictures are laid out.
	"sv3d": boxSet("svhd", "proj"),
	"proj": boxSet("prhd", "equi", "cbmp", "mshp", "prji"),
	"vexu": boxSet("eyes", "proj", "pack"),
	"eyes": boxSet("stri", "hero", "cams", "cmfy"),
	"cams": boxSet("blin"),
	"cmfy": boxSet("dadj"),
	"pack": boxSet("pkin"),
	"sinf": boxSet("frma", "schm", "schi"),
	"schi": boxSet("tenc"),
	"meta": boxSet("hdlr", "pitm", "iinf", "iloc", "iprp", "iref", "idat", "grpl", "dinf"),
	"iprp": boxSet("ipco", "ipma"),
	"ipco": boxSet("colr", "pasp", "ispe", "irot", "imir", "clap", "pixi", "auxC", "rloc", "lsel", "a1op",
		"a1lx", "hvcC", "lhvC", "avcC", "vvcC", "av1C", "jpgC", "j2kH", "oinf", "tols", "clli", "mdcv", "cclv",
		"amve", "reve", "ndwt", "cmin", "cmex", "cmpd", "uncC", "hvcE", "dvcC", "dvvC"),
}

// isoContainers are the kept boxes whose payload is only more boxes.
var isoContainers = boxSet("moof", "mvex", "mfra", "tapt", "edts", "mdia", "minf", "gmhd", "dinf", "stbl",
	"sinf", "schi", "iprp", "ipco", "sv3d", "proj", "vexu", "eyes", "cams", "cmfy", "pack")

// isoSingle are the boxes a track may hold once. With two of them, a player
// could read another one than was checked here.
var isoSingle = boxSet("tkhd", "mdia", "hdlr", "minf", "dinf", "dref", "stbl", "stsd", "stsc", "stsz", "stz2",
	"stco", "co64", "tfhd")

// isoLongest is how much payload the fields of a box take up at most. The rest
// is blanked: a handler's name, the path in a data reference, the name of the
// tool in svhd, or bytes that no field covers.
var isoLongest = map[string]int64{
	"mvhd": 112, "tkhd": 96, "mdhd": 36, "hdlr": 12, "vmhd": 12, "smhd": 8, "nmhd": 4, "gmin": 16,
	"clef": 12, "prof": 12, "enof": 12, "url ": 4, "urn ": 4, "alis": 4,
	"mehd": 12, "trex": 24, "tfhd": 32, "tfdt": 12, "mfro": 8,
	"btrt": 12, "pasp": 8, "clap": 32, "fiel": 2, "gama": 4, "mdcv": 24, "clli": 4, "SmDm": 28, "CoLL": 8,
	"amve": 8, "cclv": 48, "st3d": 5, "svhd": 4, "prhd": 16,
	"equi": 20, "cbmp": 12, "prji": 8, "stri": 5, "hero": 5, "blin": 8, "dadj": 8, "pkin": 8, "hfov": 4, "almo": 8, "ccst": 8, "dfLa": 42, "srat": 8, "frma": 4, "enda": 2, "mp4a": 4,
	"schm": 12, "ispe": 12, "irot": 1, "imir": 1,
}

// isoTables maps the boxes that hold a counted table to the size of an entry.
var isoTables = map[string]int64{
	"stts": 8, "ctts": 8, "stsc": 12, "stco": 4, "co64": 8, "stss": 4, "stps": 4, "stsh": 8,
}

// isoGroupings are the sample groupings players use.
var isoGroupings = boxSet("roll", "prol", "rap ", "seig", "sync", "tele", "tsas", "stsa", "tscl", "alst")

var errUnresolved = unsupported("clip samples cannot be located")

// isoScan plans the edits that clean an ISO BMFF or QuickTime file in place.
type isoScan struct {
	src       io.ReaderAt
	size      int64
	edits     []edit
	jpegs     *jpegCleaner
	badFrames bool // a Motion JPEG frame does not parse

	boxes, samples, chunks int
	moovs                  int
	fragments              bool // moof or mvex
	hasMoof                bool
	tracks                 []*isoTrack
	// checkedTracks have a declared handler and sample entries, all allowed.
	checkedTracks    map[uint32]bool
	referencedTracks map[uint32]bool

	// data holds the payloads of the mdat and idat boxes, and kept the parts of
	// them that the remaining pictures and sound use. unresolved is set when
	// kept may be missing some.
	data       []span
	kept       []span
	metadata   []metadataExtent
	unresolved bool
}

// isoTrack is what the boxes of one trak or traf declare.
type isoTrack struct {
	id             uint32
	hasID, hasMdia bool
	handler        string
	hasEntry       bool
	seen           map[string]bool

	tref                                *box
	stsd, stsc, stsz, stz2, stco, co64  *box
	external                            bool // samples live in another file
	jpeg                                bool // Motion JPEG: samples are JPEG files
	drop                                bool // neither picture nor sound
	uncompressed                        bool
	frameSize, packetFrames, packetSize int64
}

func newISOTrack() *isoTrack { return &isoTrack{seen: map[string]bool{}} }

func newISOScan(src io.ReaderAt, size int64) *isoScan {
	return &isoScan{
		src: src, size: size, jpegs: newJPEGCleaner(src, size),
		checkedTracks: map[uint32]bool{}, referencedTracks: map[uint32]bool{},
	}
}

func (s *isoScan) zero(lo, hi int64) {
	if lo < hi {
		s.edits = append(s.edits, edit{span: span{lo, hi}})
	}
}

// blank renames b "free" and zeroes its payload.
func (s *isoScan) blank(b box) {
	if b.typ != "free" {
		s.edits = append(s.edits, edit{span{b.start + 4, b.start + 8}, freeBoxType})
	}
	s.zero(b.body, b.end)
}

// list returns the boxes in [off,end), counting them towards the limit.
func (s *isoScan) list(off, end int64) ([]box, error) {
	out, err := boxes(s.src, off, end)
	if s.boxes += len(out); s.boxes > maxBoxes {
		return nil, malformed("clip has too many boxes")
	}
	return out, err
}

func (s *isoScan) walk(off, end int64, parent string, t *isoTrack) error {
	children, err := s.list(off, end)
	if err != nil {
		return err
	}
	for _, b := range children {
		if err := s.visit(b, parent, t); err != nil {
			return err
		}
	}
	return nil
}

func (s *isoScan) visit(b box, parent string, t *isoTrack) error {
	switch {
	case b.typ == "uuid" && b.end-b.body < 16:
		return malformed("clip uuid box too short")
	case b.typ == "cmov":
		return malformed("clip compressed moov header")
	case b.typ == "\x00\x00\x00\x00" && b.body == b.end:
		return nil // QuickTime ends some lists with an empty atom.
	case !isoKept[parent][b.typ]:
		s.blank(b)
		return nil
	}
	if isoSingle[b.typ] {
		key := parent + "/" + b.typ
		if t.seen[key] {
			return malformed("clip track has two %s boxes", b.typ)
		}
		t.seen[key] = true
	}
	switch b.typ {
	case "moov":
		if s.moovs++; s.moovs > 1 {
			return unsupported("clip has two moov boxes")
		}
		return s.walk(b.body, b.end, "moov", t)
	case "trak":
		return s.track(b)
	case "traf":
		t = newISOTrack()
		if err := s.walk(b.body, b.end, "traf", t); err != nil {
			return err
		}
		if !t.hasID {
			return malformed("clip traf missing tfhd")
		}
		return nil
	case "mdat", "idat":
		s.data = append(s.data, span{b.body, b.end})
		return nil
	case "tref":
		t.tref = &b
		return nil
	case "stsd":
		t.stsd = &b
		return nil
	case "dref":
		return s.dataReferences(b, t)
	}
	if isoContainers[b.typ] {
		s.fragments = s.fragments || b.typ == "moof" || b.typ == "mvex"
		s.hasMoof = s.hasMoof || b.typ == "moof"
		t.hasMdia = t.hasMdia || b.typ == "mdia"
		return s.walk(b.body, b.end, b.typ, t)
	}
	return s.leaf(b, parent, t)
}

// leaf blanks the parts of a kept box that are not its fields, and the dates in
// the header boxes, and notes what the box says about its track.
func (s *isoScan) leaf(b box, parent string, t *isoTrack) error {
	n := b.end - b.body
	head, err := readAt(s.src, b.body, min(n, 12), "clip "+b.typ)
	if err != nil {
		return err
	}
	keep := n
	if longest, ok := isoLongest[b.typ]; ok {
		keep = longest
	}
	if entry, ok := isoTables[b.typ]; ok && n >= 8 {
		keep = 8 + entry*int64(binary.BigEndian.Uint32(head[4:]))
	}
	switch b.typ {
	case "mvhd", "tkhd", "mdhd":
		if width := int64(8); n >= 20 && head[0] <= 1 {
			if head[0] == 1 {
				width = 16
			}
			s.zero(b.body+4, b.body+4+width)
		}
		if b.typ == "tkhd" {
			// A track without a readable number stays unverified, which only
			// matters to a fragment.
			if id, err := readTKHDTrackID(s.src, b); err == nil {
				t.id, t.hasID = id, true
			}
		}
	case "elst":
		if n >= 8 {
			entry := int64(12)
			if head[0] == 1 {
				entry = 20
			}
			keep = 8 + entry*int64(binary.BigEndian.Uint32(head[4:]))
		}
	case "hdlr":
		if parent == "mdia" {
			if n < 12 {
				return malformed("clip hdlr box too short")
			}
			t.handler = string(head[8:12])
		}
	case "tfhd":
		if t.id, err = readTFHDTrackID(s.src, b); err != nil {
			return err
		}
		t.hasID = true
		s.referencedTracks[t.id] = true
	case "sbgp", "sgpd":
		if n < 8 || !isoGroupings[string(head[4:8])] {
			s.blank(b)
			return nil
		}
	case "stsz":
		t.stsz = &b
		if n >= 12 {
			keep = 12
			if binary.BigEndian.Uint32(head[4:]) == 0 {
				keep += 4 * int64(binary.BigEndian.Uint32(head[8:]))
			}
		}
	case "stz2":
		t.stz2 = &b
		if n >= 12 {
			keep = 12 + (int64(head[7])*int64(binary.BigEndian.Uint32(head[8:]))+7)/8
		}
	case "stsc":
		t.stsc = &b
	case "stco":
		t.stco = &b
	case "co64":
		t.co64 = &b
	}
	s.zero(b.body+keep, b.end)
	return nil
}

// track checks one trak. A track that is neither picture nor sound is removed:
// its boxes become one empty "free" box, and finish blanks its samples.
func (s *isoScan) track(b box) error {
	t := newISOTrack()
	before := len(s.edits)
	if err := s.walk(b.body, b.end, "trak", t); err != nil {
		return err
	}
	if t.hasMdia && t.handler == "" {
		return unsupported("clip track missing hdlr box")
	}
	s.tracks = append(s.tracks, t)
	if t.drop = t.hasMdia && !safeAVHandlers[t.handler]; t.drop {
		s.edits = s.edits[:before]
		s.blank(b)
		return nil
	}
	if t.stsd != nil {
		if err := s.sampleEntries(*t.stsd, t); err != nil {
			return err
		}
	}
	if t.hasID && t.hasMdia && t.hasEntry {
		s.checkedTracks[t.id] = true
	}
	return nil
}

// dataReferences blanks the location in each data reference. A track that needs
// one, because its samples are in another file, cannot be resolved.
func (s *isoScan) dataReferences(dref box, t *isoTrack) error {
	if dref.end-dref.body < 8 {
		return malformed("clip dref box too short")
	}
	refs, err := s.list(dref.body+8, dref.end)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if err := s.visit(ref, "dref", t); err != nil {
			return err
		}
		if ref.end-ref.body < 4 || !isoKept["dref"][ref.typ] {
			t.external = true
			continue
		}
		flags, err := readAt(s.src, ref.body, 4, "clip data reference")
		if err != nil {
			return err
		}
		t.external = t.external || flags[3]&1 == 0
	}
	return nil
}

const (
	visualEntryFields = 78
	audioEntryFields  = 28
)

// sampleEntries refuses a track with a sample entry that is not in the
// allowlist, and blanks the names and the unknown boxes inside the others.
func (s *isoScan) sampleEntries(stsd box, t *isoTrack) error {
	if stsd.end-stsd.body < 8 {
		return malformed("clip stsd box too short")
	}
	version, err := readAt(s.src, stsd.body, 1, "clip stsd version")
	if err != nil {
		return err
	}
	entries, err := s.entryBoxes(stsd.body+8, stsd.end)
	if err != nil {
		return err
	}
	for _, e := range entries {
		switch {
		case t.handler != "soun" && safeVideoEntries[e.typ]:
			err = s.visualEntry(e, t)
		case t.handler == "soun" && safeAudioEntries[e.typ]:
			err = s.audioEntry(e, t, version[0] == 0)
		default:
			return unsupported("clip non-AV sample entry %q", e.typ)
		}
		if err != nil {
			return err
		}
	}
	t.hasEntry = len(entries) > 0
	return nil
}

// entryBoxes lists the boxes in [off,end) of a sample description, which
// QuickTime may end with fewer bytes than a box takes. Those are blanked.
func (s *isoScan) entryBoxes(off, end int64) ([]box, error) {
	last := off
	for last <= end-8 {
		size, err := readAt(s.src, last, 4, "clip sample description")
		if err != nil {
			return nil, err
		}
		n := int64(binary.BigEndian.Uint32(size))
		if n < 8 || n > end-last {
			last = end // Not a plain list, so let the parser judge all of it.
			break
		}
		if s.boxes++; s.boxes > maxBoxes {
			return nil, malformed("clip has too many boxes")
		}
		last += n
	}
	s.zero(last, end)
	return s.list(off, last)
}

func (s *isoScan) visualEntry(e box, t *isoTrack) error {
	t.jpeg = t.jpeg || e.typ == "jpeg" || e.typ == "mjpa"
	if e.end-e.body < visualEntryFields {
		s.zero(e.body, e.end) // Too short to describe a picture.
		return nil
	}
	s.zero(e.body+12, e.body+16) // vendor
	s.zero(e.body+42, e.body+74) // compressor name
	return s.entryChildren(e.body+visualEntryFields, e.end, "visual", t)
}

// audioEntry also reads how many bytes a sample takes up, because the sample
// table of uncompressed QuickTime sound may count each one as a single byte.
func (s *isoScan) audioEntry(e box, t *isoTrack, quickTime bool) error {
	if e.end-e.body < audioEntryFields {
		s.zero(e.body, e.end) // Too short to describe sound.
		return nil
	}
	fields, err := readAt(s.src, e.body, min(e.end-e.body, 64), "clip sound description")
	if err != nil {
		return err
	}
	s.zero(e.body+12, e.body+16) // vendor
	be := binary.BigEndian
	channels, bits := int64(be.Uint16(fields[16:])), int64(be.Uint16(fields[18:]))
	children := int64(audioEntryFields)
	packetFrames, packetSize := int64(0), int64(0)
	if version := be.Uint16(fields[8:]); quickTime && version > 0 {
		switch {
		case version == 1 && len(fields) >= 44:
			children = 44
			packetFrames, packetSize = int64(be.Uint32(fields[28:])), int64(be.Uint32(fields[36:]))
		case version == 2 && len(fields) >= 64:
			children = 64
			channels, bits = int64(be.Uint32(fields[40:])), int64(be.Uint32(fields[48:]))
			packetFrames, packetSize = int64(be.Uint32(fields[60:])), int64(be.Uint32(fields[56:]))
		default:
			return malformed("clip sound description version %d", version)
		}
	}
	if width, ok := uncompressedAudio[e.typ]; ok {
		if width == 0 {
			width = (bits + 7) / 8
		}
		t.uncompressed = true
		t.frameSize = max(t.frameSize, channels*width)
	}
	if packetFrames > 0 && packetSize > 0 && (t.packetFrames == 0 || packetSize*t.packetFrames > t.packetSize*packetFrames) {
		t.packetFrames, t.packetSize = packetFrames, packetSize
	}
	return s.entryChildren(e.body+children, e.end, "audio", t)
}

func (s *isoScan) entryChildren(off, end int64, parent string, t *isoTrack) error {
	children, err := s.entryBoxes(off, end)
	if err != nil {
		return err
	}
	for _, b := range children {
		if b.typ == "wave" && isoKept[parent][b.typ] {
			err = s.entryChildren(b.body, b.end, "wave", t)
		} else {
			err = s.visit(b, parent, t)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// finish checks the tracks against each other, blanks the samples of the
// removed ones, and blanks media data that nothing left in the file uses.
func (s *isoScan) finish() error {
	for id := range s.referencedTracks {
		if !s.checkedTracks[id] {
			return unsupported("fragment references unchecked track %d", id)
		}
	}
	if s.hasMoof && s.moovs == 0 {
		return unsupported("fragmented clip lacks moov track definitions")
	}
	drops := false
	ids := map[uint32]bool{}
	for _, t := range s.tracks {
		if t.drop {
			drops = true
			continue
		}
		if t.hasID && t.id != 0 {
			ids[t.id] = true
		}
		err := s.eachChunk(t, func(at span) error { s.kept = appendSpan(s.kept, at); return nil })
		if errors.Is(err, errUnresolved) && !t.jpeg {
			s.unresolved = true
		} else if err != nil {
			return err
		}
	}
	for _, t := range s.tracks {
		if t.drop {
			continue
		}
		if err := s.trackReferences(t, ids); err != nil {
			return err
		}
	}
	jpegFragments := slices.ContainsFunc(s.tracks, func(t *isoTrack) bool { return t.jpeg }) && s.fragments
	if s.fragments && drops || jpegFragments {
		return unsupported("fragmented clip with samples that need cleaning")
	}
	if s.unresolved && (drops || s.badFrames) {
		return errUnresolved
	}
	s.kept, s.data = mergeSpans(s.kept), mergeSpans(s.data)
	if err := s.blankMetadata(); err != nil {
		return err
	}
	if (drops || s.badFrames) && len(s.kept) == 0 {
		return unsupported("clip has neither picture nor sound")
	}
	for _, t := range s.tracks {
		if !t.drop {
			continue
		}
		if err := s.eachChunk(t, s.checkDropped); err != nil {
			return err
		}
	}
	// With a track removed, this is always so, and clears its samples as well.
	if !s.unresolved && !s.fragments && len(s.kept) > 0 {
		s.blankUnused()
	}
	s.edits = append(s.edits, s.jpegs.edits...)
	return nil
}

// checkDropped refuses samples of a removed track that blankUnused would miss.
func (s *isoScan) checkDropped(d span) error {
	in := firstReaching(s.data, d.lo)
	if in == len(s.data) || d.lo < s.data[in].lo || d.hi > s.data[in].hi {
		return unsupported("clip metadata samples lie outside its media data")
	}
	if k := firstReaching(s.kept, d.lo); k < len(s.kept) && s.kept[k].lo < d.hi {
		return unsupported("clip metadata samples overlap its picture or sound")
	}
	return nil
}

// blankUnused zeroes the media data outside the kept samples and items, such as
// what an editor left behind of a track it removed.
func (s *isoScan) blankUnused() {
	for _, d := range s.data {
		pos := d.lo
		for k := firstReaching(s.kept, d.lo); k < len(s.kept) && s.kept[k].lo < d.hi; k++ {
			s.zero(pos, s.kept[k].lo)
			pos = s.kept[k].hi
		}
		s.zero(pos, d.hi)
	}
}

// trackReferences blanks references to anything but a remaining track. Players
// skip the number 0.
func (s *isoScan) trackReferences(t *isoTrack, ids map[uint32]bool) error {
	if t.tref == nil {
		return nil
	}
	refs, err := s.list(t.tref.body, t.tref.end)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		raw, err := readAt(s.src, ref.body, min(ref.end-ref.body, 4*maxIFDs), "clip track reference")
		if err != nil {
			return err
		}
		at, remaining := 0, false
		for ; at+4 <= len(raw); at += 4 {
			if ids[binary.BigEndian.Uint32(raw[at:])] {
				remaining = true
			} else {
				s.zero(ref.body+int64(at), ref.body+int64(at)+4)
			}
		}
		if !remaining {
			s.blank(ref)
			continue
		}
		s.zero(ref.body+int64(at), ref.end)
	}
	return nil
}
