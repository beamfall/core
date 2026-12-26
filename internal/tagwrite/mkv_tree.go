package tagwrite

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
)

const (
	// maxMKVDepth bounds how deep elements may nest, counted from the segment.
	// Nested chapters and tags have no limit of their own.
	maxMKVDepth = 16
	// maxMKVFields bounds the fields listed from one file.
	maxMKVFields = 1 << 18
	// maxMKVLaces bounds the frames that share a block with others.
	maxMKVLaces = 1 << 23
	// maxMKVValue is the largest field kept as it is; a hash stands for others.
	maxMKVValue = 64 << 10
	mkvWindow   = 1 << 20
)

// mkvKind says how a field is written, as equal values may differ in length.
type mkvKind byte

const (
	mkvRaw mkvKind = iota
	mkvMaster
	mkvNumber
	mkvFloat
	mkvText
	// mkvRewritten fields describe the file's own layout, or name a part of it.
	// Each remux chooses them anew.
	mkvRewritten
)

type mkvField struct {
	kind mkvKind
	// normal is the value of an absent field.
	normal string
}

// mkvFields are the elements the walk knows. Every other one is compared byte
// for byte.
var mkvFields = map[uint32]mkvField{
	0xEC: {kind: mkvRewritten}, // Void
	0xBF: {kind: mkvRewritten}, // CRC-32

	mkvEBML: {kind: mkvMaster},
	0x4286:  {mkvNumber, "1"}, // EBMLVersion
	0x42F7:  {mkvNumber, "1"}, // EBMLReadVersion
	0x42F2:  {mkvNumber, "4"}, // EBMLMaxIDLength
	0x42F3:  {mkvNumber, "8"}, // EBMLMaxSizeLength
	0x4282:  {mkvText, "matroska"},
	0x4287:  {kind: mkvRewritten}, // DocTypeVersion
	0x4285:  {kind: mkvRewritten}, // DocTypeReadVersion

	mkvInfo:           {kind: mkvMaster},
	mkvTimestampScale: {mkvNumber, "1000000"},
	mkvTitle:          {kind: mkvText},
	0x4489:            {kind: mkvRewritten}, // Duration
	0x4D80:            {kind: mkvRewritten}, // MuxingApp
	0x5741:            {kind: mkvRewritten}, // WritingApp
	0x6924:            {kind: mkvMaster},    // ChapterTranslate

	mkvTracks:          {kind: mkvMaster},
	mkvTrackEntry:      {kind: mkvMaster},
	mkvTrackNumber:     {kind: mkvRewritten},
	0x73C5:             {kind: mkvRewritten}, // TrackUID
	mkvTrackType:       {kind: mkvNumber},
	0xB9:               {mkvNumber, "1"}, // FlagEnabled
	mkvFlagDefault:     {mkvNumber, "1"},
	0x55AA:             {mkvNumber, "0"},     // FlagForced
	0x55AB:             {mkvNumber, "0"},     // FlagHearingImpaired
	0x55AC:             {mkvNumber, "0"},     // FlagVisualImpaired
	0x55AD:             {mkvNumber, "0"},     // FlagTextDescriptions
	0x55AE:             {mkvNumber, "0"},     // FlagOriginal
	0x55AF:             {mkvNumber, "0"},     // FlagCommentary
	0x9C:               {kind: mkvRewritten}, // FlagLacing
	0x6DE7:             {kind: mkvRewritten}, // MinCache
	0x6DF8:             {kind: mkvRewritten}, // MaxCache
	mkvDefaultDuration: {kind: mkvNumber},
	0x234E7A:           {kind: mkvNumber},    // DefaultDecodedFieldDuration
	0x23314F:           {mkvFloat, "1"},      // TrackTimestampScale
	0x55EE:             {mkvNumber, "0"},     // MaxBlockAdditionID
	0x536E:             {kind: mkvText},      // Name
	0x22B59C:           {mkvText, "eng"},     // Language
	0x22B59D:           {kind: mkvText},      // LanguageBCP47
	mkvCodecID:         {kind: mkvText},      //
	0x258688:           {kind: mkvText},      // CodecName
	0xAA:               {mkvNumber, "1"},     // CodecDecodeAll
	0x56AA:             {mkvNumber, "0"},     // CodecDelay
	0x56BB:             {mkvNumber, "0"},     // SeekPreRoll
	0x6624:             {kind: mkvMaster},    // TrackTranslate
	0x41E4:             {kind: mkvMaster},    // BlockAdditionMapping
	0x41E7:             {mkvNumber, "0"},     // BlockAddIDType
	0x41F0:             {kind: mkvNumber},    // BlockAddIDValue
	0xE2:               {kind: mkvMaster},    // TrackOperation
	0xE3:               {kind: mkvMaster},    // TrackCombinePlanes
	0xE4:               {kind: mkvMaster},    // TrackPlane
	0xE9:               {kind: mkvMaster},    // TrackJoinBlocks
	0x6D80:             {kind: mkvMaster},    // ContentEncodings
	0x6240:             {kind: mkvMaster},    // ContentEncoding
	0x5034:             {kind: mkvMaster},    // ContentCompression
	0x5035:             {kind: mkvMaster},    // ContentEncryption
	0xE0:               {kind: mkvMaster},    // Video
	0x9A:               {mkvNumber, "0"},     // FlagInterlaced
	0x9D:               {mkvNumber, "2"},     // FieldOrder
	0x53B8:             {mkvNumber, "0"},     // StereoMode
	0x53C0:             {mkvNumber, "0"},     // AlphaMode
	0xB0:               {kind: mkvNumber},    // PixelWidth
	0xBA:               {kind: mkvNumber},    // PixelHeight
	0x54AA:             {mkvNumber, "0"},     // PixelCropBottom
	0x54BB:             {mkvNumber, "0"},     // PixelCropTop
	0x54CC:             {mkvNumber, "0"},     // PixelCropLeft
	0x54DD:             {mkvNumber, "0"},     // PixelCropRight
	0x54B0:             {kind: mkvNumber},    // DisplayWidth
	0x54BA:             {kind: mkvNumber},    // DisplayHeight
	0x54B2:             {mkvNumber, "0"},     // DisplayUnit
	0x54B3:             {mkvNumber, "0"},     // AspectRatioType
	mkvColour:          {kind: mkvMaster},    //
	0x55B1:             {mkvNumber, "2"},     // MatrixCoefficients
	0x55B2:             {mkvNumber, "0"},     // BitsPerChannel
	0x55B3:             {kind: mkvNumber},    // ChromaSubsamplingHorz
	0x55B4:             {kind: mkvNumber},    // ChromaSubsamplingVert
	0x55B5:             {kind: mkvNumber},    // CbSubsamplingHorz
	0x55B6:             {kind: mkvNumber},    // CbSubsamplingVert
	0x55B7:             {mkvNumber, "0"},     // ChromaSitingHorz
	0x55B8:             {mkvNumber, "0"},     // ChromaSitingVert
	0x55B9:             {mkvNumber, "0"},     // Range
	0x55BA:             {mkvNumber, "2"},     // TransferCharacteristics
	0x55BB:             {mkvNumber, "2"},     // Primaries
	0x55BC:             {kind: mkvNumber},    // MaxCLL
	0x55BD:             {kind: mkvNumber},    // MaxFALL
	0x55D0:             {kind: mkvMaster},    // MasteringMetadata
	0x55D1:             {kind: mkvFloat},     // PrimaryRChromaticityX
	0x55D2:             {kind: mkvFloat},     // PrimaryRChromaticityY
	0x55D3:             {kind: mkvFloat},     // PrimaryGChromaticityX
	0x55D4:             {kind: mkvFloat},     // PrimaryGChromaticityY
	0x55D5:             {kind: mkvFloat},     // PrimaryBChromaticityX
	0x55D6:             {kind: mkvFloat},     // PrimaryBChromaticityY
	0x55D7:             {kind: mkvFloat},     // WhitePointChromaticityX
	0x55D8:             {kind: mkvFloat},     // WhitePointChromaticityY
	0x55D9:             {kind: mkvFloat},     // LuminanceMax
	0x55DA:             {kind: mkvFloat},     // LuminanceMin
	0x7670:             {kind: mkvMaster},    // Projection
	0x7671:             {mkvNumber, "0"},     // ProjectionType
	0x7673:             {mkvFloat, "0"},      // ProjectionPoseYaw
	0x7674:             {mkvFloat, "0"},      // ProjectionPosePitch
	0x7675:             {mkvFloat, "0"},      // ProjectionPoseRoll
	0xE1:               {kind: mkvMaster},    // Audio
	0xB5:               {mkvFloat, "8000"},   // SamplingFrequency
	0x78B5:             {kind: mkvFloat},     // OutputSamplingFrequency
	0x9F:               {mkvNumber, "1"},     // Channels
	mkvBitDepth:        {kind: mkvNumber},    //
	mkvChapters:        {kind: mkvMaster},    //
	mkvEditionEntry:    {kind: mkvMaster},    //
	0x45BC:             {kind: mkvRewritten}, // EditionUID
	0x45BD:             {mkvNumber, "0"},     // EditionFlagHidden
	mkvEditionDefault:  {mkvNumber, "0"},     //
	0x45DD:             {mkvNumber, "0"},     // EditionFlagOrdered
	0x4520:             {kind: mkvMaster},    // EditionDisplay
	mkvChapterAtom:     {kind: mkvMaster},    //
	0x73C4:             {kind: mkvRewritten}, // ChapterUID
	0x91:               {mkvNumber, "0"},     // ChapterTimeStart
	mkvChapterEnd:      {kind: mkvNumber},    //
	0x98:               {mkvNumber, "0"},     // ChapterFlagHidden
	0x4598:             {mkvNumber, "1"},     // ChapterFlagEnabled
	0x8F:               {kind: mkvMaster},    // ChapterTrack
	0x6944:             {kind: mkvMaster},    // ChapProcess
	0x6911:             {kind: mkvMaster},    // ChapProcessCommand
	mkvChapterText:     {kind: mkvMaster},    //
	mkvChapterString:   {kind: mkvText},      //
	mkvChapterLanguage: {mkvText, "eng"},     //
	mkvAttachments:     {kind: mkvMaster},    //
	mkvAttachedFile:    {kind: mkvMaster},    //
	0x467E:             {kind: mkvText},      // FileDescription
	0x466E:             {kind: mkvText},      // FileName
	0x4660:             {kind: mkvText},      // FileMediaType
	0x46AE:             {kind: mkvRewritten}, // FileUID
}

// mkvUIDs are the names that tags use for a part of the file, with the field of
// a tag that holds each.
var mkvUIDs = map[uint32]uint32{0x73C5: mkvTrackUID, 0x45BC: mkvEditionUID, 0x73C4: mkvChapterUID, 0x46AE: mkvAttachmentUID}

// mkvLeaf is a field of a file. top is the element of the segment it is in.
type mkvLeaf struct {
	id, parent uint32
	value      string
	at, size   int64
	top        int64
}

// mkvTree is all that a Matroska file holds. The key of a field is its path:
// the ID and number of every element around it.
type mkvTree struct {
	r       io.ReaderAt
	size    int64
	leaves  map[string]mkvLeaf
	tags    [][]byte
	tagSize int64
	parts   map[uint32]map[uint64]string // by field of a tag and UID
	streams []*mkvStream
	number  map[uint64]*mkvStream
	scale   uint64
	// was is the original of the file, or nil.
	was *mkvTree
}

// mkvStream is the content of a track.
type mkvStream struct {
	sound    bool
	duration uint64 // of a frame in nanoseconds, or 0
	frames   int
	sum      hash.Hash
	laces    []mkvLace
	was      *mkvStream
}

// mkvLace is a frame that shares its block with earlier ones, so that the file
// gives it no time of its own.
type mkvLace struct {
	frame     int
	time, off int64
}

// readMKVTree reads the whole file. was is nil, or the original to compare the
// timing of frames with.
func readMKVTree(r io.ReaderAt, size int64, was *mkvTree) (*mkvTree, error) {
	tree := &mkvTree{r: &mkvReader{r: r}, size: size, leaves: map[string]mkvLeaf{}, parts: map[uint32]map[uint64]string{}, number: map[uint64]*mkvStream{}, was: was}
	id, body, end, err := tree.header(0, size)
	if err != nil || id != mkvEBML {
		return nil, fmt.Errorf("%w: not a Matroska file", ErrInvalidContainer)
	}
	if err := tree.fields("header", mkvEBML, body, end, 0, 0); err != nil {
		return nil, err
	}
	id, pos, end, err := tree.header(end, size)
	if err != nil || id != mkvSegment {
		return nil, fmt.Errorf("%w: Matroska file has no segment", ErrInvalidContainer)
	}
	if end != size {
		return nil, fmt.Errorf("%w: the file has data after its Matroska segment", ErrMutationRefused)
	}
	count := map[uint32]int{}
	for pos < end {
		id, body, next, err := tree.header(pos, end)
		if err != nil {
			return nil, err
		}
		switch {
		case id == mkvSeekHead || id == mkvCues || mkvFields[id].kind == mkvRewritten:
		case id == mkvCluster:
			next, err = tree.cluster(body, next)
		case id == mkvTags:
			if tree.tagSize += next - body; tree.tagSize > maxMKVMetadata {
				return nil, fmt.Errorf("%w: Matroska tags exceed %d bytes", ErrMutationRefused, maxMKVMetadata)
			}
			tags := make([]byte, next-body)
			_, err = tree.r.ReadAt(tags, body)
			tree.tags = append(tree.tags, tags)
		default:
			err = tree.field(fmt.Sprintf("%X.%d", id, count[id]), id, mkvSegment, body, next, pos, 0)
			if count[id]++; err == nil && id == mkvTracks {
				err = tree.tracks(count[id])
			}
		}
		if err != nil {
			return nil, err
		}
		pos = next
	}
	return tree, nil
}

// header returns the element at pos: where its body starts, and where it ends.
// One of unknown size runs to the end of its parent.
func (tree *mkvTree) header(pos, end int64) (id uint32, body, next int64, err error) {
	id, size, head, err := readMKVHeader(tree.r, pos)
	if errors.Is(err, io.EOF) {
		err = fmt.Errorf("%w: truncated Matroska element", ErrInvalidContainer)
	}
	if err != nil {
		return 0, 0, 0, err
	}
	if body = pos + head; size < 0 && (id == mkvSegment || id == mkvCluster) {
		size = max(end-body, 0)
	}
	if size < 0 || size > end-body {
		return 0, 0, 0, fmt.Errorf("%w: truncated Matroska element", ErrInvalidContainer)
	}
	return id, body, body + size, nil
}

func (tree *mkvTree) each(pos, end int64, fn func(id uint32, body, next int64) error) error {
	for pos < end {
		id, body, next, err := tree.header(pos, end)
		if err != nil {
			return err
		}
		if err := fn(id, body, next); err != nil {
			return err
		}
		pos = next
	}
	return nil
}

func (tree *mkvTree) fields(path string, parent uint32, pos, end, top int64, depth int) error {
	count := map[uint32]int{}
	return tree.each(pos, end, func(id uint32, body, next int64) error {
		at := fmt.Sprintf("%s/%X.%d", path, id, count[id])
		count[id]++
		return tree.field(at, id, parent, body, next, top, depth)
	})
}

func (tree *mkvTree) field(path string, id, parent uint32, pos, end, top int64, depth int) error {
	field := mkvFields[id]
	if ref := mkvUIDs[id]; ref != 0 && end-pos <= 8 {
		uid, err := tree.uint(pos, end)
		if err != nil {
			return err
		}
		if tree.parts[ref] == nil {
			tree.parts[ref] = map[uint64]string{}
		}
		// The path of what the UID names, whose own place in it does not matter.
		tree.parts[ref][uid] = path[:strings.LastIndexByte(path, '/')]
	}
	switch field.kind {
	case mkvRewritten:
		if id == mkvTrackNumber {
			break
		}
		return nil
	case mkvMaster:
		if depth == maxMKVDepth {
			return fmt.Errorf("%w: Matroska elements nest too deep", ErrMutationRefused)
		}
		switch id {
		case mkvTrackEntry, mkvChapterAtom, mkvChapterText, mkvAttachedFile:
			// These mean something also when all their fields are left out.
			tree.leaves[path] = mkvLeaf{id: id, parent: parent, value: "present"}
		}
		return tree.fields(path, id, pos, end, top, depth+1)
	}
	value, err := tree.value(field, pos, end)
	if err != nil {
		return err
	}
	if len(tree.leaves) == maxMKVFields {
		return fmt.Errorf("%w: too many Matroska elements", ErrMutationRefused)
	}
	tree.leaves[path] = mkvLeaf{id, parent, value, pos, end - pos, top}
	return nil
}

func (tree *mkvTree) value(field mkvField, pos, end int64) (string, error) {
	if end-pos > maxMKVValue {
		sum := sha256.New()
		if _, err := io.Copy(sum, io.NewSectionReader(tree.r, pos, end-pos)); err != nil {
			return "", err
		}
		return fmt.Sprintf("%d bytes with hash %x", end-pos, sum.Sum(nil)), nil
	}
	data := make([]byte, end-pos)
	if n, err := tree.r.ReadAt(data, pos); n < len(data) {
		return "", err
	}
	if len(data) == 0 && field.normal != "" {
		return field.normal, nil
	}
	switch {
	case field.kind == mkvNumber && len(data) <= 8:
		return strconv.FormatUint(mkvUint(data), 10), nil
	case field.kind == mkvFloat && len(data) == 4:
		return strconv.FormatFloat(float64(math.Float32frombits(binary.BigEndian.Uint32(data))), 'g', -1, 64), nil
	case field.kind == mkvFloat && len(data) == 8:
		return strconv.FormatFloat(math.Float64frombits(binary.BigEndian.Uint64(data)), 'g', -1, 64), nil
	case field.kind == mkvText:
		return mkvString(data), nil
	}
	return string(data), nil
}

func (tree *mkvTree) uint(pos, end int64) (uint64, error) {
	if end-pos > 8 {
		return 0, fmt.Errorf("%w: malformed Matroska number", ErrInvalidContainer)
	}
	data := make([]byte, end-pos)
	if n, err := tree.r.ReadAt(data, pos); n < len(data) {
		return 0, err
	}
	return mkvUint(data), nil
}

// get returns the value of a field, or what its absence means.
func (tree *mkvTree) get(path string, id uint32) string {
	if leaf, ok := tree.leaves[path]; ok {
		return leaf.value
	}
	if !strings.HasSuffix(path, ".0") {
		return "" // Only the first of several has a default.
	}
	return mkvFields[id].normal
}

// tracks finds the streams of the file once its list of tracks is read, and
// fills in the fields whose default is another field.
func (tree *mkvTree) tracks(lists int) error {
	if lists != 1 || len(tree.streams) > 0 {
		return fmt.Errorf("%w: the file has several lists of tracks", ErrMutationRefused)
	}
	tree.scale, _ = strconv.ParseUint(tree.get(fmt.Sprintf("%X.0/%X.0", mkvInfo, mkvTimestampScale), mkvTimestampScale), 10, 64)
	for i := 0; ; i++ {
		track := fmt.Sprintf("%X.0/%X.%d", mkvTracks, mkvTrackEntry, i)
		at := fmt.Sprintf("%s/%X.0", track, mkvTrackNumber)
		number, ok := tree.leaves[at]
		if !ok {
			break
		}
		delete(tree.leaves, at)
		id, err := tree.uint(number.at, number.at+number.size)
		if err != nil {
			return err
		}
		if tree.number[id] != nil {
			return fmt.Errorf("%w: two tracks share a number", ErrMutationRefused)
		}
		stream := &mkvStream{sum: sha256.New(), sound: tree.get(fmt.Sprintf("%s/%X.0", track, mkvTrackType), 0) == "2"}
		stream.duration, _ = strconv.ParseUint(tree.get(fmt.Sprintf("%s/%X.0", track, mkvDefaultDuration), 0), 10, 64)
		if tree.was != nil {
			if i >= len(tree.was.streams) {
				return errChanged("the number of tracks")
			}
			stream.was = tree.was.streams[i]
		}
		tree.streams, tree.number[id] = append(tree.streams, stream), stream

		// The picture is displayed at its own size, less what is cropped.
		get := func(id uint32) int {
			n, _ := strconv.Atoi(tree.get(fmt.Sprintf("%s/E0.0/%X.0", track, id), id))
			return n
		}
		if _, video := tree.leaves[track+"/E0.0/B0.0"]; video && get(0x54B2) == 0 {
			for id, size := range map[uint32]int{0x54B0: get(0xB0) - get(0x54CC) - get(0x54DD), 0x54BA: get(0xBA) - get(0x54AA) - get(0x54BB)} {
				tree.fill(fmt.Sprintf("%s/E0.0/%X.0", track, id), id, strconv.Itoa(size))
			}
		}
		if rate, ok := tree.leaves[track+"/E1.0/B5.0"]; ok {
			tree.fill(track+"/E1.0/78B5.0", 0x78B5, rate.value)
		}
	}
	for path := range tree.leaves {
		if strings.HasSuffix(path, fmt.Sprintf("/%X.0", mkvTrackNumber)) {
			return fmt.Errorf("%w: a track has no number", ErrInvalidContainer)
		}
	}
	return nil
}

func (tree *mkvTree) fill(path string, id uint32, value string) {
	if _, ok := tree.leaves[path]; !ok {
		tree.leaves[path] = mkvLeaf{id: id, value: value}
	}
}

// cluster reads the blocks from pos on, and returns where the cluster ends. One
// of unknown size ends where another element of the segment starts.
func (tree *mkvTree) cluster(pos, end int64) (int64, error) {
	unknown := fmt.Errorf("%w: a cluster of the file holds an element that a remux may lose", ErrMutationRefused)
	start := uint64(0)
	for pos < end {
		id, body, next, err := tree.header(pos, end)
		if err != nil {
			return 0, err
		}
		switch id {
		case mkvCluster, mkvCues, mkvTags, mkvSeekHead, mkvInfo, mkvTracks, mkvChapters, mkvAttachments:
			return pos, nil
		case 0xEC, 0xBF, 0xA7, 0xAB: // Void, CRC-32, Position, PrevSize
		case 0xE7: // Timestamp
			if start, err = tree.uint(body, next); start > math.MaxInt64/2 {
				err = unknown
			}
		case 0xA3: // SimpleBlock
			err = tree.block(mkvBlock{simple: true, at: body, end: next, duration: -1}, start)
		case 0xA0: // BlockGroup
			block := mkvBlock{duration: -1, key: true}
			err = tree.each(body, next, func(id uint32, body, next int64) (err error) {
				switch id {
				case 0xEC, 0xBF:
				case 0xA1: // Block
					if block.end != 0 {
						return unknown
					}
					block.at, block.end = body, next
				case 0xFB: // ReferenceBlock
					block.key = false
				case 0x9B: // BlockDuration
					var n uint64
					n, err = tree.uint(body, next)
					block.duration = int64(n & math.MaxInt64) //nolint:gosec // G115: masked.
				case 0x75A2: // DiscardPadding
					var value string
					value, err = tree.value(mkvField{kind: mkvNumber}, body, next)
					block.extra = append(block.extra, "discard "+value)
				case 0x75A1: // BlockAdditions
					err = tree.each(body, next, func(id uint32, body, next int64) error {
						if id != 0xA6 { // BlockMore
							return unknown
						}
						kind, data := "1", ""
						err := tree.each(body, next, func(id uint32, body, next int64) (err error) {
							switch id {
							case 0xEE: // BlockAddID
								kind, err = tree.value(mkvField{mkvNumber, "1"}, body, next)
							case 0xA5: // BlockAdditional
								data, err = tree.value(mkvField{}, body, next)
							default:
								return unknown
							}
							return err
						})
						if len(block.extra) == 64 {
							return unknown
						}
						block.extra = append(block.extra, "addition "+kind+" "+data)
						return err
					})
				default:
					return unknown
				}
				return err
			})
			if err == nil {
				err = tree.block(block, start)
			}
		default:
			return 0, unknown
		}
		if err != nil {
			return 0, err
		}
		pos = next
	}
	return end, nil
}

type mkvBlock struct {
	at, end     int64
	simple, key bool
	duration    int64
	extra       []string
}

// block adds the frames of a block to their stream.
func (tree *mkvTree) block(block mkvBlock, start uint64) error {
	malformed := fmt.Errorf("%w: malformed Matroska block", ErrInvalidContainer)
	var head [12]byte
	n, _ := tree.r.ReadAt(head[:min(int64(len(head)), block.end-block.at)], block.at)
	if n == 0 {
		return malformed
	}
	width := 1
	for ; width <= 8 && head[0]&(0x80>>(width-1)) == 0; width++ {
	}
	if width > 8 || n < width+3 {
		return malformed
	}
	head[0] &= 0x80>>(width-1) - 1
	stream := tree.number[mkvUint(head[:width])]
	if stream == nil {
		return fmt.Errorf("%w: a block belongs to no track", ErrMutationRefused)
	}
	at := int64(start) + int64(int16(binary.BigEndian.Uint16(head[width:]))) //nolint:gosec // G115: bounded by the caller; the block time is signed.
	flags := head[width+2]
	if flags&8 != 0 {
		return fmt.Errorf("%w: the file has frames that are not displayed", ErrMutationRefused)
	}
	if block.simple {
		block.key = flags&0x80 != 0
	}
	pos := block.at + int64(width) + 3
	frame := func(time string, data io.Reader, size int64, extra string) error {
		stream.frames++
		fmt.Fprintf(stream.sum, "%s key=%t size=%d %q\n", time, block.key, size, extra)
		_, err := io.Copy(stream.sum, data)
		return err
	}
	if stream.sound {
		block.duration = -1 // The sound in a frame has a length, and FFmpeg omits this.
	}
	extra := fmt.Sprint(block.duration, block.extra)
	if flags&6 == 0 {
		time := strconv.FormatInt(at, 10)
		if was := stream.was; was != nil && len(was.laces) > 0 && was.laces[0].frame == stream.frames {
			if off := at - was.laces[0].time; off > was.laces[0].off || -off > was.laces[0].off {
				return errChanged("the time of a frame")
			}
			time, was.laces = "laced", was.laces[1:]
		}
		return frame(time, io.NewSectionReader(tree.r, pos, block.end-pos), block.end-pos, extra)
	}

	if stream.was != nil || block.end-pos > maxMKVMetadata {
		return fmt.Errorf("%w: a block with several frames is too large", ErrMutationRefused)
	}
	data := make([]byte, block.end-pos)
	if n, err := tree.r.ReadAt(data, pos); n < len(data) {
		return err
	}
	frames, err := splitMKVLaces(data, flags&6)
	if err != nil {
		return err
	}
	if len(frames) > 1 && (stream.duration == 0 || stream.duration > math.MaxInt32*1000 || tree.scale == 0) {
		return fmt.Errorf("%w: frames that share a block have no time", ErrMutationRefused)
	}
	for i, data := range frames {
		if i == 0 {
			err = frame(strconv.FormatInt(at, 10), bytes.NewReader(data), int64(len(data)), extra)
		} else {
			// FFmpeg gives each frame a time, in whole ticks per frame.
			if len(stream.laces) == maxMKVLaces {
				return fmt.Errorf("%w: too many frames share a block", ErrMutationRefused)
			}
			stream.laces = append(stream.laces, mkvLace{stream.frames, at + int64(uint64(i)*stream.duration/tree.scale), int64(i) + 1}) //nolint:gosec // G115: bounded above.
			err = frame("laced", bytes.NewReader(data), int64(len(data)), fmt.Sprint(-1, []string(nil)))
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// splitMKVLaces returns the frames of a block that has several.
func splitMKVLaces(data []byte, lacing byte) ([][]byte, error) {
	malformed := fmt.Errorf("%w: malformed Matroska block", ErrInvalidContainer)
	if len(data) == 0 {
		return nil, malformed
	}
	count := int(data[0]) + 1
	data = data[1:]
	sizes := make([]int, 0, count)
	total := 0
	switch lacing {
	case 2: // Xiph
		for len(sizes) < count-1 {
			size := 0
			for {
				if len(data) == 0 {
					return nil, malformed
				}
				b := data[0]
				size, data = size+int(b), data[1:]
				if b != 255 {
					break
				}
			}
			sizes, total = append(sizes, size), total+size
		}
	case 6: // EBML
		for size := 0; len(sizes) < count-1; {
			// The number is written like the size of an element.
			_, value, width, err := parseMKVHeader(append([]byte{0xEC}, data[:min(8, len(data))]...))
			if err != nil || value < 0 {
				return nil, malformed
			}
			if width--; len(sizes) > 0 { // A difference, around the middle.
				value -= 1<<(7*width-1) - 1
			}
			if value > math.MaxInt32 || value < math.MinInt32 {
				return nil, malformed
			}
			if size += int(value); size < 0 || size > len(data) {
				return nil, malformed
			}
			data = data[width:]
			sizes, total = append(sizes, size), total+size
		}
	default: // Equal sizes.
		if len(data)%count != 0 {
			return nil, malformed
		}
		for range count - 1 {
			sizes, total = append(sizes, len(data)/count), total+len(data)/count
		}
	}
	if total > len(data) {
		return nil, malformed
	}
	frames := make([][]byte, 0, count)
	for _, size := range append(sizes, len(data)-total) {
		frames = append(frames, data[:size])
		data = data[size:]
	}
	return frames, nil
}

// mkvReader reads small parts of a file from one large piece.
type mkvReader struct {
	r    io.ReaderAt
	at   int64
	data []byte
	buf  []byte
}

func (r *mkvReader) ReadAt(p []byte, pos int64) (int, error) {
	if pos < 0 || pos > math.MaxInt64-mkvWindow {
		return 0, io.EOF
	}
	if pos >= r.at && pos+int64(len(p)) <= r.at+int64(len(r.data)) {
		return copy(p, r.data[pos-r.at:]), nil
	}
	if len(p) > mkvWindow/2 {
		return r.r.ReadAt(p, pos)
	}
	if r.buf == nil {
		r.buf = make([]byte, mkvWindow)
	}
	n, err := r.r.ReadAt(r.buf, pos)
	r.at, r.data = pos, r.buf[:n]
	if n = copy(p, r.data); n == len(p) {
		return n, nil
	}
	return n, errors.Join(err, io.EOF)
}

// tagList returns a line for every tag with what it is about, and those of the
// file itself that have a name in skip apart. The title of the file has a place
// of its own, and a tag may repeat it.
func (tree *mkvTree) tagList(skip map[string]bool) (lines []string, err error) {
	add := func(line string) error {
		if len(lines) == maxMKVTags {
			return fmt.Errorf("%w: too many Matroska tags", ErrMutationRefused)
		}
		lines = append(lines, line)
		return nil
	}
	const file = "50"
	for _, body := range tree.tags {
		if err := eachMKVElement(body, func(id uint32, data []byte) error {
			if id == 0xEC || id == 0xBF {
				return nil
			}
			if id != mkvTag {
				return add(fmt.Sprintf("%X=%q", id, data))
			}
			level, label, about := "50", "", []string(nil)
			if err := eachMKVElement(data, func(id uint32, data []byte) error {
				if id != mkvTargets {
					return nil
				}
				return eachMKVElement(data, func(id uint32, data []byte) error {
					switch id {
					case 0xEC, 0xBF:
					case mkvTargetType:
						if value := mkvUint(data); value != 0 {
							level = strconv.FormatUint(value, 10)
						}
					case 0x63CA: // TargetType, a word for the level
						label = " " + mkvString(data)
					case mkvTrackUID, mkvEditionUID, mkvChapterUID, mkvAttachmentUID:
						if uid := mkvUint(data); uid != 0 {
							part := tree.parts[id][uid]
							if part == "" {
								part = "nothing"
							}
							about = append(about, part)
						}
					default:
						about = append(about, fmt.Sprintf("%X=%q", id, data))
					}
					return nil
				})
			}); err != nil {
				return err
			}
			target := level + label
			if slices.Sort(about); len(about) > 0 {
				// mkvmerge names the wrong kind of thing for the statistics of a track.
				target = level + " " + strings.Join(about, " ")
			}
			return eachMKVElement(data, func(id uint32, data []byte) error {
				switch id {
				case mkvTargets, 0xEC, 0xBF:
					return nil
				case mkvSimpleTag:
				default:
					return add(fmt.Sprintf("%s %X=%q", target, id, data))
				}
				name, value, err := mkvTagLine(data, 0)
				if err != nil {
					return err
				}
				switch {
				case name == "DURATION", name == "ENCODER" && target == file: // FFmpeg writes its own.
					return nil
				case target == file && skip[mkvTagKey(name)] && !strings.HasPrefix(value, "language="):
					return nil
				}
				return add(target + " " + name + " " + value)
			})
		}); err != nil {
			return nil, err
		}
	}
	title := tree.leaves[fmt.Sprintf("%X.0/%X.0", mkvInfo, mkvTitle)].value
	if line := file + " TITLE " + strconv.Quote(title); title != "" && !skip["TITLE"] && !slices.Contains(lines, line) {
		lines = append(lines, line)
	}
	return lines, nil
}

// mkvTagLine returns the name of a tag as FFmpeg writes it, and all else that it
// holds. The value of a plain text without a language is just the text.
func mkvTagLine(data []byte, depth int) (name, value string, err error) {
	if depth == maxMKVDepth/2 {
		return "", "", fmt.Errorf("%w: Matroska tags nest too deep", ErrMutationRefused)
	}
	language, more := "", ""
	err = eachMKVElement(data, func(id uint32, data []byte) error {
		switch id {
		case 0xEC, 0xBF:
		case mkvTagName:
			name = strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(mkvString(data))), " ", "_")
		case mkvTagLanguage:
			if text := mkvString(data); text != "und" && text != "" {
				language = "language=" + text + " "
			}
		case mkvTagString:
			value += strconv.Quote(mkvString(data))
		case 0x4484: // TagDefault
			if len(data) > 0 && mkvUint(data) != 1 {
				more += " not default"
			}
		case mkvSimpleTag:
			inner, text, err := mkvTagLine(data, depth+1)
			more += " (" + inner + " " + text + ")"
			return err
		default:
			more += fmt.Sprintf(" %X=%q", id, data)
		}
		return nil
	})
	return name, language + value + more, err
}
