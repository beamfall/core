package tagwrite

import (
	"bytes"
	"errors"
	"slices"
	"testing"
)

func TestSidecarsReadLegacyText(t *testing.T) {
	const lrc = "[ti:Bj\xf6rk]\n[ar:Mot\xf6rhead]\n[00:01.00]J\xf3ga\n"
	tags, original := decodeLegacyTags(ReadLRC([]byte(lrc)))
	if !slices.Equal(tags["ti"], []string{"Björk"}) || string(original["ti"][0]) != "Bj\xf6rk" {
		t.Errorf("lrc = %q, %q", tags, original)
	}
	out, err := WriteLRC([]byte(lrc), map[string][]string{"ti": {"New"}}, WriteOptions{})
	if err != nil || !bytes.Contains(out, []byte("Mot\xf6rhead")) || !bytes.Contains(out, []byte("J\xf3ga")) {
		t.Errorf("lrc after a write = %q, %v", out, err)
	}

	const doc = `{"title":"Bj` + "\xf6" + `rk","note":"J` + "\xf3" + `ga"}`
	tags, err = ReadJSONSidecar([]byte(doc))
	if err != nil || !slices.Equal(tags["title"], []string{"Björk"}) {
		t.Errorf("json = %q, %v", tags, err)
	}
	out, err = WriteJSONSidecar([]byte(doc), map[string][]string{"title": {"New"}}, false, WriteOptions{})
	if err != nil || !bytes.Contains(out, []byte("Jóga")) {
		t.Errorf("json after a write = %q, %v", out, err)
	}
	_, err = WriteJSONSidecar([]byte("{\"note\":\"\x81\"}"), map[string][]string{"title": {"New"}}, false, WriteOptions{})
	if !errors.Is(err, ErrMutationRefused) {
		t.Errorf("json that cannot be kept: %v, want a refusal", err)
	}
}

func TestLegacyTagsDecodeEachValue(t *testing.T) {
	frame := id3Frame{id: "TPE1", data: []byte("\x03Bj\xf6rk\x00Sigur Rós")}
	tags, _ := decodeID3Frames(4, []id3Frame{frame})
	if tags, _ = decodeLegacyTags(tags); !slices.Equal(tags["TPE1"], []string{"Björk", "Sigur Rós"}) {
		t.Errorf("TPE1 = %q", tags["TPE1"])
	}
	_, comments, err := parseVorbisComment([]byte("\x00\x00\x00\x00\x01\x00\x00\x00\x06\x00\x00\x00k\xf6=v\xf6x"))
	if err != nil || len(comments) != 1 || comments[0].key != "k\xf6" || comments[0].val != "v\xf6x" {
		t.Errorf("vorbis comment = %q, %v", comments, err)
	}
}
