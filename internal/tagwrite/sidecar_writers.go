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
	"unicode/utf8"

	"github.com/beamfall/core/internal/ffmpeg"
)

// --- NFO (Kodi/Jellyfin/Stash XML, including multi-block NFO files) ---

// NFOField represents a single child element inside an NFO root block.
type NFOField struct {
	Name     string
	Attrs    []xml.Attr
	Value    string
	RawInner string // non-empty when the element contains nested child XML
}

// NFOBlock represents one top-level XML block in an .nfo file (e.g. <item>).
type NFOBlock struct {
	RootTag string
	Fields  []NFOField
}

// ReadNFO parses one or more top-level XML blocks from an .nfo file, supporting
// both single-root files and multi-block NFO files.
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
			if !hasNested {
				hasNested = true
				_ = xml.EscapeText(&rawInner, []byte(textBuf.String()))
			}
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

// NFOTags extracts flat key->[]value tags from NFO blocks, including
// attribute-qualified keys (e.g. uniqueid[code]) and nested child keys (e.g. actor/name).
func NFOTags(blocks []NFOBlock) map[string][]string {
	tags := make(map[string][]string)
	for _, b := range blocks {
		for _, f := range b.Fields {
			if f.RawInner == "" {
				if f.Name == "uniqueid" {
					if typ := nfoAttrValue(f.Attrs, "type"); typ != "" {
						tags["uniqueid["+typ+"]"] = append(tags["uniqueid["+typ+"]"], f.Value)
						continue
					}
				}
				tags[f.Name] = append(tags[f.Name], f.Value)
				continue
			}
			if f.Name == "actor" {
				if name := extractNFONestedChild(f.RawInner, "name"); name != "" {
					tags["actor/name"] = append(tags["actor/name"], name)
				}
			}
		}
	}
	return tags
}

func nfoAttrValue(attrs []xml.Attr, name string) string {
	for _, a := range attrs {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func extractNFONestedChild(rawInner, childName string) string {
	dec := xml.NewDecoder(strings.NewReader("<root>" + rawInner + "</root>"))
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == childName {
			var v string
			if dec.DecodeElement(&v, &se) == nil {
				return v
			}
			return ""
		}
	}
}

// WriteNFO updates the first block of an .nfo XML document, or writes a new one.
// The replaced fields move to the end of the block; every other byte stays.
func WriteNFO(existing []byte, defaultRoot string, updates map[string][]string, opts WriteOptions) ([]byte, error) {
	if defaultRoot == "" {
		defaultRoot = "item"
	}
	var blocks []NFOBlock
	if len(bytes.TrimSpace(existing)) > 0 {
		var err error
		blocks, err = ReadNFO(existing)
		if err != nil {
			return nil, err
		}
	}
	norm := make(map[string][]string, len(updates))
	for k, vals := range updates {
		if len(vals) > 0 || opts.AllowClear {
			norm[strings.TrimSpace(k)] = vals
		}
	}
	if len(blocks) == 0 {
		return SerializeNFO([]NFOBlock{{RootTag: defaultRoot, Fields: nfoFields(norm)}})
	}
	return patchNFO(existing, norm)
}

// patchNFO replaces the fields updates names in the first block of data.
func patchNFO(data []byte, updates map[string][]string) ([]byte, error) {
	var added []string
	for _, f := range nfoFields(updates) {
		var buf bytes.Buffer
		writeNFOField(&buf, f)
		added = append(added, buf.String())
	}
	patch := xmlPatch{data: data}
	dec := xml.NewDecoder(bytes.NewReader(data))
	root, body := int64(-1), int64(0)
	for {
		start := dec.InputOffset()
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("tagwrite: parse nfo: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if root < 0 {
				root, body = start, dec.InputOffset()
				continue
			}
			f, err := parseNFOField(dec, t)
			if err != nil {
				return nil, err
			}
			_, replaced := updates[nfoFieldKey(f)]
			if f.Name == "actor" && f.RawInner != "" && !replaced {
				_, replaced = updates["actor/name"]
			}
			if replaced {
				patch.cut(start, dec.InputOffset())
			}
		case xml.EndElement:
			patch.insert(root, body, start, "\n  ", added)
			return patch.bytes(), nil
		}
	}
}

// nfoFieldKey is the update key that replaces f.
func nfoFieldKey(f NFOField) string {
	if f.Name == "uniqueid" {
		if typ := nfoAttrValue(f.Attrs, "type"); typ != "" {
			return "uniqueid[" + typ + "]"
		}
	}
	return f.Name
}

// WriteMultiBlockNFO serializes multiple NFO blocks into a single deterministic
// Kodi/Jellyfin-compatible .nfo document.
func WriteMultiBlockNFO(blocks []NFOBlock) ([]byte, error) {
	return SerializeNFO(blocks)
}

// nfoFields renders updates as fields in a fixed order.
func nfoFields(norm map[string][]string) []NFOField {
	var fields []NFOField
	keys := make([]string, 0, len(norm))
	for k := range norm {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		switch {
		case strings.HasPrefix(k, "uniqueid[") && strings.HasSuffix(k, "]"):
			typ := strings.TrimSuffix(strings.TrimPrefix(k, "uniqueid["), "]")
			for _, v := range norm[k] {
				fields = append(fields, NFOField{
					Name:  "uniqueid",
					Attrs: []xml.Attr{{Name: xml.Name{Local: "type"}, Value: typ}},
					Value: v,
				})
			}
		case k == "actor/name":
			for _, v := range norm[k] {
				var esc bytes.Buffer
				_ = xml.EscapeText(&esc, []byte(v))
				fields = append(fields, NFOField{
					Name:     "actor",
					RawInner: "<name>" + esc.String() + "</name>",
				})
			}
		default:
			for _, v := range norm[k] {
				fields = append(fields, NFOField{Name: k, Value: v})
			}
		}
	}
	return fields
}

func writeNFOField(buf *bytes.Buffer, f NFOField) {
	buf.WriteByte('<')
	buf.WriteString(f.Name)
	for _, a := range f.Attrs {
		buf.WriteByte(' ')
		buf.WriteString(a.Name.Local)
		buf.WriteString(`="`)
		_ = xml.EscapeText(buf, []byte(a.Value))
		buf.WriteByte('"')
	}
	buf.WriteByte('>')
	if f.RawInner != "" {
		buf.WriteString(f.RawInner)
	} else {
		_ = xml.EscapeText(buf, []byte(f.Value))
	}
	buf.WriteString("</")
	buf.WriteString(f.Name)
	buf.WriteByte('>')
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
			buf.WriteString("  ")
			writeNFOField(&buf, f)
			buf.WriteByte('\n')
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
	if err := json.Unmarshal(ffmpeg.DecodeLegacyJSON(data), &doc); err != nil {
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
		if !utf8.Valid(existing) {
			// The whole document is encoded again, so every string must survive it.
			if existing = ffmpeg.DecodeLegacyJSON(existing); bytes.ContainsRune(existing, utf8.RuneError) {
				return nil, fmt.Errorf("%w: the json sidecar holds text in an unknown encoding", ErrMutationRefused)
			}
		}
		dec := json.NewDecoder(bytes.NewReader(existing))
		dec.UseNumber()
		if err := dec.Decode(&doc); err != nil {
			return nil, fmt.Errorf("tagwrite: parse json sidecar: %w", err)
		}
		if doc == nil || !json.Valid(existing) {
			return nil, errors.New("tagwrite: expected a JSON object")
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
					if name == "abridged" {
						tags["meta[abridged]"] = append(tags["meta[abridged]"], content)
					} else {
						tags[name] = append(tags[name], content)
					}
				}
				continue
			}
			var role, scheme string
			for _, a := range t.Attr {
				switch a.Name.Local {
				case "role":
					role = a.Value
				case "scheme":
					scheme = a.Value
				}
			}
			var val string
			if err := dec.DecodeElement(&val, &t); err != nil {
				return nil, fmt.Errorf("tagwrite: decode opf element <%s>: %w", t.Name.Local, err)
			}
			key := "dc:" + t.Name.Local
			if t.Name.Local == "creator" && role != "" {
				key = "dc:creator[" + role + "]"
			} else if t.Name.Local == "identifier" && scheme != "" {
				key = "dc:identifier[" + scheme + "]"
			}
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
	if len(bytes.TrimSpace(existing)) != 0 {
		return patchOPF(existing, updates, opts)
	}
	var buf bytes.Buffer
	buf.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	buf.WriteString(`<package version="2.0" xmlns="http://www.idpf.org/2007/opf">` + "\n")
	buf.WriteString("  <metadata>\n")
	buf.Write(opfFields(updates))
	buf.WriteString("  </metadata>\n</package>\n")
	return buf.Bytes(), nil
}

func opfFields(merged map[string][]string) []byte {
	const dcNS = ` xmlns:dc="http://purl.org/dc/elements/1.1/"`
	const opfNS = ` xmlns:opf="http://www.idpf.org/2007/opf"`
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var buf bytes.Buffer
	for _, k := range keys {
		vals := merged[k]
		switch {
		case strings.HasPrefix(k, "dc:creator[") && strings.HasSuffix(k, "]"):
			role := strings.TrimSuffix(strings.TrimPrefix(k, "dc:creator["), "]")
			for _, v := range vals {
				buf.WriteString(`    <dc:creator` + dcNS + opfNS + ` opf:role="`)
				_ = xml.EscapeText(&buf, []byte(role))
				buf.WriteString(`">`)
				_ = xml.EscapeText(&buf, []byte(v))
				buf.WriteString("</dc:creator>\n")
			}
		case strings.HasPrefix(k, "dc:identifier[") && strings.HasSuffix(k, "]"):
			scheme := strings.TrimSuffix(strings.TrimPrefix(k, "dc:identifier["), "]")
			for _, v := range vals {
				buf.WriteString(`    <dc:identifier` + dcNS + opfNS + ` opf:scheme="`)
				_ = xml.EscapeText(&buf, []byte(scheme))
				buf.WriteString(`">`)
				_ = xml.EscapeText(&buf, []byte(v))
				buf.WriteString("</dc:identifier>\n")
			}
		case strings.HasPrefix(k, "dc:"):
			elem := k[3:]
			for _, v := range vals {
				buf.WriteString("    <dc:")
				buf.WriteString(elem)
				buf.WriteString(dcNS)
				buf.WriteByte('>')
				_ = xml.EscapeText(&buf, []byte(v))
				buf.WriteString("</dc:")
				buf.WriteString(elem)
				buf.WriteString(">\n")
			}
		case k == "meta[abridged]":
			for _, v := range vals {
				buf.WriteString(`    <meta name="abridged" content="`)
				_ = xml.EscapeText(&buf, []byte(v))
				buf.WriteString(`"/>` + "\n")
			}
		default:
			for _, v := range vals {
				buf.WriteString(`    <meta name="`)
				_ = xml.EscapeText(&buf, []byte(k))
				buf.WriteString(`" content="`)
				_ = xml.EscapeText(&buf, []byte(v))
				buf.WriteString(`"/>` + "\n")
			}
		}
	}
	return buf.Bytes()
}

// patchOPF retains the package, manifest and unrelated metadata byte-for-byte.
// Only direct metadata children selected by the plugin may be replaced.
func patchOPF(data []byte, updates map[string][]string, opts WriteOptions) ([]byte, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var out bytes.Buffer
	var last int64
	inMetadata := false
	for {
		start := dec.InputOffset()
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil, errors.New("tagwrite: missing OPF metadata")
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if !inMetadata {
				inMetadata = t.Name.Local == "metadata"
				continue
			}
			key := "dc:" + t.Name.Local
			for _, a := range t.Attr {
				switch {
				case t.Name.Local == "meta" && a.Name.Local == "name":
					key = a.Value
					if key == "abridged" {
						key = "meta[abridged]"
					}
				case t.Name.Local == "creator" && a.Name.Local == "role", t.Name.Local == "identifier" && a.Name.Local == "scheme":
					key += "[" + a.Value + "]"
				}
			}
			if err := dec.Skip(); err != nil {
				return nil, err
			}
			if vals, ok := updates[key]; ok && (len(vals) > 0 || opts.AllowClear) {
				out.Write(data[last:start])
				last = dec.InputOffset()
			}
		case xml.EndElement:
			if !inMetadata || t.Name.Local != "metadata" {
				continue
			}
			if !bytes.HasPrefix(data[start:], []byte("</")) {
				return nil, errors.New("tagwrite: self-closing OPF metadata")
			}
			out.Write(data[last:start])
			out.Write(opfFields(updates))
			out.Write(data[start:])
			return out.Bytes(), nil
		}
	}
}
