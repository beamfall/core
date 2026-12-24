package tagwrite

import (
	"strings"
	"testing"
)

func TestWriteID3KeepsTagVersionAndUntouchedFrames(t *testing.T) {
	comment := id3Frame{id: "COMM", data: append([]byte{0, 'e', 'n', 'g'}, "iTunSMPB\x00 00000000"...)}
	tag, err := serializeID3Tag(3, []id3Frame{comment})
	if err != nil {
		t.Fatal(err)
	}
	out, err := WriteID3(append(tag, 0xFF, 0xFB, 0x90, 0x00), ".mp3", map[string][]string{"TIT2": {"New"}}, nil, WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	written, err := extractID3TagBytes(out, ".mp3")
	if err != nil {
		t.Fatal(err)
	}
	ver, frames, err := parseID3Tag(written)
	if err != nil {
		t.Fatal(err)
	}
	if ver != 3 {
		t.Fatalf("version = %d, want 3", ver)
	}
	for _, fr := range frames {
		if fr.id == "COMM" && string(fr.data) == string(comment.data) {
			return
		}
	}
	t.Fatal("untouched comment frame was rewritten")
}

func TestXMPPreservedElementsKeepPrefixes(t *testing.T) {
	existing := []byte(`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">` +
		`<rdf:Description rdf:about="" xmlns:crs="http://ns.adobe.com/camera-raw-settings/1.0/">` +
		`<crs:ToneCurve><rdf:Seq><rdf:li xml:lang="en">0, 0</rdf:li></rdf:Seq></crs:ToneCurve>` +
		`<crs:Look xmlns:foo="urn:foo"><foo:bar>1</foo:bar></crs:Look></rdf:Description></rdf:RDF></x:xmpmeta>`)
	_, _, children := extractUnknownXMPContent(existing)
	got := strings.Join(children, "")
	for _, want := range []string{"<rdf:Seq>", `<rdf:li xml:lang="en">`, "</rdf:li>", "<foo:bar>"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
}

func TestWriteMP4ReplacesFreeformAtomsIgnoringCase(t *testing.T) {
	if !replacesFreeform(map[string][]string{"----:com.apple.iTunes:ASIN": nil}, "----:com.apple.iTunes:asin") {
		t.Fatal("a differently cased atom would be kept beside the new one")
	}
}
