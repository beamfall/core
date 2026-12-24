package tagwrite

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// writeAndUndo writes updates to a file holding data and puts the earlier tags
// back as a stored journal would. It returns the file after each step.
func writeAndUndo(t *testing.T, name string, data []byte, updates map[string][]string, opts WriteOptions) (written, undone []byte) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	write := func(tags map[string][]string, opts WriteOptions) (*TagWriteResult, []byte) {
		t.Helper()
		res, err := WriteTags(t.Context(), TagWriteRequest{Root: root, RelPath: name, Tags: tags, Options: opts})
		if err != nil {
			t.Fatal(err)
		}
		got, err := root.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return res, got
	}
	res, written := write(updates, opts)
	restore := map[string][]string{}
	for key := range updates {
		restore[key] = res.Prior.Tags[key]
		if restore[key] != nil && !res.Prior.HoldsRaw(key) {
			t.Errorf("the journal lacks the stored %s", key)
		}
	}
	_, undone = write(restore, WriteOptions{AllowClear: true, Restore: res.Prior.Raw})
	return written, undone
}

func hasReplacementChar(data []byte) bool {
	return bytes.Contains(data, []byte("\uFFFD")) || bytes.Contains(data, []byte("\xfd\xff")) || bytes.Contains(data, []byte("\xff\xfd"))
}

// TestUndoPutsID3FramesBack: the frame that a write replaced returns with its
// encoding byte and bytes, also when they do not fit that encoding.
func TestUndoPutsID3FramesBack(t *testing.T) {
	// UTF-16 with half a surrogate pair, and with an odd last byte.
	texts := map[byte]string{
		0: "Bj\xf6rk", 1: "\xff\xfeB\x00j\x00\x00\xd8k\x00", 2: "\x00B\x00j\xd8\x00\x00k\x00", 3: "Bj\xf6rk", 9: "Bj\xf6rk",
	}
	for _, ver := range []byte{3, 4} {
		for enc, text := range texts {
			end, desc, bom := "\x00", "note", ""
			switch enc {
			case 1:
				end, desc, bom = "\x00\x00", "\xff\xfen\x00o\x00t\x00e\x00", "\xff\xfe"
			case 2:
				end, desc = "\x00\x00", "\x00n\x00o\x00t\x00e"
			}
			for key, payload := range map[string]string{
				"TIT2": text, "TXXX:note": desc + end + text, "COMM": "eng" + bom + end + text, "USLT": "eng" + bom + end + text,
			} {
				for _, compat := range []bool{false, true} {
					t.Run(fmt.Sprintf("v2.%d/encoding %d/%s/compat=%t", ver, enc, key, compat), func(t *testing.T) {
						frame := id3Frame{id: key[:4], flags: [2]byte{0x40, 0}, data: append([]byte{enc}, payload...)}
						artist := id3Frame{id: "TPE1", data: []byte("\x03Mot\xf6rhead")}
						tag, err := serializeID3Tag(ver, []id3Frame{artist, frame})
						if err != nil {
							t.Fatal(err)
						}
						original := append(tag, 0xFF, 0xFB, 0x90, 0x00)
						written, undone := writeAndUndo(t, "a.mp3", original, map[string][]string{key: {"New"}}, WriteOptions{ID3v23Compat: compat})
						if hasReplacementChar(written) {
							t.Errorf("the write stored U+FFFD: %q", written)
						}
						if tags, _, _, err := ReadID3(written, ".mp3"); err != nil || !slices.Equal(tags[key], []string{"New"}) {
							t.Errorf("written %s = %q, %v", key, tags[key], err)
						}
						if ver == 4 && compat { // the artist was converted too, so the order differs
							for _, fr := range []id3Frame{artist, frame} {
								if !bytes.Contains(undone, slices.Concat(fr.flags[:], fr.data)) {
									t.Errorf("undone lacks the original %s: %q", fr.id, undone)
								}
							}
							return
						}
						if !bytes.Equal(undone, original) {
							t.Errorf("undone = %q\nwant %q", undone, original)
						}
					})
				}
			}
		}
	}
}

// TestUndoPutsVorbisAndMP4TagsBack does the same for the other formats, for an
// MP4 item that is UTF-16 and for names that are not UTF-8.
func TestUndoPutsVorbisAndMP4TagsBack(t *testing.T) {
	comments, err := serializeVorbisComment("v", []vorbisComment{"N\xf6TE=J\xf3ga", "TITLE=Bj\xf6rk"})
	if err != nil {
		t.Fatal(err)
	}
	header := binary.BigEndian.AppendUint32(nil, uint32(len(comments))) //nolint:gosec // G115: a few dozen bytes
	header[0] = 0x80 | flacBlockVorbisComment
	flac := slices.Concat([]byte(flacMagic), header, comments, []byte{0xFF, 0xF8})
	item := func(typ string, dt uint32, text string) []byte {
		return buildMP4Box(typ, buildMP4DataBox(dt, []byte(text)))
	}
	freeform := buildMP4Box("----", slices.Concat(buildMP4Box("mean", []byte("\x00\x00\x00\x00com.apple.iTunes")),
		buildMP4Box("name", []byte("\x00\x00\x00\x00N\xf6te")), buildMP4DataBox(1, []byte("J\xf3ga"))))
	mp4 := func(items ...[]byte) []byte {
		meta := buildMP4Box("meta", slices.Concat([]byte{0, 0, 0, 0}, defaultMP4Hdlr(), buildMP4Box("ilst", slices.Concat(items...))))
		return buildMP4Box("moov", buildMP4Box("udta", meta))
	}
	for _, tc := range []struct {
		name, file string
		data       []byte
		updates    map[string][]string
	}{
		{"vorbis", "a.flac", flac, map[string][]string{"TITLE": {"New"}, "NÖTE": {"New"}}},
		{"mp4 latin-1", "a.m4a", mp4(item("\xa9nam", 1, "Bj\xf6rk")), map[string][]string{"©nam": {"New"}}},
		{"mp4 utf-16", "a.m4a", mp4(item("\xa9nam", 2, "\x00B\x00j\x00\xf6\x00r\x00k")), map[string][]string{"©nam": {"New"}}},
		{"mp4 freeform", "a.m4a", mp4(freeform), map[string][]string{"----:com.apple.iTunes:Nöte": {"New"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			written, undone := writeAndUndo(t, tc.file, tc.data, tc.updates, WriteOptions{})
			if hasReplacementChar(written) || !bytes.Contains(written, []byte("New")) || bytes.Contains(written, []byte("J\xf3ga")) {
				t.Errorf("written = %q", written)
			}
			// The Vorbis writer orders comments by name.
			if tc.name == "vorbis" {
				for _, entry := range []string{"N\xf6TE=J\xf3ga", "TITLE=Bj\xf6rk"} {
					if !bytes.Contains(undone, []byte(entry)) {
						t.Errorf("undone lacks %q", entry)
					}
				}
				return
			}
			if !bytes.Equal(undone, tc.data) {
				t.Errorf("undone = %q\nwant %q", undone, tc.data)
			}
		})
	}
}

// TestEncodersRefuseDamagedText: no writer stores bytes it cannot decode, nor
// the U+FFFD that stands for a lost character.
func TestEncodersRefuseDamagedText(t *testing.T) {
	audio := []byte{0xFF, 0xFB, 0x90, 0x00}
	for _, text := range []string{"Bj\xf6rk", "Bj\uFFFDrk"} {
		for _, compat := range []bool{false, true} {
			for _, updates := range []map[string][]string{
				{"TIT2": {text}}, {"TXXX:note": {"ok", text}}, {"TXXX:" + text: {"ok"}}, {"COMM": {text}}, {"USLT": {text}}, {"UFID:x": {text}},
			} {
				if out, err := WriteID3(audio, ".mp3", updates, nil, WriteOptions{ID3v23Compat: compat}); !errors.Is(err, ErrMutationRefused) {
					t.Errorf("ID3 %q, compat %t = %q, %v; want a refusal", updates, compat, out, err)
				}
			}
		}
		if out, err := WriteMP4(buildMP4Box("moov", nil), map[string][]string{"©nam": {text}}, nil, WriteOptions{}); !errors.Is(err, ErrMutationRefused) {
			t.Errorf("MP4 %q = %q, %v; want a refusal", text, out, err)
		}
		if out, err := WriteFLAC([]byte("fLaC\x80\x00\x00\x00"), map[string][]string{"TITLE": {text}}, nil, WriteOptions{}); !errors.Is(err, ErrMutationRefused) {
			t.Errorf("FLAC %q = %q, %v; want a refusal", text, out, err)
		}
	}
}
