package tagwrite

import (
	"bytes"
	"encoding/binary"
	"errors"
	"slices"
	"testing"
)

func TestID3v24Andv23RoundTripMP3WAVAIFF(t *testing.T) {
	fullTags := map[string][]string{
		"TIT2":                        {"Symphony No. 9"},
		"TALB":                        {"Complete Works"},
		"TPE1":                        {"Ludwig van Beethoven", "Berlin Philharmonic"},
		"TPE2":                        {"Berlin Philharmonic"},
		"TSOP":                        {"Beethoven, Ludwig van"},
		"TSOA":                        {"Complete Works"},
		"TSO2":                        {"Berlin Philharmonic"},
		"TRCK":                        {"4/9"},
		"TPOS":                        {"1/2"},
		"TDRC":                        {"2024-05-19"},
		"TCON":                        {"Classical", "Orchestral"},
		"TCOM":                        {"Ludwig van Beethoven"},
		"TCMP":                        {"1"},
		"USLT":                        {"Freude, schöner Götterfunken"},
		"TBPM":                        {"120"},
		"POPM":                        {"user@example.com:255"},
		"COMM":                        {"Remastered edition"},
		"TPUB":                        {"Deutsche Grammophon"},
		"TLAN":                        {"deu"},
		"PCST":                        {"1"},
		"TDES":                        {"Podcast episode description"},
		"TGID":                        {"urn:uuid:1234"},
		"WFED":                        {"https://example.com/feed.xml"},
		"TDRL":                        {"2024-05-20"},
		"MVNM":                        {"Presto - Allegro assai"},
		"MVIN":                        {"4/4"},
		"TXXX:MUSICBRAINZ":            {"mbid-abc-123"},
		"UFID:http://musicbrainz.org": {"track-guid-999"},
	}
	cover := &CoverArt{
		MIMEType:    "image/jpeg",
		Description: "Front",
		PictureType: 3,
		Data:        []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x11, 0x22, 0xFF, 0xD9},
	}

	// 1. MP3 ID3v2.4 round-trip.
	mp3Audio := []byte{0xFF, 0xFB, 0x90, 0x00, 0x01, 0x02, 0x03, 0x04}
	outMP3, err := WriteID3(mp3Audio, ".mp3", fullTags, cover, WriteOptions{})
	if err != nil {
		t.Fatalf("WriteID3 v2.4 MP3: %v", err)
	}
	if !bytes.HasSuffix(outMP3, mp3Audio) {
		t.Fatalf("MP3 audio frames were altered")
	}
	gotTags, gotCover, ver, err := ReadID3(outMP3, ".mp3")
	if err != nil {
		t.Fatalf("ReadID3 v2.4 MP3: %v", err)
	}
	if ver != 4 {
		t.Fatalf("ID3 version = %d, want 4", ver)
	}
	for k, want := range fullTags {
		if !slices.Equal(gotTags[k], want) {
			t.Errorf("v2.4 frame %s = %v, want %v", k, gotTags[k], want)
		}
	}
	if gotCover == nil || !bytes.Equal(gotCover.Data, cover.Data) || gotCover.MIMEType != "image/jpeg" {
		t.Fatalf("cover mismatch: %+v", gotCover)
	}

	// 2. MP3 ID3v2.3 compat mode: TYER + TDAT split and "; " multi-value join.
	outV23, err := WriteID3(mp3Audio, ".mp3", map[string][]string{
		"TIT2": {"Compat Title"},
		"TPE1": {"Artist A", "Artist B"},
		"TDRC": {"2024-05-19"},
	}, nil, WriteOptions{ID3v23Compat: true})
	if err != nil {
		t.Fatalf("WriteID3 v2.3 MP3: %v", err)
	}
	tags23, _, ver23, err := ReadID3(outV23, ".mp3")
	if err != nil {
		t.Fatalf("ReadID3 v2.3 MP3: %v", err)
	}
	if ver23 != 3 {
		t.Fatalf("ID3 version = %d, want 3", ver23)
	}
	if !slices.Equal(tags23["TYER"], []string{"2024"}) {
		t.Fatalf("TYER = %v, want [2024]", tags23["TYER"])
	}
	if !slices.Equal(tags23["TDAT"], []string{"1905"}) {
		t.Fatalf("TDAT = %v, want [1905]", tags23["TDAT"])
	}
	if !slices.Equal(tags23["TPE1"], []string{"Artist A", "Artist B"}) {
		t.Fatalf("TPE1 = %v, want [Artist A Artist B]", tags23["TPE1"])
	}

	// 3. WAV RIFF id3 chunk round-trip.
	var wav bytes.Buffer
	wavBody := bytes.Join([][]byte{
		[]byte("WAVE"),
		[]byte("fmt "), {0x04, 0x00, 0x00, 0x00, 0x01, 0x00, 0x02, 0x00},
		[]byte("data"), {0x04, 0x00, 0x00, 0x00, 0xAA, 0xBB, 0xCC, 0xDD},
	}, nil)
	wav.WriteString("RIFF")
	_ = binary.Write(&wav, binary.LittleEndian, uint32(len(wavBody))) //nolint:gosec // G115: small test fixture.
	wav.Write(wavBody)

	outWAV, err := WriteID3(wav.Bytes(), ".wav", map[string][]string{"TIT2": {"Wave Track"}}, nil, WriteOptions{})
	if err != nil {
		t.Fatalf("WriteID3 WAV: %v", err)
	}
	wavTags, _, _, err := ReadID3(outWAV, ".wav")
	if err != nil {
		t.Fatalf("ReadID3 WAV: %v", err)
	}
	if !slices.Equal(wavTags["TIT2"], []string{"Wave Track"}) {
		t.Fatalf("WAV TIT2 = %v", wavTags["TIT2"])
	}
	if !bytes.Contains(outWAV, []byte{0xAA, 0xBB, 0xCC, 0xDD}) {
		t.Fatalf("WAV audio data chunk lost")
	}

	// 4. AIFF FORM ID3 chunk round-trip.
	var aiff bytes.Buffer
	aiffBody := bytes.Join([][]byte{
		[]byte("AIFF"),
		[]byte("SSND"), {0x00, 0x00, 0x00, 0x04, 0xDE, 0xAD, 0xBE, 0xEF},
	}, nil)
	aiff.WriteString("FORM")
	_ = binary.Write(&aiff, binary.BigEndian, uint32(len(aiffBody))) //nolint:gosec // G115: small test fixture.
	aiff.Write(aiffBody)

	outAIFF, err := WriteID3(aiff.Bytes(), ".aiff", map[string][]string{"TIT2": {"AIFF Track"}}, nil, WriteOptions{})
	if err != nil {
		t.Fatalf("WriteID3 AIFF: %v", err)
	}
	aiffTags, _, _, err := ReadID3(outAIFF, ".aiff")
	if err != nil {
		t.Fatalf("ReadID3 AIFF: %v", err)
	}
	if !slices.Equal(aiffTags["TIT2"], []string{"AIFF Track"}) {
		t.Fatalf("AIFF TIT2 = %v", aiffTags["TIT2"])
	}
	if !bytes.Contains(outAIFF, []byte{0xDE, 0xAD, 0xBE, 0xEF}) {
		t.Fatalf("AIFF SSND chunk lost")
	}
}

func TestFLACVorbisCommentAndPictureRoundTrip(t *testing.T) {
	// Minimal FLAC: fLaC + STREAMINFO (34 bytes, isLast=1) + fake audio frames.
	streamInfo := make([]byte, 34)
	streamInfo[0] = 0x10
	audioFrames := []byte{0xFF, 0xF8, 0x69, 0x04, 0x00, 0x11, 0x22, 0x33}

	var orig bytes.Buffer
	orig.WriteString("fLaC")
	orig.Write([]byte{0x80, 0x00, 0x00, 34})
	orig.Write(streamInfo)
	orig.Write(audioFrames)

	cover := &CoverArt{
		MIMEType:    "image/png",
		Description: "Cover",
		PictureType: 3,
		Data:        []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A},
	}

	out, err := WriteFLAC(orig.Bytes(), map[string][]string{
		"TITLE":  {"FLAC Song"},
		"ARTIST": {"Artist 1", "Artist 2"},
		"DATE":   {"2024-05-19"},
	}, cover, WriteOptions{})
	if err != nil {
		t.Fatalf("WriteFLAC: %v", err)
	}
	if !bytes.HasSuffix(out, audioFrames) {
		t.Fatalf("FLAC audio frames were mutated")
	}

	tags, gotCover, err := ReadFLAC(out)
	if err != nil {
		t.Fatalf("ReadFLAC: %v", err)
	}
	if !slices.Equal(tags["TITLE"], []string{"FLAC Song"}) {
		t.Fatalf("TITLE = %v", tags["TITLE"])
	}
	if !slices.Equal(tags["ARTIST"], []string{"Artist 1", "Artist 2"}) {
		t.Fatalf("ARTIST = %v", tags["ARTIST"])
	}
	if gotCover == nil || !bytes.Equal(gotCover.Data, cover.Data) || gotCover.MIMEType != "image/png" {
		t.Fatalf("FLAC cover mismatch: %+v", gotCover)
	}

	// AllowClear false ignores empty slice; AllowClear true removes key.
	outKeep, err := WriteFLAC(out, map[string][]string{"DATE": {}}, nil, WriteOptions{AllowClear: false})
	if err != nil {
		t.Fatalf("WriteFLAC keep: %v", err)
	}
	tagsKeep, _, _ := ReadFLAC(outKeep)
	if !slices.Equal(tagsKeep["DATE"], []string{"2024-05-19"}) {
		t.Fatalf("DATE should have been preserved when AllowClear=false: %v", tagsKeep["DATE"])
	}

	outClear, err := WriteFLAC(out, map[string][]string{"DATE": {}}, nil, WriteOptions{AllowClear: true})
	if err != nil {
		t.Fatalf("WriteFLAC clear: %v", err)
	}
	tagsClear, _, _ := ReadFLAC(outClear)
	if _, exists := tagsClear["DATE"]; exists {
		t.Fatalf("DATE should have been cleared when AllowClear=true")
	}
}

func TestMP4IlstChplPreservationAndChunkOffsetShift(t *testing.T) {
	// Build a minimal valid MP4 with:
	// [ftyp][moov [trak [mdia [minf [stbl [stco][co64]]]]] [udta [chpl]]][mdat]
	ftyp := buildMP4Box("ftyp", []byte("M4A \x00\x00\x00\x00M4A isom"))
	chplPayload := []byte{0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x07, 'C', 'h', 'a', 'p', 't', 'e', 'r'}
	chplBox := buildMP4Box("chpl", chplPayload)
	udtaBox := buildMP4Box("udta", chplBox)

	// Placeholder stco (1 entry) and co64 (1 entry) to compute initial mdat offset.
	makeSTCO := func(off uint32) []byte {
		p := make([]byte, 12)
		binary.BigEndian.PutUint32(p[4:8], 1)
		binary.BigEndian.PutUint32(p[8:12], off)
		return buildMP4Box("stco", p)
	}
	makeCO64 := func(off uint64) []byte {
		p := make([]byte, 16)
		binary.BigEndian.PutUint32(p[4:8], 1)
		binary.BigEndian.PutUint64(p[8:16], off)
		return buildMP4Box("co64", p)
	}

	buildMoov := func(off uint32) []byte {
		stbl := buildMP4Box("stbl", append(makeSTCO(off), makeCO64(uint64(off))...))
		minf := buildMP4Box("minf", stbl)
		mdia := buildMP4Box("mdia", minf)
		trak := buildMP4Box("trak", mdia)
		return buildMP4Box("moov", append(trak, udtaBox...))
	}

	dummyMoov := buildMoov(0)
	mdatPayload := []byte("AUDIO-SAMPLE-PAYLOAD-XYZ")
	mdatDataOffset := uint32(len(ftyp) + len(dummyMoov) + 8) //nolint:gosec // G115: small test fixture (+8 for mdat box header).
	origMoov := buildMoov(mdatDataOffset)
	mdat := buildMP4Box("mdat", mdatPayload)

	origMP4 := bytes.Join([][]byte{ftyp, origMoov, mdat}, nil)
	if string(origMP4[mdatDataOffset:int(mdatDataOffset)+len(mdatPayload)]) != string(mdatPayload) {
		t.Fatalf("test fixture sanity check failed")
	}

	cover := &CoverArt{
		MIMEType: "image/jpeg",
		Data:     []byte{0xFF, 0xD8, 0xFF, 0xD9},
	}
	outMP4, err := WriteMP4(origMP4, map[string][]string{
		"©nam":    {"Audiobook Title"},
		"©ART":    {"Author Name"},
		"trkn":    {"3/12"},
		"disk":    {"1/2"},
		"tmpo":    {"110"},
		"cpil":    {"1"},
		"TXXX:AS": {"B0012345"},
	}, cover, WriteOptions{})
	if err != nil {
		t.Fatalf("WriteMP4: %v", err)
	}

	// 1. Verify tags & cover round-trip.
	tags, gotCover, err := ReadMP4(outMP4)
	if err != nil {
		t.Fatalf("ReadMP4: %v", err)
	}
	if !slices.Equal(tags["©nam"], []string{"Audiobook Title"}) {
		t.Fatalf("©nam = %v", tags["©nam"])
	}
	if !slices.Equal(tags["trkn"], []string{"3/12"}) {
		t.Fatalf("trkn = %v", tags["trkn"])
	}
	if !slices.Equal(tags["disk"], []string{"1/2"}) {
		t.Fatalf("disk = %v", tags["disk"])
	}
	if !slices.Equal(tags["tmpo"], []string{"110"}) {
		t.Fatalf("tmpo = %v", tags["tmpo"])
	}
	if !slices.Equal(tags["----:com.apple.iTunes:AS"], []string{"B0012345"}) {
		t.Fatalf("freeform = %v", tags["----:com.apple.iTunes:AS"])
	}
	if gotCover == nil || !bytes.Equal(gotCover.Data, cover.Data) {
		t.Fatalf("cover mismatch: %+v", gotCover)
	}

	// The atoms carry the 0xA9 byte, not UTF-8 "©", and ordinals are integers.
	numbered, err := WriteMP4(outMP4, map[string][]string{
		"©nam": {"Renamed"}, "tvsn": {"2"}, "tves": {"5"},
	}, nil, WriteOptions{})
	if err != nil {
		t.Fatalf("WriteMP4 ordinals: %v", err)
	}
	for atom, want := range map[string][]byte{
		"\xa9nam": buildMP4DataBox(1, []byte("Renamed")),
		"tvsn":    buildMP4DataBox(21, []byte{0, 0, 0, 2}),
		"tves":    buildMP4DataBox(21, []byte{0, 0, 0, 5}),
	} {
		if !bytes.Contains(numbered, buildMP4Box(atom, want)) {
			t.Fatalf("atom %q not encoded as expected", atom)
		}
	}
	for _, bad := range []map[string][]string{{"tvsn": {"two"}}, {"title": {"x"}}} {
		if _, err := WriteMP4(outMP4, bad, nil, WriteOptions{}); !errors.Is(err, ErrMutationRefused) {
			t.Fatalf("WriteMP4(%v) = %v, want refusal", bad, err)
		}
	}

	// 2. Verify chpl box survived untouched.
	if !bytes.Contains(outMP4, chplBox) {
		t.Fatalf("QuickTime/Nero chpl chapter box was not preserved!")
	}

	// 3. Verify stco and co64 chunk offsets now point to the exact mdat payload after moov grew.
	newDelta := len(outMP4) - len(origMP4)
	if newDelta <= 0 {
		t.Fatalf("expected moov to grow, delta=%d", newDelta)
	}
	wantNewOffset := int(mdatDataOffset) + newDelta
	if string(outMP4[wantNewOffset:wantNewOffset+len(mdatPayload)]) != string(mdatPayload) {
		t.Fatalf("mdat payload not at expected shifted offset %d", wantNewOffset)
	}
	stcoIdx := bytes.Index(outMP4, []byte("stco"))
	if stcoIdx < 0 {
		t.Fatalf("stco atom missing")
	}
	gotSTCO := int(binary.BigEndian.Uint32(outMP4[stcoIdx+12 : stcoIdx+16]))
	if gotSTCO != wantNewOffset {
		t.Fatalf("stco offset = %d, want %d", gotSTCO, wantNewOffset)
	}
	co64Idx := bytes.Index(outMP4, []byte("co64"))
	if co64Idx < 0 {
		t.Fatalf("co64 atom missing")
	}
	gotCO64 := binary.BigEndian.Uint64(outMP4[co64Idx+12 : co64Idx+20])
	if gotCO64 != uint64(wantNewOffset) { //nolint:gosec // G115: positive test offset.
		t.Fatalf("co64 offset = %d, want %d", gotCO64, wantNewOffset)
	}
}

func TestWriteID3DateReplacesV23DateFrames(t *testing.T) {
	old, err := WriteID3([]byte{0xFF, 0xFB, 0x90, 0x00}, ".mp3", map[string][]string{"TDRC": {"2019-05-06"}}, nil, WriteOptions{ID3v23Compat: true})
	if err != nil {
		t.Fatal(err)
	}
	updated, err := WriteID3(old, ".mp3", map[string][]string{"TDRL": {"2026-03-14"}}, nil, WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	tags, _, _, err := ReadID3(updated, ".mp3")
	if err != nil {
		t.Fatal(err)
	}
	if len(tags["TYER"]) != 0 || len(tags["TDAT"]) != 0 || !slices.Equal(tags["TDRL"], []string{"2026-03-14"}) {
		t.Fatalf("date frames = %v", tags)
	}
}
