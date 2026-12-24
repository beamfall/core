package tagwrite

import (
	"errors"
	"strings"
	"testing"
)

const calibreOPF = `<?xml version='1.0' encoding='utf-8'?>
<package xmlns="http://www.idpf.org/2007/opf" unique-identifier="uuid_id" version="2.0">
    <metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">
        <dc:identifier opf:scheme="calibre" id="calibre_id">12</dc:identifier>
        <dc:identifier opf:scheme="uuid" id="uuid_id">0a1b</dc:identifier>
        <dc:title>Old</dc:title>
        <dc:creator opf:file-as="Marsh, Ada" opf:role="aut">Ada Marsh</dc:creator>
        <dc:creator opf:file-as="Reed, Bo" opf:role="aut">Bo Reed</dc:creator>
        <dc:contributor opf:file-as="calibre" opf:role="bkp">calibre (7.0) [https://calibre-ebook.com]</dc:contributor>
        <dc:date>2020-01-01T00:00:00+00:00</dc:date>
        <dc:language>eng</dc:language>
        <dc:subject>Fiction</dc:subject>
        <dc:subject>Sea</dc:subject>
        <meta name="calibre:series" content="Tides"/>
        <meta name="calibre:series_index" content="2"/>
        <meta name="calibre:timestamp" content="2020-02-02T00:00:00+00:00"/>
    </metadata>
    <guide>
        <reference type="cover" title="Cover" href="cover.jpg"/>
    </guide>
</package>
`

func opfWith(children string) string {
	return `<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="pub"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">` +
		children + `</metadata></package>`
}

// A write to a separate file changes the values it was asked to change. What
// else those entries hold stays with them, or the file is refused as it is.
func TestSidecarWritesKeepWhatEntriesHold(t *testing.T) {
	const (
		author  = `<dc:creator id="a1" opf:role="aut" opf:file-as="Marsh, Ada">Ada Marsh</dc:creator>`
		refines = `<meta refines="#a1" property="display-seq">1</meta>`
		aut     = "dc:creator[aut]"
		lrc     = "[ti:Old]\n[ar: Ada, Bo ]\n[00:01.00]One\n"
	)
	xmp := func(attrs, children string) string { return string(xmpFixture(attrs, children)) }
	kodi := `<movie><title>Old</title><ratings><rating name="imdb" max="10" default="true"><value>7.1</value></rating></ratings>` +
		`<genre>Drama</genre><genre>Sea</genre><uniqueid type="imdb" default="true">tt1</uniqueid><actor><name>Ada</name><role>Queen</role></actor><actor><name>Bo</name></actor></movie>`
	for _, tc := range []struct {
		name, file, data string
		updates          map[string][]string
		kept, gone       []string // none of either: refused
	}{
		// OPF
		{"changed author and a new one", "a.opf", opfWith(author + refines), map[string][]string{aut: {"Ada Moor", "Bo Reed"}}, nil, nil},
		{"new author", "a.opf", opfWith(author + refines), map[string][]string{aut: {"Ada Marsh", "Bo Reed"}}, []string{author, refines, ">Bo Reed<"}, nil},
		{"changed author", "a.opf", opfWith(author + refines), map[string][]string{aut: {"Ada Moor"}}, []string{`<dc:creator id="a1" opf:role="aut">Ada Moor</dc:creator>`, refines}, []string{"Marsh"}},
		{"changed author among others", "a.opf", opfWith(author + `<dc:creator opf:role="aut">Bo Reed</dc:creator>`), map[string][]string{aut: {"Ada Moor", "Bo Reed", "Cy"}}, []string{`<dc:creator id="a1" opf:role="aut">Ada Moor<`, ">Bo Reed<", ">Cy<"}, nil},
		{"removed author in use", "a.opf", opfWith(author + `<dc:creator opf:role="aut">Bo Reed</dc:creator>` + refines), map[string][]string{aut: {}}, nil, nil},
		{"removed identifier of the package", "a.opf", opfWith(`<dc:identifier id="pub" opf:scheme="uuid">1</dc:identifier>`), map[string][]string{"dc:identifier[uuid]": {}}, nil, nil},
		{"title language", "a.opf", opfWith(`<dc:title id="t" xml:lang="fr">Vieux</dc:title>`), map[string][]string{"dc:title": {"Neuf"}}, []string{`<dc:title id="t" xml:lang="fr">Neuf</dc:title>`}, nil},
		{"title comment", "a.opf", opfWith(`<dc:title>Old<!-- why --></dc:title>`), map[string][]string{"dc:title": {"New"}}, nil, nil},
		{"empty title with an id", "a.opf", opfWith(`<dc:title id="t" />`), map[string][]string{"dc:title": {"New"}}, []string{`<dc:title id="t">New</dc:title>`}, nil},
		{"old form", "a.opf", `<package><metadata><dc-metadata xmlns:dc="http://purl.org/dc/elements/1.0/"><dc:Title>Old</dc:Title></dc-metadata><x-metadata/></metadata></package>`, map[string][]string{"dc:title": {"New"}}, nil, nil},
		{"old form in small letters", "a.opf", `<package><metadata><dc-metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Old</dc:title></dc-metadata></metadata></package>`, map[string][]string{"dc:title": {"New"}}, nil, nil},
		{"title in capitals", "a.opf", opfWith(`<dc:Title>Old</dc:Title>`), map[string][]string{"dc:title": {"New"}}, nil, nil},
		{"meta with an id", "a.opf", opfWith(`<meta id='m' content='Old' name='calibre:series'/>`), map[string][]string{"calibre:series": {`A "B"`}}, []string{`<meta id='m' content="A &#34;B&#34;" name='calibre:series'/>`}, nil},
		{"fewer subjects", "a.opf", calibreOPF, map[string][]string{"dc:title": {"New"}, "dc:subject": {"Sea"}}, []string{"<dc:title>New<", "<dc:subject>Sea<", `opf:file-as="Marsh, Ada"`}, []string{"Fiction"}},
		{"Calibre authors", "a.opf", calibreOPF, map[string][]string{"dc:title": {"New"}, aut: {"Ada Moor", "Cy Dunn", "Di"}, "dc:subject": {"Fiction", "Sea"}, "calibre:series": {"Waves"}}, []string{
			`<dc:title>New</dc:title>`, ">Ada Moor<", ">Cy Dunn<", ">Di<", `<meta name="calibre:series" content="Waves"/>`, `id="uuid_id">0a1b<`, "<dc:subject>Fiction</dc:subject>\n        <dc:subject>Sea</dc:subject>\n        <meta",
			`opf:file-as="calibre" opf:role="bkp"`, `href="cover.jpg"`}, []string{"Marsh", "Reed", "Tides"}},
		// NFO
		{"actor fields", "a.nfo", kodi, map[string][]string{"actor/name": {"Ada Moor", "Bo"}}, nil, nil},
		{"Kodi", "a.nfo", kodi, map[string][]string{"title": {"New"}, "genre": {"Drama", "Sea", "War"}, "uniqueid[imdb]": {"tt2"}, "actor/name": {"Ada", "Bo", "Cy"}}, []string{
			"<title>New</title>", `<uniqueid type="imdb" default="true">tt2</uniqueid>`, "<role>Queen</role>", "<name>Cy</name>", `<rating name="imdb" max="10" default="true"><value>7.1</value></rating>`, "<genre>War</genre>"}, nil},
		{"two blocks", "a.nfo", "<episodedetails><title>One</title></episodedetails><episodedetails><title>Two</title></episodedetails>", map[string][]string{"title": {"New"}}, []string{"<title>New</title>", "<title>Two</title>"}, []string{"One"}},
		{"field attributes", "a.nfo", `<movie><thumb aspect="poster">a</thumb><thumb aspect="banner">b</thumb></movie>`, map[string][]string{"thumb": {"c", "d"}}, nil, nil},
		{"fewer genres", "a.nfo", kodi, map[string][]string{"genre": {"Drama"}}, []string{"<genre>Drama<"}, []string{"<genre>Sea<"}},
		// XMP
		{"rating with a qualifier", "a.xmp", xmp("", `<xap:Rating rdf:parseType="Resource"><rdf:value>3</rdf:value><ms:By>me</ms:By></xap:Rating>`), map[string][]string{"xmp:Rating": {"4"}}, nil, nil},
		{"rating with an attribute", "a.xmp", xmp("", `<xap:Rating ms:By="me">3</xap:Rating>`), map[string][]string{"xmp:Rating": {"4"}}, nil, nil},
		{"rating by reference", "a.xmp", xmp("", `<xap:Rating rdf:resource="urn:r"/>`), map[string][]string{"xmp:Rating": {"4"}}, nil, nil},
		{"several makers", "a.xmp", xmp("", `<tiff:Make><rdf:Bag><rdf:li>A</rdf:li><rdf:li>B</rdf:li></rdf:Bag></tiff:Make>`), map[string][]string{"tiff:Make": {"C"}}, nil, nil},
		{"structured keywords", "a.xmp", xmp("", `<dc:subject><rdf:Bag><rdf:li rdf:parseType="Resource"><rdf:value>sea</rdf:value><ms:By>me</ms:By></rdf:li></rdf:Bag></dc:subject>`), map[string][]string{"dc:subject": {"sky"}}, nil, nil},
		{"keyword languages", "a.xmp", xmp("", `<dc:subject><rdf:Bag><rdf:li xml:lang="en">sea</rdf:li></rdf:Bag></dc:subject>`), map[string][]string{"dc:subject": {"sea", "sky"}}, nil, nil},
		{"keyword languages that stay", "a.xmp", xmp(` xap:Rating="3"`, `<dc:subject><rdf:Bag><rdf:li xml:lang="en">sea</rdf:li></rdf:Bag></dc:subject>`), map[string][]string{"dc:subject": {"sea"}, "xmp:Rating": {"4"}}, []string{`<rdf:li xml:lang="en">sea</rdf:li>`, ">4</xmp:Rating>"}, nil},
		{"title in one language", "a.xmp", xmp("", `<dc:title xml:lang="fr">Vieux</dc:title>`), map[string][]string{"dc:title": {"New"}}, []string{`<rdf:li xml:lang="fr">Vieux</rdf:li>`, ">New<"}, nil},
		{"Lightroom", "a.xmp", xmp(` xap:Rating="3" xmlns:crs="http://ns.adobe.com/camera-raw-settings/1.0/" crs:Exposure2012="+0.50"`, `<dc:subject><rdf:Bag><rdf:li>sea</rdf:li><rdf:li>sky</rdf:li></rdf:Bag></dc:subject><crs:ToneCurvePV2012><rdf:Seq><rdf:li>0, 0</rdf:li></rdf:Seq></crs:ToneCurvePV2012>`),
			map[string][]string{"xmp:Rating": {"5"}, "dc:subject": {"sea"}, "dc:title": {"New"}}, []string{">5</xmp:Rating>", `crs:Exposure2012="+0.50"`, "<rdf:li>0, 0</rdf:li>", "<rdf:li>sea</rdf:li>", ">New<"}, []string{"<rdf:li>sky"}},
		{"darktable", "a.xmp", xmp(` xap:Rating="1" xmlns:darktable="http://darktable.sf.net/" darktable:history_end="2"`, `<darktable:history><rdf:Seq><rdf:li darktable:num="0" darktable:operation="exposure"/></rdf:Seq></darktable:history>`),
			map[string][]string{"xmp:Rating": {"2"}, "dc:subject": {"sea"}}, []string{">2</xmp:Rating>", `darktable:history_end="2"`, `<rdf:li darktable:num="0" darktable:operation="exposure"/>`}, nil},
		// JSON
		{"structured series", "metadata.json", `{"series":[{"name":"Tides","sequence":"2"}]}`, map[string][]string{"series": {"Waves"}}, nil, nil},
		{"numbered series that stays", "metadata.json", `{"title":"Old","series": ["Ser #1"]}`, map[string][]string{"title": {"New"}, "series": {"Ser"}, "seriesSequence": {"1"}}, []string{`{"title":"New","series": ["Ser #1"]}`}, nil},
		{"several numbered series that stay", "metadata.json", `{"title":"Old","series":["A #1.5","B #2"]}`, map[string][]string{"title": {"New"}, "series": {"B"}, "seriesSequence": {"2.0"}}, []string{`{"title":"New","series":["A #1.5","B #2"]}`}, nil},
		{"range and a number sign in the name", "metadata.json", `{"title":"Old","series":["C# Club #1-3","Tag #II"]}`, map[string][]string{"title": {"New"}, "series": {"C# Club", "Tag #II"}, "seriesSequence": {"1-3"}}, []string{`{"title":"New","series":["C# Club #1-3","Tag #II"]}`}, nil},
		{"new number in one of several series", "metadata.json", `{"series":["A #1.5","B #2"]}`, map[string][]string{"series": {"B"}, "seriesSequence": {"2.5"}}, []string{`"A #1.5"`, `"B #2.5"`}, []string{"seriesSequence"}},
		{"new number for a series without one", "metadata.json", `{"series":["A","B #2"]}`, map[string][]string{"series": {"A"}, "seriesSequence": {"4"}}, []string{`"A #4"`, `"B #2"`}, []string{"seriesSequence"}},
		{"new name of a numbered series", "metadata.json", `{"series":["Ser #1"]}`, map[string][]string{"series": {"New"}, "seriesSequence": {"1"}}, []string{`"New #1"`}, []string{"seriesSequence", "Ser"}},
		{"new name without its number", "metadata.json", `{"series":["Ser #1"]}`, map[string][]string{"series": {"New"}}, nil, nil},
		{"new name among numbered series", "metadata.json", `{"series":["A #1","B #2"]}`, map[string][]string{"series": {"C"}, "seriesSequence": {"1"}}, nil, nil},
		{"series there twice", "metadata.json", `{"series":["A #1","A #2"]}`, map[string][]string{"series": {"A"}, "seriesSequence": {"3"}}, nil, nil},
		{"number no name can hold", "metadata.json", `{"series":["A #1"]}`, map[string][]string{"series": {"A"}, "seriesSequence": {"1 # 2"}}, nil, nil},
		{"series without numbers", "metadata.json", `{"series":["Ser"],"seriesSequence":"1"}`, map[string][]string{"series": {"Ser"}, "seriesSequence": {"2"}}, []string{`"series":["Ser"],"seriesSequence":"2"`}, nil},
		{"structured field", "a.json", `{"location":{"city":"Rome"}}`, map[string][]string{"location": {"Paris"}}, nil, nil},
		{"structured field to clear", "a.json", `{"location":{"city":"Rome"}}`, map[string][]string{"location": {}}, nil, nil},
		{"list, number and form", "a.json", `{"people":["Ada"],"year":2020,"on":true,"authors": [ "A",  "B" ]}`, map[string][]string{"people": {"Bo"}, "year": {"2021"}, "on": {"false"}, "authors": {"A", "B"}}, []string{`"year":2021,"on":false,"authors": [ "A",  "B" ]`, `"people":[`, `"Bo"`}, nil},
		// LRC
		{"repeated header", "a.lrc", "[ar:Ada]\n[ar:Bo]\n[00:01.00]One\n", map[string][]string{"ar": {"Cy"}}, nil, nil},
		{"several headers in a line", "a.lrc", "[ti:Old][ar:Ada]\n", map[string][]string{"ti": {"New"}}, nil, nil},
		{"several values", "a.lrc", lrc, map[string][]string{"ar": {"Ada", "Bo"}}, nil, nil},
		{"value that stays", "a.lrc", lrc, map[string][]string{"ti": {"New"}, "ar": {"Ada, Bo"}}, []string{"[ti:New]\n[ar: Ada, Bo ]\n[00:01.00]One\n"}, nil},
		{"unknown encoding", "a.lrc", "[ti:\xc0\xcf]\n[00:01.00]\xc0\xcf\n", map[string][]string{"ti": {"\u00e9"}}, nil, nil},
		{"unknown encoding kept", "a.lrc", "[ti:\xc0\xcf]\n[00:01.00]\xc0\xcf\n", map[string][]string{"ti": {"New"}}, []string{"[ti:New]\n[00:01.00]\xc0\xcf\n"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			format := tc.file[strings.LastIndexByte(tc.file, '.')+1:]
			data := []byte(tc.data)
			out, _, _, err := updateContent(data, format, tc.file, TagWriteRequest{Tags: tc.updates, Options: WriteOptions{AllowClear: true}})
			if string(data) != tc.data {
				t.Fatal("the write changed its input")
			}
			if len(tc.kept)+len(tc.gone) == 0 {
				if !errors.Is(err, ErrMutationRefused) {
					t.Fatalf("got %v and\n%s\nwant a refusal", err, out)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, part := range tc.kept {
				if !strings.Contains(string(out), part) {
					t.Errorf("lost %q in\n%s", part, out)
				}
			}
			for _, part := range tc.gone {
				if strings.Contains(string(out), part) {
					t.Errorf("still %q in\n%s", part, out)
				}
			}
			again, _, _, err := updateContent(out, format, tc.file, TagWriteRequest{Tags: tc.updates})
			if err != nil || string(again) != string(out) {
				t.Errorf("a second write gave %v and\n%s", err, again)
			}
		})
	}
}
