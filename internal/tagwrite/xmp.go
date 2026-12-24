package tagwrite

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// --- XMP Sidecar & Embedded Packet (MWG-Compliant RDF/XML) ---

const (
	rdfNamespace      = "http://www.w3.org/1999/02/22-rdf-syntax-ns#"
	xmpLocationKey    = "iptcExt:LocationCreated"
	xmpLocationPrefix = xmpLocationKey + "."
)

var xmpNamespaces = map[string]string{
	"dc":        "http://purl.org/dc/elements/1.1/",
	"xmp":       "http://ns.adobe.com/xap/1.0/",
	"lr":        "http://ns.adobe.com/lightroom/1.0/",
	"iptcExt":   "http://iptc.org/std/Iptc4xmpExt/2008-02-29/",
	"photoshop": "http://ns.adobe.com/photoshop/1.0/",
	"exif":      "http://ns.adobe.com/exif/1.0/",
	"tiff":      "http://ns.adobe.com/tiff/1.0/",
}

// xmpOrder lists the managed properties in the order a new packet holds them.
var xmpOrder = []string{
	"xmp:Rating", "xmp:CreateDate", "photoshop:City", "exif:DateTimeOriginal", "tiff:Make", "tiff:Model",
	"dc:title", "dc:description", "dc:subject", "lr:hierarchicalSubject", xmpLocationKey,
}

var xmpLocationFields = []string{"CountryName", "ProvinceState", "City", "Sublocation"}

const emptyXMPPacket = `<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?>
<x:xmpmeta xmlns:x="adobe:ns:meta/">
  <rdf:RDF xmlns:rdf="` + rdfNamespace + `">
    <rdf:Description rdf:about="">
    </rdf:Description>
  </rdf:RDF>
</x:xmpmeta>
<?xpacket end="w"?>
`

// inXMPNamespace reports whether name is in the namespace prefix usually
// names. A packet that never declares the prefix still matches by it.
func inXMPNamespace(name xml.Name, prefix string) bool {
	if prefix == "rdf" {
		return name.Space == rdfNamespace || name.Space == prefix
	}
	return name.Space == xmpNamespaces[prefix] || name.Space == prefix
}

// xmpKey returns the managed key name stands for, or "".
func xmpKey(name xml.Name) string {
	for _, key := range xmpOrder {
		prefix, local, _ := strings.Cut(key, ":")
		if name.Local == local && inXMPNamespace(name, prefix) {
			return key
		}
	}
	return ""
}

// xmpItem is one rdf:li of a property.
type xmpItem struct {
	lang, text string
}

// xmpProp is one managed property, as an attribute (attr >= 0) or an element.
type xmpProp struct {
	key        string
	desc, attr int
	start, end int64
	items      []xmpItem
	location   map[string]string
	// complex marks content the writers cannot build again.
	complex bool
}

// xmpDescription is one top-level rdf:Description. closing is the offset of
// its end tag, which equals body when the element closes itself.
type xmpDescription struct {
	start, body, closing int64
	attrs                []xml.Attr
}

type xmpPacket struct {
	descs  []xmpDescription
	props  []xmpProp
	hasRDF bool
	// nodes reports elements in rdf:RDF that are not a Description.
	nodes bool
}

// readXMPPacket locates every managed property of a packet.
func readXMPPacket(data []byte) (xmpPacket, error) {
	var packet xmpPacket
	dec := xml.NewDecoder(bytes.NewReader(data))
	inRDF, inDesc := false, false
	for {
		start := dec.InputOffset()
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return packet, nil
		}
		if err != nil {
			return packet, fmt.Errorf("tagwrite: parse xmp: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			desc := len(packet.descs) - 1
			switch {
			case inDesc:
				prop, err := readXMPProperty(dec, t)
				if err != nil {
					return packet, fmt.Errorf("tagwrite: parse xmp: %w", err)
				}
				if prop.key = xmpKey(t.Name); prop.key != "" {
					prop.desc, prop.attr, prop.start, prop.end = desc, -1, start, dec.InputOffset()
					packet.props = append(packet.props, prop)
				}
			case t.Name.Local == "Description" && inXMPNamespace(t.Name, "rdf"):
				inDesc = true
				packet.descs = append(packet.descs, xmpDescription{start: start, body: dec.InputOffset(), attrs: t.Attr})
				for i, attr := range t.Attr {
					if key := xmpKey(attr.Name); key != "" {
						packet.props = append(packet.props, xmpProp{key: key, desc: desc + 1, attr: i, items: []xmpItem{{text: attr.Value}}})
					}
				}
			case t.Name.Local == "RDF" && inXMPNamespace(t.Name, "rdf"):
				inRDF, packet.hasRDF = true, true
			case inRDF:
				packet.nodes = true
				if err := dec.Skip(); err != nil {
					return packet, fmt.Errorf("tagwrite: parse xmp: %w", err)
				}
			}
		case xml.EndElement:
			if inDesc {
				inDesc = false
				packet.descs[len(packet.descs)-1].closing = start
			} else if t.Name.Local == "RDF" {
				inRDF = false
			}
		}
	}
}

// readXMPProperty reads the property element start opened, up to its end.
func readXMPProperty(dec *xml.Decoder, start xml.StartElement) (xmpProp, error) {
	prop := xmpProp{location: map[string]string{}}
	isLi := func(name xml.Name) bool { return name.Local == "li" && inXMPNamespace(name, "rdf") }
	locationField := func(name xml.Name) string {
		if inXMPNamespace(name, "iptcExt") {
			for _, field := range xmpLocationFields {
				if name.Local == field {
					return field
				}
			}
		}
		return ""
	}
	visit := func(se xml.StartElement) {
		for _, attr := range se.Attr {
			switch {
			case locationField(attr.Name) != "":
				prop.location[locationField(attr.Name)] = attr.Value
			case attr.Name.Space == "xmlns" || attr.Name.Local == "xmlns" || attr.Name.Local == "lang":
			case !inXMPNamespace(attr.Name, "rdf") || attr.Name.Local != "parseType" || attr.Value != "Resource":
				prop.complex = true
			}
		}
	}
	visit(start)
	stack := []xml.Name{start.Name}
	text := []*strings.Builder{{}}
	var own strings.Builder
	for len(stack) > 0 {
		tok, err := dec.Token()
		if err != nil {
			return prop, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			visit(t)
			if isLi(t.Name) {
				prop.items = append(prop.items, xmpItem{lang: attrLang(t)})
			} else if !inXMPNamespace(t.Name, "rdf") && locationField(t.Name) == "" || t.Name.Local == "value" {
				prop.complex = true
			}
			stack = append(stack, t.Name)
			text = append(text, &strings.Builder{})
		case xml.CharData:
			_, _ = text[len(text)-1].Write(t) // A strings.Builder never fails.
		case xml.EndElement:
			last := len(stack) - 1
			value := text[last].String()
			switch field := locationField(stack[last]); {
			case last == 0:
				own.WriteString(value)
			case isLi(stack[last]):
				prop.items[len(prop.items)-1].text = value
			case field != "":
				prop.location[field] = value
			}
			stack, text = stack[:last], text[:last]
		case xml.Comment, xml.ProcInst:
			prop.complex = true
		}
	}
	if strings.TrimSpace(own.String()) != "" && len(prop.items) == 0 {
		prop.items = []xmpItem{{lang: attrLang(start), text: own.String()}}
	}
	return prop, nil
}

func attrLang(t xml.StartElement) string {
	for _, attr := range t.Attr {
		if attr.Name.Local == "lang" {
			return attr.Value
		}
	}
	return ""
}

// defaultItem returns the index of the entry a language alternative shows
// when no language is asked for, or -1 when it has none.
func (p xmpProp) defaultItem() int {
	for i, item := range p.items {
		if item.lang == "" || strings.EqualFold(item.lang, "x-default") {
			return i
		}
	}
	return -1
}

// ParseXMPPacket parses MWG-compliant XMP RDF/XML into a tag map supporting
// dc:description, dc:title, dc:subject, lr:hierarchicalSubject, xmp:Rating,
// and iptcExt:LocationCreated subfields. A language alternative reads as its
// default entry, or its first when it has no default.
func ParseXMPPacket(data []byte) (map[string][]string, error) {
	tags := make(map[string][]string)
	if len(bytes.TrimSpace(data)) == 0 {
		return tags, nil
	}
	if len(data) > maxSidecar {
		return nil, fmt.Errorf("%w: XMP exceeds %d bytes", ErrMutationRefused, maxSidecar)
	}
	packet, err := readXMPPacket(data)
	if err != nil {
		return nil, err
	}
	for _, prop := range packet.props {
		set := func(key, text string) {
			if text = strings.TrimSpace(text); text != "" {
				tags[key] = []string{text}
			}
		}
		switch {
		case prop.key == xmpLocationKey:
			for field, text := range prop.location {
				set(xmpLocationPrefix+field, text)
			}
		case len(prop.items) == 0:
		case prop.key == "dc:subject" || prop.key == "lr:hierarchicalSubject":
			for _, item := range prop.items {
				if text := strings.TrimSpace(item.text); text != "" {
					tags[prop.key] = append(tags[prop.key], text)
				}
			}
		default:
			set(prop.key, prop.items[max(prop.defaultItem(), 0)].text)
		}
	}
	return tags, nil
}

// BuildXMPPacket sets the updated properties in an XMP packet, or in a new one
// when existing is empty. Everything else in the packet stays byte for byte.
func BuildXMPPacket(existing []byte, updates map[string][]string, opts WriteOptions) ([]byte, error) {
	var packet xmpPacket
	var err error
	blank := len(bytes.TrimSpace(existing)) == 0
	if !blank {
		if packet, err = readXMPPacket(existing); err != nil {
			return nil, err
		}
	}
	if len(packet.descs) == 0 {
		if packet.nodes || !blank && !packet.hasRDF {
			return nil, fmt.Errorf("%w: the xmp packet has no rdf:Description", ErrMutationRefused)
		}
		existing = []byte(emptyXMPPacket)
		if packet, err = readXMPPacket(existing); err != nil {
			return nil, err
		}
	}

	stored, err := ParseXMPPacket(existing)
	if err != nil {
		return nil, err
	}
	replaced, values := map[string]bool{}, map[string][]string{}
	for key, vals := range updates {
		// A property that already reads as the update keeps its form.
		if sameXMPValues(stored[key], vals) {
			continue
		}
		if len(vals) > 0 || opts.AllowClear {
			values[key] = vals
			if strings.HasPrefix(key, xmpLocationPrefix) {
				key = xmpLocationKey
			}
			replaced[key] = true
		}
	}
	var added []string
	for _, key := range xmpOrder {
		if !replaced[key] {
			continue
		}
		var old []xmpProp
		for _, prop := range packet.props {
			if prop.key == key {
				old = append(old, prop)
			}
		}
		element, err := xmpElement(key, old, values)
		if err != nil {
			return nil, err
		}
		if element != "" {
			added = append(added, element)
		}
	}

	patch := xmlPatch{data: existing}
	rest := packet.props // in document order
	for i, desc := range packet.descs {
		n := 0
		for n < len(rest) && rest[n].desc == i {
			n++
		}
		props := rest[:n]
		rest = rest[n:]
		attrs := map[int]bool{}
		for _, prop := range props {
			if prop.attr >= 0 && replaced[prop.key] {
				attrs[prop.attr] = true
			}
		}
		if len(attrs) > 0 {
			tag, err := dropXMLAttrs(existing[desc.start:desc.body], desc.attrs, attrs)
			if err != nil {
				return nil, err
			}
			patch.replace(desc.start, desc.body, tag)
		}
		for _, prop := range props {
			if prop.attr < 0 && replaced[prop.key] {
				patch.cut(prop.start, prop.end)
			}
		}
		if i == 0 {
			patch.insert(desc.start, desc.body, desc.closing, "\n      ", added)
		}
	}
	out := patch.bytes()
	if err := verifyXMP(existing, out, packet, replaced, values); err != nil {
		return nil, err
	}
	return out, nil
}

func sameXMPValues(stored, vals []string) bool {
	return len(vals) > 0 && slices.EqualFunc(stored, vals, func(a, b string) bool { return a == strings.TrimSpace(b) })
}

// otherLanguages returns the entries of a language alternative that an update
// leaves alone.
func otherLanguages(props []xmpProp) []xmpItem {
	var others []xmpItem
	for _, prop := range props {
		byDefault := prop.defaultItem()
		for i, item := range prop.items {
			if i != byDefault {
				others = append(others, item)
			}
		}
	}
	return others
}

// xmpElement renders the property that replaces old, or "" to remove it. It
// refuses a property it would lose part of.
func xmpElement(key string, old []xmpProp, updates map[string][]string) (string, error) {
	prefix, _, _ := strings.Cut(key, ":")
	var body strings.Builder
	item := func(open, text, end string) {
		body.WriteString(open)
		_ = xml.EscapeText(&body, []byte(text))
		body.WriteString(end)
	}
	vals := updates[key]
	if key != xmpLocationKey && key != "dc:title" && key != "dc:description" {
		for _, prop := range old {
			listed := key == "dc:subject" || key == "lr:hierarchicalSubject"
			if prop.complex || !listed && len(prop.items) > 1 || slices.ContainsFunc(prop.items, func(i xmpItem) bool { return i.lang != "" }) {
				return "", fmt.Errorf("%w: the xmp packet's %s holds more than its value", ErrMutationRefused, key)
			}
		}
	}
	switch key {
	case xmpLocationKey:
		values := map[string]string{}
		for _, prop := range old {
			if prop.complex || len(prop.items) > 1 || len(old) > 1 {
				return "", fmt.Errorf("%w: the xmp packet's %s holds more than one location or other fields", ErrMutationRefused, key)
			}
			for field, text := range prop.location {
				values[field] = strings.TrimSpace(text)
			}
		}
		for _, field := range xmpLocationFields {
			if vals, ok := updates[xmpLocationPrefix+field]; ok {
				delete(values, field)
				if len(vals) > 0 {
					values[field] = vals[0]
				}
			}
			if text := values[field]; text != "" {
				item("<iptcExt:"+field+">", text, "</iptcExt:"+field+">")
			}
		}
		if body.Len() == 0 {
			return "", nil
		}
		return xmpWrap(key, prefix, `<rdf:Bag><rdf:li rdf:parseType="Resource">`+body.String()+"</rdf:li></rdf:Bag>"), nil
	case "dc:title", "dc:description":
		for _, prop := range old {
			if prop.complex {
				return "", fmt.Errorf("%w: the xmp packet's %s holds more than text", ErrMutationRefused, key)
			}
		}
		others := otherLanguages(old)
		if len(vals) == 0 {
			if len(others) == 0 {
				return "", nil
			}
			// An empty default keeps the text in other languages and reads as none.
			vals = []string{""}
		}
		item(`<rdf:li xml:lang="x-default">`, vals[0], "</rdf:li>")
		for _, other := range others {
			body.WriteString(`<rdf:li xml:lang="`)
			_ = xml.EscapeText(&body, []byte(other.lang))
			item(`">`, other.text, "</rdf:li>")
		}
		return xmpWrap(key, prefix, "<rdf:Alt>"+body.String()+"</rdf:Alt>"), nil
	case "dc:subject", "lr:hierarchicalSubject":
		if len(vals) == 0 {
			return "", nil
		}
		for _, val := range vals {
			item("<rdf:li>", val, "</rdf:li>")
		}
		return xmpWrap(key, prefix, "<rdf:Bag>"+body.String()+"</rdf:Bag>"), nil
	default:
		if len(vals) == 0 {
			return "", nil
		}
		item("", vals[0], "")
		return xmpWrap(key, prefix, body.String()), nil
	}
}

// xmpWrap declares the prefixes on the element itself: the packet it goes into
// may bind them to anything, or not at all.
func xmpWrap(key, prefix, body string) string {
	rdf := ""
	if strings.HasPrefix(body, "<rdf:") {
		rdf = ` xmlns:rdf="` + rdfNamespace + `"`
	}
	return "<" + key + ` xmlns:` + prefix + `="` + xmpNamespaces[prefix] + `"` + rdf + ">" + body + "</" + key + ">"
}

// xmlPatch copies an XML document with elements cut and added, leaving every
// other byte alone. Edits must come in document order.
type xmlPatch struct {
	data []byte
	out  bytes.Buffer
	last int64
}

func (p *xmlPatch) replace(start, end int64, with []byte) {
	p.out.Write(p.data[p.last:start])
	p.out.Write(with)
	p.last = end
}

// beforeSpace is the offset where the white space in front of at starts.
func (p *xmlPatch) beforeSpace(at int64) int64 {
	return p.last + int64(len(bytes.TrimRight(p.data[p.last:at], " \t\r\n")))
}

// cut removes an element and the white space in front of it.
func (p *xmlPatch) cut(start, end int64) {
	p.replace(p.beforeSpace(start), end, nil)
}

// insert adds elements, each after sep, as the last children of the element
// whose start tag runs from start to body and whose end tag is at closing.
func (p *xmlPatch) insert(start, body, closing int64, sep string, elements []string) {
	if len(elements) == 0 {
		return
	}
	added := []byte(sep + strings.Join(elements, sep))
	if closing != body || !bytes.HasSuffix(p.data[:body], []byte("/>")) {
		at := p.beforeSpace(closing)
		p.replace(at, at, added)
		return
	}
	// A self-closing tag needs an end tag of its own.
	name := p.data[start+1 : body]
	if i := bytes.IndexAny(name, " \t\r\n/>"); i >= 0 {
		name = name[:i]
	}
	if p.last < body {
		p.replace(body, body, nil)
	}
	p.out.Truncate(p.out.Len() - len("/>"))
	p.out.WriteByte('>')
	p.out.Write(added)
	p.out.WriteString("\n</" + string(name) + ">")
}

func (p *xmlPatch) bytes() []byte {
	p.out.Write(p.data[p.last:])
	p.last = int64(len(p.data))
	return p.out.Bytes()
}

// xmlAttrSpans returns where the attributes of a start tag are, each with the
// space in front of it. The decoder read count of them.
func xmlAttrSpans(tag []byte, count int) ([][2]int, error) {
	const space = " \t\r\n"
	at := bytes.IndexAny(tag, space)
	var spans [][2]int
	for at >= 0 && at < len(tag) {
		name := len(tag) - len(bytes.TrimLeft(tag[at:], space))
		if name >= len(tag) || tag[name] == '/' || tag[name] == '>' {
			break
		}
		equals := bytes.IndexByte(tag[name:], '=')
		if equals < 0 {
			break
		}
		quote := len(tag) - len(bytes.TrimLeft(tag[name+equals+1:], space))
		if quote >= len(tag) {
			break
		}
		end := bytes.IndexByte(tag[quote+1:], tag[quote])
		if end < 0 {
			break
		}
		end += quote + 2
		spans = append(spans, [2]int{at, end})
		at = end
	}
	if len(spans) != count {
		return nil, fmt.Errorf("%w: unexpected xml attribute form", ErrMutationRefused)
	}
	return spans, nil
}

// dropXMLAttrs removes the attributes at the given positions from a start tag.
// attrs are the attributes the decoder read from it, in order.
func dropXMLAttrs(tag []byte, attrs []xml.Attr, drop map[int]bool) ([]byte, error) {
	if len(drop) == 0 {
		return tag, nil
	}
	spans, err := xmlAttrSpans(tag, len(attrs))
	if err != nil {
		return nil, err
	}
	var out []byte
	last := 0
	for i, span := range spans {
		if drop[i] {
			out = append(out, tag[last:span[0]]...)
			last = span[1]
		}
	}
	return append(out, tag[last:]...), nil
}
