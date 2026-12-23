package tagwrite

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

// --- NFO (Kodi/Jellyfin/Stash XML, including multi-episode <episodedetails>) ---

// NFOField represents a single child element inside an NFO root block.
type NFOField struct {
	Name     string
	Attrs    []xml.Attr
	Value    string
	RawInner string // non-empty when the element contains nested child XML
}

// NFOBlock represents one top-level XML block in an .nfo file (e.g. <movie> or <episodedetails>).
type NFOBlock struct {
	RootTag string
	Fields  []NFOField
}

// ReadNFO parses one or more top-level XML blocks from an .nfo file, supporting
// both single-root files (<movie>, <tvshow>, <album>, <artist>) and multi-episode
// files with multiple <episodedetails> blocks.
func ReadNFO(data []byte) ([]NFOBlock, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var blocks []NFOBlock
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("tagwrite: parse nfo: %w", err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		block, err := parseNFOBlock(dec, se)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, block)
	}
	return blocks, nil
}

func parseNFOBlock(dec *xml.Decoder, root xml.StartElement) (NFOBlock, error) {
	block := NFOBlock{RootTag: root.Name.Local}
	for {
		tok, err := dec.Token()
		if err != nil {
			return NFOBlock{}, fmt.Errorf("tagwrite: parse nfo <%s>: %w", root.Name.Local, err)
		}
		switch t := tok.(type) {
		case xml.EndElement:
			if t.Name.Local == root.Name.Local {
				return block, nil
			}
		case xml.StartElement:
			field, err := parseNFOField(dec, t)
			if err != nil {
				return NFOBlock{}, err
			}
			block.Fields = append(block.Fields, field)
		}
	}
}

func parseNFOField(dec *xml.Decoder, start xml.StartElement) (NFOField, error) {
	var rawInner bytes.Buffer
	var textBuf strings.Builder
	hasNested := false
	depth := 1
	for depth > 0 {
		tok, err := dec.Token()
		if err != nil {
			return NFOField{}, fmt.Errorf("tagwrite: parse nfo field <%s>: %w", start.Name.Local, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			hasNested = true
			depth++
			rawInner.WriteByte('<')
			rawInner.WriteString(t.Name.Local)
			for _, a := range t.Attr {
				rawInner.WriteByte(' ')
				rawInner.WriteString(a.Name.Local)
				rawInner.WriteString(`="`)
				_ = xml.EscapeText(&rawInner, []byte(a.Value))
				rawInner.WriteByte('"')
			}
			rawInner.WriteByte('>')
		case xml.EndElement:
			depth--
			if depth > 0 {
				rawInner.WriteString("</")
				rawInner.WriteString(t.Name.Local)
				rawInner.WriteByte('>')
			}
		case xml.CharData:
			if hasNested {
				_ = xml.EscapeText(&rawInner, t)
			} else {
				textBuf.Write(t)
			}
		}
	}
	f := NFOField{
		Name:  start.Name.Local,
		Attrs: start.Attr,
	}
	if hasNested {
		f.RawInner = rawInner.String()
	} else {
		f.Value = textBuf.String()
	}
	return f, nil
}

// NFOTags extracts flat key->[]value tags from the first NFO block (or merged across blocks).
func NFOTags(blocks []NFOBlock) map[string][]string {
	tags := make(map[string][]string)
	for _, b := range blocks {
		for _, f := range b.Fields {
			if f.RawInner == "" {
				tags[f.Name] = append(tags[f.Name], f.Value)
			}
		}
	}
	return tags
}

// WriteNFO updates a single-root (or first-block) .nfo XML document deterministically,
// preserving unrecognized and nested XML elements.
func WriteNFO(existing []byte, defaultRoot string, updates map[string][]string, opts WriteOptions) ([]byte, error) {
	if defaultRoot == "" {
		defaultRoot = "movie"
	}
	var blocks []NFOBlock
	if len(bytes.TrimSpace(existing)) > 0 {
		var err error
		blocks, err = ReadNFO(existing)
		if err != nil {
			return nil, err
		}
	}
	if len(blocks) == 0 {
		blocks = []NFOBlock{{RootTag: defaultRoot}}
	}
	blocks[0] = applyNFOUpdates(blocks[0], updates, opts)
	return SerializeNFO(blocks)
}

// WriteMultiEpisodeNFO serializes multiple <episodedetails> (or other) NFO blocks
// into a single deterministic Kodi/Jellyfin-compatible .nfo document.
func WriteMultiEpisodeNFO(blocks []NFOBlock) ([]byte, error) {
	return SerializeNFO(blocks)
}

func applyNFOUpdates(block NFOBlock, updates map[string][]string, opts WriteOptions) NFOBlock {
	norm := make(map[string][]string, len(updates))
	for k, vals := range updates {
		if len(vals) == 0 && !opts.AllowClear {
			continue
		}
		norm[strings.TrimSpace(k)] = vals
	}

	var kept []NFOField
	for _, f := range block.Fields {
		if _, replaced := norm[f.Name]; replaced {
			continue
		}
		kept = append(kept, f)
	}
	keys := make([]string, 0, len(norm))
	for k := range norm {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range norm[k] {
			kept = append(kept, NFOField{Name: k, Value: v})
		}
	}
	block.Fields = kept
	return block
}

// SerializeNFO renders NFO blocks with deterministic indentation.
func SerializeNFO(blocks []NFOBlock) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n")
	for _, b := range blocks {
		if b.RootTag == "" {
			return nil, errors.New("tagwrite: empty NFO root tag")
		}
		buf.WriteByte('<')
		buf.WriteString(b.RootTag)
		buf.WriteString(">\n")
		for _, f := range b.Fields {
			buf.WriteString("  <")
			buf.WriteString(f.Name)
			for _, a := range f.Attrs {
				buf.WriteByte(' ')
				buf.WriteString(a.Name.Local)
				buf.WriteString(`="`)
				_ = xml.EscapeText(&buf, []byte(a.Value))
				buf.WriteByte('"')
			}
			buf.WriteByte('>')
			if f.RawInner != "" {
				buf.WriteString(f.RawInner)
			} else {
				_ = xml.EscapeText(&buf, []byte(f.Value))
			}
			buf.WriteString("</")
			buf.WriteString(f.Name)
			buf.WriteString(">\n")
		}
		buf.WriteString("</")
		buf.WriteString(b.RootTag)
		buf.WriteString(">\n")
	}
	return buf.Bytes(), nil
}

// --- LRC (Synchronized Lyrics Sidecar) ---

var lrcHeaderKeys = map[string]bool{
	"ti": true, "ar": true, "al": true, "au": true,
	"by": true, "length": true, "offset": true, "re": true, "ve": true,
}

func isLRCTimestampLine(line string) bool {
	s := strings.TrimSpace(line)
	if len(s) < 4 || s[0] != '[' {
		return false
	}
	return s[1] >= '0' && s[1] <= '9'
}

func parseLRCHeaderLine(line string) (key, val string, ok bool) {
	s := strings.TrimSpace(line)
	if len(s) < 4 || s[0] != '[' || s[len(s)-1] != ']' || isLRCTimestampLine(s) {
		return "", "", false
	}
	inner := s[1 : len(s)-1]
	colon := strings.IndexByte(inner, ':')
	if colon <= 0 {
		return "", "", false
	}
	k := strings.ToLower(strings.TrimSpace(inner[:colon]))
	if !lrcHeaderKeys[k] {
		return "", "", false
	}
	return k, inner[colon+1:], true
}

// ReadLRC reads header tags ([ti:], [ar:], [al:], etc.) from an .lrc file.
func ReadLRC(data []byte) map[string][]string {
	tags := make(map[string][]string)
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if k, v, ok := parseLRCHeaderLine(line); ok {
			tags[k] = []string{v}
		}
	}
	return tags
}

// WriteLRC updates [ti:], [ar:], [al:] (and other standard LRC header tags) while
// preserving all timestamped lyric lines and formatting verbatim.
func WriteLRC(existing []byte, updates map[string][]string, opts WriteOptions) ([]byte, error) {
	eol := "\n"
	if bytes.Contains(existing, []byte("\r\n")) {
		eol = "\r\n"
	}
	norm := make(map[string]string)
	clearKeys := make(map[string]bool)
	for k, vals := range updates {
		lk := strings.ToLower(strings.TrimSpace(k))
		if !lrcHeaderKeys[lk] {
			continue
		}
		if len(vals) == 0 {
			if opts.AllowClear {
				clearKeys[lk] = true
			}
			continue
		}
		norm[lk] = vals[0]
	}

	raw := strings.ReplaceAll(string(existing), "\r\n", "\n")
	var lines []string
	if raw != "" {
		lines = strings.Split(raw, "\n")
	}

	written := make(map[string]bool)
	lastHeaderIdx := -1
	var outLines []string
	for _, line := range lines {
		if k, _, ok := parseLRCHeaderLine(line); ok {
			if clearKeys[k] {
				continue
			}
			if newVal, has := norm[k]; has {
				outLines = append(outLines, "["+k+":"+newVal+"]")
				written[k] = true
			} else {
				outLines = append(outLines, line)
			}
			lastHeaderIdx = len(outLines) - 1
			continue
		}
		outLines = append(outLines, line)
	}

	// Insert any new headers that weren't already present in deterministic order.
	var missing []string
	for k := range norm {
		if !written[k] {
			missing = append(missing, k)
		}
	}
	// Prefer canonical order ti, ar, al first, then alphabetical.
	orderWeight := map[string]int{"ti": 1, "ar": 2, "al": 3}
	sort.Slice(missing, func(i, j int) bool {
		wi, wj := orderWeight[missing[i]], orderWeight[missing[j]]
		if wi != wj {
			if wi == 0 {
				return false
			}
			if wj == 0 {
				return true
			}
			return wi < wj
		}
		return missing[i] < missing[j]
	})

	if len(missing) > 0 {
		newHeaders := make([]string, 0, len(missing))
		for _, k := range missing {
			newHeaders = append(newHeaders, "["+k+":"+norm[k]+"]")
		}
		insertAt := lastHeaderIdx + 1
		result := make([]string, 0, len(outLines)+len(newHeaders))
		result = append(result, outLines[:insertAt]...)
		result = append(result, newHeaders...)
		result = append(result, outLines[insertAt:]...)
		outLines = result
	}

	out := strings.Join(outLines, eol)
	if len(outLines) > 0 && !strings.HasSuffix(out, eol) {
		out += eol
	}
	return []byte(out), nil
}

// --- JSON (Archive <stem>.json & Audiobookshelf metadata.json) ---

var jsonArrayFields = map[string]bool{
	"authors":   true,
	"narrators": true,
	"series":    true,
	"genres":    true,
	"tags":      true,
	"creators":  true,
	"subjects":  true,
}

// ReadJSONSidecar reads top-level string and []string fields from a JSON sidecar.
func ReadJSONSidecar(data []byte) (map[string][]string, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return map[string][]string{}, nil
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("tagwrite: parse json sidecar: %w", err)
	}
	tags := make(map[string][]string)
	for k, v := range doc {
		switch tv := v.(type) {
		case string:
			tags[k] = []string{tv}
		case []any:
			var vals []string
			for _, elem := range tv {
				if s, ok := elem.(string); ok {
					vals = append(vals, s)
				}
			}
			if len(vals) > 0 {
				tags[k] = vals
			}
		case bool:
			if tv {
				tags[k] = []string{"true"}
			} else {
				tags[k] = []string{"false"}
			}
		}
	}
	return tags, nil
}

// WriteJSONSidecar merges updates into an existing Archive (<stem>.json) or
// Audiobookshelf (metadata.json) JSON object deterministically.
// Date-only strings (e.g. "2024-05-19") are preserved verbatim without fabricating
// a timestamp suffix such as "T12:00:00Z".
func WriteJSONSidecar(existing []byte, updates map[string][]string, isABS bool, opts WriteOptions) ([]byte, error) {
	doc := make(map[string]any)
	if len(bytes.TrimSpace(existing)) > 0 {
		if err := json.Unmarshal(existing, &doc); err != nil {
			return nil, fmt.Errorf("tagwrite: parse json sidecar: %w", err)
		}
	}

	for k, vals := range updates {
		if len(vals) == 0 {
			if opts.AllowClear {
				delete(doc, k)
			}
			continue
		}
		if isABS && (k == "explicit" || k == "abridged") {
			v := strings.ToLower(strings.TrimSpace(vals[0]))
			doc[k] = (v == "true" || v == "1")
			continue
		}
		if jsonArrayFields[k] || len(vals) > 1 {
			doc[k] = append([]string(nil), vals...)
		} else {
			// Preserve date-only YYYY-MM-DD and all other strings verbatim.
			doc[k] = vals[0]
		}
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, fmt.Errorf("tagwrite: encode json sidecar: %w", err)
	}
	return buf.Bytes(), nil
}

// --- OPF (Calibre / Audiobookshelf OPF Metadata) ---

// ReadOPF reads Dublin Core metadata elements and calibre <meta> tags from an .opf file.
func ReadOPF(data []byte) (map[string][]string, error) {
	tags := make(map[string][]string)
	if len(bytes.TrimSpace(data)) == 0 {
		return tags, nil
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	inMeta := false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("tagwrite: parse opf: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "metadata" {
				inMeta = true
				continue
			}
			if !inMeta {
				continue
			}
			if t.Name.Local == "meta" {
				var name, content string
				for _, a := range t.Attr {
					switch a.Name.Local {
					case "name":
						name = a.Value
					case "content":
						content = a.Value
					}
				}
				if name != "" {
					tags[name] = append(tags[name], content)
				}
				continue
			}
			var val string
			if err := dec.DecodeElement(&val, &t); err != nil {
				return nil, fmt.Errorf("tagwrite: decode opf element <%s>: %w", t.Name.Local, err)
			}
			key := "dc:" + t.Name.Local
			tags[key] = append(tags[key], val)
		case xml.EndElement:
			if t.Name.Local == "metadata" {
				inMeta = false
			}
		}
	}
	return tags, nil
}

// WriteOPF writes a deterministic Calibre/ABS OPF XML metadata file, merging
// updates onto any existing OPF metadata.
func WriteOPF(existing []byte, updates map[string][]string, opts WriteOptions) ([]byte, error) {
	merged, err := ReadOPF(existing)
	if err != nil {
		return nil, err
	}
	for k, vals := range updates {
		if len(vals) == 0 {
			if opts.AllowClear {
				delete(merged, k)
			}
			continue
		}
		merged[k] = append([]string(nil), vals...)
	}

	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var buf bytes.Buffer
	buf.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	buf.WriteString(`<package version="2.0" xmlns="http://www.idpf.org/2007/opf">` + "\n")
	buf.WriteString(`  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">` + "\n")
	for _, k := range keys {
		vals := merged[k]
		if strings.HasPrefix(k, "dc:") {
			elem := k[3:]
			for _, v := range vals {
				buf.WriteString("    <dc:")
				buf.WriteString(elem)
				buf.WriteByte('>')
				_ = xml.EscapeText(&buf, []byte(v))
				buf.WriteString("</dc:")
				buf.WriteString(elem)
				buf.WriteString(">\n")
			}
		} else {
			for _, v := range vals {
				buf.WriteString(`    <meta name="`)
				_ = xml.EscapeText(&buf, []byte(k))
				buf.WriteString(`" content="`)
				_ = xml.EscapeText(&buf, []byte(v))
				buf.WriteString(`"/>` + "\n")
			}
		}
	}
	buf.WriteString("  </metadata>\n</package>\n")
	return buf.Bytes(), nil
}

// --- XMP Sidecar & Embedded Packet (MWG-Compliant RDF/XML) ---

// ParseXMPPacket parses MWG-compliant XMP RDF/XML into a tag map supporting
// dc:description, dc:title, dc:subject, lr:hierarchicalSubject, xmp:Rating,
// and iptcExt:LocationCreated subfields.
func ParseXMPPacket(data []byte) (map[string][]string, error) {
	tags := make(map[string][]string)
	if len(bytes.TrimSpace(data)) == 0 {
		return tags, nil
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	var stack []string
	var inLocationCreated bool
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("tagwrite: parse xmp: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := t.Name.Local
			for _, a := range t.Attr {
				switch a.Name.Local {
				case "Rating":
					tags["xmp:Rating"] = []string{a.Value}
				case "CountryName", "ProvinceState", "City", "Sublocation":
					if inLocationCreated || local == "LocationCreated" || local == "li" {
						tags["iptcExt:LocationCreated."+a.Name.Local] = []string{a.Value}
					}
				}
			}
			if local == "LocationCreated" {
				inLocationCreated = true
			}
			stack = append(stack, local)
		case xml.EndElement:
			if t.Name.Local == "LocationCreated" {
				inLocationCreated = false
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			text := strings.TrimSpace(string(t))
			if text == "" || len(stack) == 0 {
				continue
			}
			cur := stack[len(stack)-1]
			switch {
			case cur == "Rating":
				tags["xmp:Rating"] = []string{text}
			case inLocationCreated && (cur == "CountryName" || cur == "ProvinceState" || cur == "City" || cur == "Sublocation"):
				tags["iptcExt:LocationCreated."+cur] = []string{text}
			case cur == "li":
				parent := ancestorXMPField(stack)
				switch parent {
				case "description":
					tags["dc:description"] = []string{text}
				case "title":
					tags["dc:title"] = []string{text}
				case "subject":
					tags["dc:subject"] = append(tags["dc:subject"], text)
				case "hierarchicalSubject":
					tags["lr:hierarchicalSubject"] = append(tags["lr:hierarchicalSubject"], text)
				}
			}
		}
	}
	return tags, nil
}

func ancestorXMPField(stack []string) string {
	for i := len(stack) - 2; i >= 0; i-- {
		switch stack[i] {
		case "description", "title", "subject", "hierarchicalSubject":
			return stack[i]
		}
	}
	return ""
}

// BuildXMPPacket constructs a deterministic MWG-compliant XMP RDF/XML packet,
// merging updates onto any existing XMP packet.
func BuildXMPPacket(existing []byte, updates map[string][]string, opts WriteOptions) ([]byte, error) {
	merged, err := ParseXMPPacket(existing)
	if err != nil {
		return nil, err
	}
	for k, vals := range updates {
		if len(vals) == 0 {
			if opts.AllowClear {
				delete(merged, k)
			}
			continue
		}
		merged[k] = append([]string(nil), vals...)
	}

	var buf bytes.Buffer
	buf.WriteString(`<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?>` + "\n")
	buf.WriteString(`<x:xmpmeta xmlns:x="adobe:ns:meta/">` + "\n")
	buf.WriteString(`  <rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">` + "\n")
	buf.WriteString(`    <rdf:Description rdf:about=""`)
	buf.WriteString(` xmlns:dc="http://purl.org/dc/elements/1.1/"`)
	buf.WriteString(` xmlns:xmp="http://ns.adobe.com/xap/1.0/"`)
	buf.WriteString(` xmlns:lr="http://ns.adobe.com/lightroom/1.0/"`)
	buf.WriteString(` xmlns:iptcExt="http://iptc.org/std/Iptc4xmpExt/2008-02-29/"`)
	if rating := merged["xmp:Rating"]; len(rating) > 0 {
		buf.WriteString(` xmp:Rating="`)
		_ = xml.EscapeText(&buf, []byte(rating[0]))
		buf.WriteByte('"')
	}
	buf.WriteString(">\n")

	if title := merged["dc:title"]; len(title) > 0 {
		writeXMPAlt(&buf, "dc:title", title[0])
	}
	if desc := merged["dc:description"]; len(desc) > 0 {
		writeXMPAlt(&buf, "dc:description", desc[0])
	}
	if subj := merged["dc:subject"]; len(subj) > 0 {
		writeXMPBag(&buf, "dc:subject", subj)
	}
	if hsubj := merged["lr:hierarchicalSubject"]; len(hsubj) > 0 {
		writeXMPBag(&buf, "lr:hierarchicalSubject", hsubj)
	}

	locFields := []string{"CountryName", "ProvinceState", "City", "Sublocation"}
	hasLoc := false
	for _, lf := range locFields {
		if len(merged["iptcExt:LocationCreated."+lf]) > 0 {
			hasLoc = true
			break
		}
	}
	if hasLoc {
		buf.WriteString("      <iptcExt:LocationCreated>\n        <rdf:Bag>\n          <rdf:li rdf:parseType=\"Resource\">\n")
		for _, lf := range locFields {
			if vals := merged["iptcExt:LocationCreated."+lf]; len(vals) > 0 {
				buf.WriteString("            <iptcExt:")
				buf.WriteString(lf)
				buf.WriteByte('>')
				_ = xml.EscapeText(&buf, []byte(vals[0]))
				buf.WriteString("</iptcExt:")
				buf.WriteString(lf)
				buf.WriteString(">\n")
			}
		}
		buf.WriteString("          </rdf:li>\n        </rdf:Bag>\n      </iptcExt:LocationCreated>\n")
	}

	buf.WriteString("    </rdf:Description>\n")
	buf.WriteString("  </rdf:RDF>\n")
	buf.WriteString("</x:xmpmeta>\n")
	buf.WriteString(`<?xpacket end="w"?>` + "\n")
	return buf.Bytes(), nil
}

func writeXMPAlt(buf *bytes.Buffer, elem, val string) {
	buf.WriteString("      <")
	buf.WriteString(elem)
	buf.WriteString(">\n        <rdf:Alt>\n          <rdf:li xml:lang=\"x-default\">")
	_ = xml.EscapeText(buf, []byte(val))
	buf.WriteString("</rdf:li>\n        </rdf:Alt>\n      </")
	buf.WriteString(elem)
	buf.WriteString(">\n")
}

func writeXMPBag(buf *bytes.Buffer, elem string, vals []string) {
	buf.WriteString("      <")
	buf.WriteString(elem)
	buf.WriteString(">\n        <rdf:Bag>\n")
	for _, v := range vals {
		buf.WriteString("          <rdf:li>")
		_ = xml.EscapeText(buf, []byte(v))
		buf.WriteString("</rdf:li>\n")
	}
	buf.WriteString("        </rdf:Bag>\n      </")
	buf.WriteString(elem)
	buf.WriteString(">\n")
}
