package tagwrite

import (
	"bytes"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
)

// Editing one field must leave every other byte of an NFO alone: text before a
// nested element, comments, prefixes, root attributes and text after the XML.
func TestWriteNFOKeepsEverythingElse(t *testing.T) {
	before, after := `<?xml version="1.0" encoding="UTF-8"?>
<!-- made by hand -->
<movie xmlns:x="urn:x" version="2">
  <plot>Leading &amp; text <b>bold</b> tail<!-- why --></plot>
  <x:rating x:max="10">8</x:rating>`, `
  <empty/>
  <uniqueid type="imdb" default="true">tt1</uniqueid>`
	end := "\n</movie>\n<!-- second --><movie><title>Two</title></movie>\n"
	out, err := WriteNFO([]byte(before+"\n  <title>Old</title>"+after+end), "movie", map[string][]string{"title": {"New <1>"}}, WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if want := before + after + "\n  <title>New &lt;1&gt;</title>" + end; string(out) != want {
		t.Fatalf("got\n%s\nwant\n%s", out, want)
	}
	again, err := WriteNFO(out, "movie", map[string][]string{"title": {"New <1>"}}, WriteOptions{})
	if err != nil || !bytes.Equal(again, out) {
		t.Fatalf("a second identical write changed the file: %v\n%s", err, again)
	}
	for in, want := range map[string]string{
		"<movie/>":             "<movie>\n  <title>New</title>\n</movie>",
		`<movie id="1" /><b/>`: "<movie id=\"1\" >\n  <title>New</title>\n</movie><b/>",
		"<movie></movie>":      "<movie>\n  <title>New</title></movie>",
	} {
		out, err := WriteNFO([]byte(in), "movie", map[string][]string{"title": {"New"}}, WriteOptions{})
		if err != nil || string(out) != want {
			t.Errorf("%s = %q, %v; want %q", in, out, err, want)
		}
	}
	// The block writer keeps the text too.
	blocks, err := ReadNFO([]byte(before + end))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := WriteMultiBlockNFO(blocks); err != nil || !bytes.Contains(out, []byte("<plot>Leading &amp; text <b>bold</b> tail</plot>")) {
		t.Errorf("blocks = %s, %v", out, err)
	}
}

func xmpFixture(attrs, children string) []byte {
	return []byte(`<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?><x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">` +
		`<rdf:Description rdf:about="" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:xap="http://ns.adobe.com/xap/1.0/" xmlns:tiff="http://ns.adobe.com/tiff/1.0/"` +
		` xmlns:ms="http://ns.microsoft.com/photo/1.0/" xmlns:Iptc4xmpExt="http://iptc.org/std/Iptc4xmpExt/2008-02-29/"` + attrs + ">" + children +
		"</rdf:Description></rdf:RDF></x:xmpmeta>\n     \n<?xpacket end=\"w\"?>")
}

func buildXMP(t *testing.T, existing []byte, updates map[string][]string, opts WriteOptions) ([]byte, map[string][]string) {
	t.Helper()
	out, err := BuildXMPPacket(existing, updates, opts)
	if err != nil {
		t.Fatal(err)
	}
	tags, err := ParseXMPPacket(out)
	if err != nil {
		t.Fatalf("%v in %s", err, out)
	}
	return out, tags
}

func TestXMPKeepsLanguageAlternatives(t *testing.T) {
	title := `<dc:title><rdf:Alt><rdf:li xml:lang="x-default">Sunset</rdf:li><rdf:li xml:lang="fr">Coucher &amp; mer</rdf:li></rdf:Alt></dc:title>`
	existing := xmpFixture("", title)
	tags, err := ParseXMPPacket(existing)
	if err != nil || !slices.Equal(tags["dc:title"], []string{"Sunset"}) {
		t.Fatalf("title = %v, %v; want the default entry", tags["dc:title"], err)
	}

	// An edit elsewhere leaves the property as it was.
	out, tags := buildXMP(t, existing, map[string][]string{"dc:description": {"A lake"}}, WriteOptions{})
	if !bytes.Contains(out, []byte(title)) || !slices.Equal(tags["dc:description"], []string{"A lake"}) {
		t.Errorf("tags %v in %s", tags, out)
	}
	// An edit changes the default entry only, and an undo puts it back.
	out, tags = buildXMP(t, existing, map[string][]string{"dc:title": {"Sunrise"}}, WriteOptions{})
	if !bytes.Contains(out, []byte(`<rdf:li xml:lang="fr">Coucher &amp; mer</rdf:li>`)) || bytes.Contains(out, []byte("Sunset")) || !slices.Equal(tags["dc:title"], []string{"Sunrise"}) {
		t.Errorf("tags %v in %s", tags, out)
	}
	out, tags = buildXMP(t, out, map[string][]string{"dc:title": {"Sunset"}}, WriteOptions{AllowClear: true})
	if !bytes.Contains(out, []byte("Coucher")) || !slices.Equal(tags["dc:title"], []string{"Sunset"}) {
		t.Errorf("undo: tags %v in %s", tags, out)
	}
	// Clearing keeps the other language and reads as no title.
	out, tags = buildXMP(t, existing, map[string][]string{"dc:title": nil}, WriteOptions{AllowClear: true})
	if !bytes.Contains(out, []byte("Coucher")) || len(tags["dc:title"]) != 0 {
		t.Errorf("clear: tags %v in %s", tags, out)
	}
	// Without a default entry the first language is shown and kept.
	out, tags = buildXMP(t, xmpFixture("", strings.Replace(title, "x-default", "en", 1)), map[string][]string{"dc:title": {"Sunrise"}}, WriteOptions{})
	if !bytes.Contains(out, []byte("Sunset")) || !bytes.Contains(out, []byte("Coucher")) || !slices.Equal(tags["dc:title"], []string{"Sunrise"}) {
		t.Errorf("no default: tags %v in %s", tags, out)
	}
}

// A property may be an attribute or an element, under any prefix. An edit must
// replace the old value in either form and leave the same name in another
// namespace alone.
func TestXMPReplacesEitherPropertyForm(t *testing.T) {
	updates := map[string][]string{"xmp:Rating": {"5"}, "tiff:Make": {"Leica"}}
	for name, existing := range map[string][]byte{
		"elements":   xmpFixture(` ms:Rating="75"`, "<xap:Rating>2</xap:Rating><tiff:Make>Canon</tiff:Make><tiff:Model>R5</tiff:Model>"),
		"attributes": xmpFixture(` xap:Rating = '2' ms:Rating="75" tiff:Make="Canon" tiff:Model="R5"`, ""),
		"both":       xmpFixture(` ms:Rating="75" xap:Rating="2" tiff:Model="R5"`, "<xap:Rating>3</xap:Rating><tiff:Make>Canon</tiff:Make>"),
	} {
		t.Run(name, func(t *testing.T) {
			out, tags := buildXMP(t, existing, updates, WriteOptions{})
			want := map[string][]string{"xmp:Rating": {"5"}, "tiff:Make": {"Leica"}, "tiff:Model": {"R5"}}
			if !maps.EqualFunc(tags, want, slices.Equal) {
				t.Errorf("tags = %v, want %v", tags, want)
			}
			if !bytes.Contains(out, []byte(`ms:Rating="75"`)) || bytes.Contains(out, []byte("Canon")) || bytes.Contains(out, []byte("xap:Rating")) {
				t.Errorf("packet = %s", out)
			}
			again, _ := buildXMP(t, out, updates, WriteOptions{})
			if !bytes.Equal(again, out) {
				t.Errorf("a second identical write changed the packet: %s", again)
			}
			_, cleared := buildXMP(t, existing, map[string][]string{"xmp:Rating": nil}, WriteOptions{AllowClear: true})
			if len(cleared["xmp:Rating"]) != 0 {
				t.Errorf("rating after a clear = %v", cleared["xmp:Rating"])
			}
		})
	}
	selfClosing := []byte(`<rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#"><rdf:Description xmlns:xap="http://ns.adobe.com/xap/1.0/" xap:Rating="1"/></rdf:RDF>`)
	if out, tags := buildXMP(t, selfClosing, updates, WriteOptions{}); !slices.Equal(tags["xmp:Rating"], []string{"5"}) {
		t.Errorf("self-closing: %s", out)
	}
}

func TestXMPLocationKeepsWhatItCannotRebuild(t *testing.T) {
	one := `<Iptc4xmpExt:LocationCreated><rdf:Bag><rdf:li Iptc4xmpExt:City="Paris"><Iptc4xmpExt:CountryName>France</Iptc4xmpExt:CountryName></rdf:li></rdf:Bag></Iptc4xmpExt:LocationCreated>`
	_, tags := buildXMP(t, xmpFixture("", one), map[string][]string{"iptcExt:LocationCreated.City": {"Lyon"}}, WriteOptions{})
	if !slices.Equal(tags["iptcExt:LocationCreated.City"], []string{"Lyon"}) || !slices.Equal(tags["iptcExt:LocationCreated.CountryName"], []string{"France"}) {
		t.Errorf("tags = %v", tags)
	}
	for name, location := range map[string]string{
		"another field":    strings.Replace(one, "<Iptc4xmpExt:CountryName>", "<Iptc4xmpExt:WorldRegion>Europe</Iptc4xmpExt:WorldRegion><Iptc4xmpExt:CountryName>", 1),
		"another location": strings.Replace(one, "</rdf:Bag>", `<rdf:li Iptc4xmpExt:City="Nice"/></rdf:Bag>`, 1),
	} {
		existing := xmpFixture("", location)
		if _, err := BuildXMPPacket(existing, map[string][]string{"iptcExt:LocationCreated.City": {"Lyon"}}, WriteOptions{}); !errors.Is(err, ErrMutationRefused) {
			t.Errorf("%s: %v, want a refusal", name, err)
		}
		if out, _ := buildXMP(t, existing, map[string][]string{"xmp:Rating": {"1"}}, WriteOptions{}); !bytes.Contains(out, []byte(location)) {
			t.Errorf("%s: an unrelated edit changed it: %s", name, out)
		}
	}
}
