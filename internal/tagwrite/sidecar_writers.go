package tagwrite

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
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
	// commented reports a comment or instruction, which the fields above leave out.
	commented bool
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
	hasNested, commented := false, false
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
		case xml.Comment, xml.ProcInst:
			commented = true
		}
	}
	f := NFOField{
		Name:      start.Name.Local,
		Attrs:     start.Attr,
		commented: commented,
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
	blank := len(bytes.TrimSpace(existing)) == 0
	if !blank {
		blocks, err := ReadNFO(existing)
		if err != nil {
			return nil, err
		}
		if len(blocks) == 0 {
			return nil, fmt.Errorf("%w: the nfo file holds text but no XML", ErrMutationRefused)
		}
	}
	norm := make(map[string][]string, len(updates))
	for k, vals := range updates {
		if len(vals) > 0 || opts.AllowClear {
			norm[strings.TrimSpace(k)] = vals
		}
	}
	if blank {
		return SerializeNFO([]NFOBlock{{RootTag: defaultRoot, Fields: nfoFields(norm)}})
	}
	out, err := patchNFO(existing, norm)
	if err != nil {
		return nil, err
	}
	if !sameXML(existing, out, nfoUpdated(norm)) || !keepsXMLValues(existing, out, norm, nfoValues) {
		return nil, errChanged("other fields of the nfo file")
	}
	return out, nil
}

// xmlValue is an element that holds one value of an update key.
type xmlValue struct {
	key, text  string
	start, end int64
	raw        []byte
	attrs      []xml.Attr
	// open is the length of the start tag. It is 0 when the element holds more
	// than its value, so that no new value can take its place.
	open int
	// content is the attribute that holds the value, or -1 when the text does.
	content int
	// extras says what a new element for another value would lose, or "".
	extras string
	// fixed says why the element cannot even be removed, or "".
	fixed string
}

// newXMLValue reads the element f, which starts at start in data. named are the
// attributes that are part of its key.
func newXMLValue(data []byte, start, body, end int64, key string, t xml.StartElement, f NFOField, named ...string) xmlValue {
	v := xmlValue{key: key, text: f.Value, start: start, end: end, raw: data[start:end], attrs: t.Attr, open: int(body - start), content: -1}
	for _, a := range v.ownAttrs() {
		if !slices.Contains(named, a.Name.Local) {
			v.extras = fmt.Sprintf("the attribute %q", a.Name.Local)
			break
		}
	}
	if f.commented {
		v.open, v.extras = 0, "a comment"
	}
	return v
}

// ownAttrs returns the attributes that describe the entry and not its value. A
// file-as is the sort form of one name, so it goes with that name.
func (v xmlValue) ownAttrs() []xml.Attr {
	var own []xml.Attr
	for i, a := range v.attrs {
		if i != v.content && a.Name.Space != "xmlns" && a.Name.Local != "xmlns" && a.Name.Local != "file-as" {
			own = append(own, a)
		}
	}
	return own
}

// withValue returns the element with val in place of its value.
func (v xmlValue) withValue(val string) (string, error) {
	var text bytes.Buffer
	_ = xml.EscapeText(&text, []byte(val))
	tag := v.raw[:v.open]
	if v.content >= 0 {
		spans, err := xmlAttrSpans(tag, len(v.attrs))
		if err != nil {
			return "", err
		}
		at := spans[v.content]
		value := at[0] + bytes.IndexByte(tag[at[0]:at[1]], '=') + 1
		return string(tag[:value]) + `"` + text.String() + `"` + string(v.raw[at[1]:]), nil
	}
	drop := map[int]bool{}
	for i, a := range v.attrs {
		if a.Name.Local == "file-as" {
			drop[i] = true
		}
	}
	tag, err := dropXMLAttrs(tag, v.attrs, drop)
	if err != nil {
		return "", err
	}
	if open, closed := bytes.CutSuffix(tag, []byte("/>")); closed && v.open == len(v.raw) {
		name, _, _ := strings.Cut(strings.TrimSpace(string(open[1:])), " ")
		return string(bytes.TrimRight(open, " \t\r\n")) + ">" + text.String() + "</" + strings.Fields(name)[0] + ">", nil
	}
	return string(tag) + text.String() + string(v.raw[bytes.LastIndex(v.raw, []byte("</")):]), nil
}

// sameValues reports whether the elements already hold vals.
func sameValues(old []xmlValue, vals []string) bool {
	return slices.EqualFunc(old, vals, func(v xmlValue, val string) bool {
		return strings.TrimSpace(v.text) == strings.TrimSpace(val)
	})
}

// xmlPairs tells what becomes of the old elements of a key.
type xmlPairs struct {
	// same and edited are, for each new value, the element that holds it
	// already and the one whose value it replaces, or -1.
	same, edited []int
	// removed have no new value in their place. unsure stand where other values
	// come, and nothing tells which of them, if any, is theirs.
	removed, unsure []int
}

// pairXMLValues finds the elements that hold vals already. What lies between
// two of those belongs together: one old element and one new value there are
// one entry that changes.
func pairXMLValues(old []xmlValue, vals []string) xmlPairs {
	byText := map[string][]int{}
	for i, v := range old {
		text := strings.TrimSpace(v.text)
		byText[text] = append(byText[text], i)
	}
	pairs := xmlPairs{same: make([]int, len(vals)), edited: make([]int, len(vals))}
	used, wanted, ordered, last := make([]bool, len(old)), map[string]bool{}, true, -1
	for i, val := range vals {
		text := strings.TrimSpace(val)
		wanted[text] = true
		pairs.same[i], pairs.edited[i] = -1, -1
		if same := byText[text]; len(same) > 0 {
			pairs.same[i], byText[text] = same[0], same[1:]
			used[same[0]], ordered, last = true, ordered && same[0] > last, same[0]
		}
	}
	// place counts the paired elements in front of an old one or a new value.
	gone, added := map[int][]int{}, map[int][]int{}
	place := 0
	for i, v := range old {
		if used[i] {
			place++
		} else if !wanted[strings.TrimSpace(v.text)] {
			gone[place] = append(gone[place], i)
		}
	}
	places := place
	place = 0
	for i, from := range pairs.same {
		if from >= 0 {
			place++
		} else {
			added[place] = append(added[place], i)
		}
	}
	for place := range places + 1 {
		here, values := gone[place], added[place]
		switch {
		case ordered && len(here) == 1 && len(values) == 1:
			pairs.edited[values[0]] = here[0]
		case ordered && len(values) == 0 || len(added) == 0:
			pairs.removed = append(pairs.removed, here...)
		default:
			pairs.unsure = append(pairs.unsure, here...)
		}
	}
	return pairs
}

// replaceXMLValues returns the elements that hold vals. An element whose value
// stays is used as it is, and one whose value changes keeps all that it holds
// besides. It refuses when that would be lost, or could belong to another value.
func replaceXMLValues(key string, old []xmlValue, vals []string, render func(string) string) ([]string, error) {
	wanted, byText := map[string]int{}, map[string][]xmlValue{}
	for _, val := range vals {
		wanted[strings.TrimSpace(val)]++
	}
	for _, v := range old {
		text := strings.TrimSpace(v.text)
		byText[text] = append(byText[text], v)
	}
	for text, same := range byText {
		if n := wanted[text]; n > 0 && n < len(same) && slices.ContainsFunc(same, func(v xmlValue) bool { return !bytes.Equal(v.raw, same[0].raw) }) {
			return nil, fmt.Errorf("%w: several entries of %q are named the same", ErrMutationRefused, key)
		}
	}
	pairs := pairXMLValues(old, vals)
	unsure := pairs.unsure
	out := make([]string, len(vals))
	for i, val := range vals {
		switch same, edited := pairs.same[i], pairs.edited[i]; {
		case same >= 0:
			out[i] = string(old[same].raw)
		case edited >= 0 && old[edited].open > 0:
			element, err := old[edited].withValue(val)
			if err != nil {
				return nil, err
			}
			out[i] = element
		default:
			if edited >= 0 {
				unsure = append(unsure, edited)
			}
			out[i] = render(val)
		}
	}
	for _, i := range slices.Concat(pairs.removed, unsure) {
		if v := old[i]; v.fixed != "" {
			return nil, fmt.Errorf("%w: the %q entry has %s", ErrMutationRefused, key, v.fixed)
		}
	}
	for _, i := range unsure {
		if v := old[i]; v.extras != "" {
			return nil, fmt.Errorf("%w: a %q entry has %s, and it is not certain that this belongs to the new value", ErrMutationRefused, key, v.extras)
		}
	}
	return out, nil
}

// xmlLayout is where the elements of an update are in a document, and the
// element that holds them.
type xmlLayout struct {
	values              []xmlValue
	root, body, closing int64
}

func (l xmlLayout) of(key string) []xmlValue {
	var values []xmlValue
	for _, v := range l.values {
		if v.key == key {
			values = append(values, v)
		}
	}
	return values
}

// replace writes updates over the elements of data that hold them. Keys whose
// values do not change keep their elements where they are.
func (l xmlLayout) replace(data []byte, updates map[string][]string, sep string, render func(key, val string) string) ([]byte, error) {
	var added []string
	kept := map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(updates)) {
		old, vals := l.of(key), updates[key]
		if sameValues(old, vals) {
			kept[key] = true
			continue
		}
		elements, err := replaceXMLValues(key, old, vals, func(val string) string { return render(key, val) })
		if err != nil {
			return nil, err
		}
		added = append(added, elements...)
	}
	patch := xmlPatch{data: data}
	for _, v := range l.values {
		if !kept[v.key] {
			patch.cut(v.start, v.end)
		}
	}
	patch.insert(l.root, l.body, l.closing, sep, added)
	return patch.bytes(), nil
}

// keepsXMLValues reports whether out holds the updated values, in elements that
// kept what the ones of data held besides.
func keepsXMLValues(data, out []byte, updates map[string][]string, read func([]byte, map[string][]string) (xmlLayout, error)) bool {
	was, err := read(data, updates)
	is, newErr := read(out, updates)
	if err != nil || newErr != nil {
		return false
	}
	for key, vals := range updates {
		old, now := was.of(key), is.of(key)
		if !sameValues(now, vals) {
			return false
		}
		pairs := pairXMLValues(old, vals)
		for i, v := range now {
			if same := pairs.same[i]; same >= 0 && !bytes.Equal(old[same].raw, v.raw) {
				return false
			}
			if edited := pairs.edited[i]; edited >= 0 && !slices.Equal(old[edited].ownAttrs(), v.ownAttrs()) && old[edited].extras != "" {
				return false
			}
		}
		if slices.ContainsFunc(pairs.unsure, func(i int) bool { return old[i].extras != "" }) {
			return false
		}
	}
	return true
}

// patchNFO replaces the fields updates names in the first block of data.
func patchNFO(data []byte, updates map[string][]string) ([]byte, error) {
	layout, err := nfoValues(data, updates)
	if err != nil {
		return nil, err
	}
	return layout.replace(data, updates, "\n  ", func(key, val string) string {
		var buf bytes.Buffer
		for _, f := range nfoFields(map[string][]string{key: {val}}) {
			writeNFOField(&buf, f)
		}
		return buf.String()
	})
}

// nfoValues finds the fields updates names in the first block of data.
func nfoValues(data []byte, updates map[string][]string) (xmlLayout, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	layout := xmlLayout{root: -1, closing: -1}
	for layout.closing < 0 {
		start := dec.InputOffset()
		tok, err := dec.Token()
		if err != nil {
			return layout, fmt.Errorf("tagwrite: parse nfo: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			body := dec.InputOffset()
			if layout.root < 0 {
				layout.root, layout.body = start, body
				continue
			}
			f, err := parseNFOField(dec, t)
			if err != nil {
				return layout, err
			}
			key, named := nfoFieldKey(f), ""
			if key != f.Name {
				named = "type"
			}
			value := newXMLValue(data, start, body, dec.InputOffset(), key, t, f, named)
			if _, byName := updates["actor/name"]; f.RawInner != "" && f.Name == "actor" && byName {
				value.key, value.text, value.open = "actor/name", extractNFONestedChild(f.RawInner, "name"), 0
				if strings.TrimSpace(f.RawInner) != nfoFields(map[string][]string{value.key: {value.text}})[0].RawInner {
					value.extras = "fields of its own"
				}
			} else if f.RawInner != "" {
				value.open, value.fixed = 0, "fields of its own"
			}
			if _, replaced := updates[value.key]; replaced {
				layout.values = append(layout.values, value)
			}
		case xml.EndElement:
			layout.closing = start
		}
	}
	return layout, nil
}

// nfoUpdated drops the fields that updates names from an nfo file.
func nfoUpdated(updates map[string][]string) xmlFilter {
	return func(block int, path []string, t xml.StartElement) (xml.StartElement, bool) {
		if block != 0 || len(path) != 1 {
			return t, true
		}
		_, replaced := updates[nfoFieldKey(NFOField{Name: t.Name.Local, Attrs: t.Attr})]
		if _, byName := updates["actor/name"]; byName && t.Name.Local == "actor" {
			replaced = true
		}
		return t, !replaced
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
	text := strings.TrimPrefix(string(data), "\ufeff")
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if k, v, ok := parseLRCHeaderLine(line); ok {
			tags[k] = []string{v}
		}
	}
	return tags
}

// WriteLRC updates [ti:], [ar:], [al:] (and other standard LRC header tags) while
// preserving all timestamped lyric lines and formatting verbatim.
func WriteLRC(existing []byte, updates map[string][]string, opts WriteOptions) ([]byte, error) {
	const mark = "\ufeff"
	text := string(existing)
	if strings.Contains(strings.ReplaceAll(text, "\r\n", ""), "\r") || strings.Contains(text, "\x00") {
		return nil, fmt.Errorf("%w: the lyrics file has lines or text in an unknown form", ErrMutationRefused)
	}
	eol := "\n"
	if strings.Contains(text, "\r\n") {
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
		if strings.ContainsAny(vals[0], "\r\n") {
			return nil, fmt.Errorf("%w: lyrics field %q has more than one line", ErrMutationRefused, lk)
		}
		if !utf8.Valid(existing) && !isASCII(vals[0]) {
			return nil, fmt.Errorf("%w: the lyrics file is in an unknown encoding", ErrMutationRefused)
		}
		norm[lk] = vals[0]
	}
	stored := map[string]string{}
	for line := range strings.Lines(strings.TrimPrefix(text, mark)) {
		k, old, ok := parseLRCHeaderLine(line)
		val, updated := norm[k]
		if !ok || !updated && !clearKeys[k] {
			continue
		}
		before, repeated := stored[k]
		if repeated && before != old || strings.Contains(old, "][") {
			return nil, fmt.Errorf("%w: the lyrics file holds several values of %q", ErrMutationRefused, k)
		}
		stored[k] = old
		if vals := updates[k]; len(vals) > 1 && strings.TrimSpace(old) != strings.TrimSpace(val) && slices.ContainsFunc(vals[1:], func(v string) bool { return strings.Contains(old, v) }) {
			return nil, fmt.Errorf("%w: the lyrics field %q holds several values, and only one can be written", ErrMutationRefused, k)
		}
	}

	text, hasMark := strings.CutPrefix(text, mark)
	lines := strings.SplitAfter(text, "\n") // each with its own ending
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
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
				if strings.TrimSpace(stored[k]) != strings.TrimSpace(newVal) {
					line = line[:strings.IndexByte(line, ':')+1] + newVal + "]" + line[len(strings.TrimRight(line, "\r\n")):]
				}
				outLines = append(outLines, line)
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
			newHeaders = append(newHeaders, "["+k+":"+norm[k]+"]"+eol)
		}
		insertAt := lastHeaderIdx + 1
		if insertAt > 0 && !strings.HasSuffix(outLines[insertAt-1], "\n") {
			outLines[insertAt-1] += eol
		}
		result := make([]string, 0, len(outLines)+len(newHeaders))
		result = append(result, outLines[:insertAt]...)
		result = append(result, newHeaders...)
		result = append(result, outLines[insertAt:]...)
		outLines = result
	}

	out := strings.Join(outLines, "")
	if hasMark {
		out = mark + out
	}
	if !slices.Equal(otherLRCLines(string(existing), norm, clearKeys), otherLRCLines(out, norm, clearKeys)) {
		return nil, errChanged("other lines of the lyrics file")
	}
	return []byte(out), nil
}

// otherLRCLines returns the lines that an update of the header leaves alone.
func otherLRCLines(text string, set map[string]string, cleared map[string]bool) []string {
	var out []string
	for line := range strings.Lines(strings.TrimPrefix(text, "\ufeff")) {
		line = strings.TrimRight(line, "\r\n")
		if k, _, ok := parseLRCHeaderLine(line); ok {
			if _, updated := set[k]; updated || cleared[k] {
				continue
			}
		}
		out = append(out, line)
	}
	return out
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
	if len(bytes.TrimSpace(existing)) == 0 {
		existing = []byte("{}\n")
	}
	if !utf8.Valid(existing) {
		// The text is stored in UTF-8 from here on, so every string must survive it.
		if existing = ffmpeg.DecodeLegacyJSON(existing); bytes.ContainsRune(existing, utf8.RuneError) {
			return nil, fmt.Errorf("%w: the json sidecar holds text in an unknown encoding", ErrMutationRefused)
		}
	}
	members, open, err := jsonMembers(existing)
	if err != nil {
		return nil, err
	}

	stored := map[string]jsonShape{}
	for _, m := range members {
		stored[m.key] = shapeOfJSON(existing[m.value:m.end])
	}
	if entries := stored[jsonSeries].texts; numbersSeries(isABS, entries, updates) {
		_, ownMember := stored[jsonSeriesNumber]
		if updates, _, err = numberedSeriesUpdates(entries, ownMember, updates); err != nil {
			return nil, err
		}
	}
	replaced, added := map[string]bool{}, map[string][]byte{}
	for k, vals := range updates {
		old := stored[k]
		if len(vals) > 0 && slices.Equal(old.texts, vals) {
			continue // The field keeps its form.
		}
		if old.structured && (len(vals) > 0 || opts.AllowClear) {
			return nil, fmt.Errorf("%w: the json field %q holds more than text", ErrMutationRefused, k)
		}
		if len(vals) == 0 {
			if opts.AllowClear {
				replaced[k] = true
			}
			continue
		}
		var value any = vals[0] // Dates and all other strings stay as they are.
		if isABS && (k == "explicit" || k == "abridged") {
			v := strings.ToLower(strings.TrimSpace(vals[0]))
			value = v == "true" || v == "1"
		} else if jsonArrayFields[k] || len(vals) > 1 || old.list {
			value = vals
		} else if old.literal && json.Valid([]byte(vals[0])) && !strings.ContainsAny(vals[0][:1], `"[{n`) {
			value = json.RawMessage(vals[0])
		}
		if added[k], err = encodeJSON(value); err != nil {
			return nil, err
		}
		replaced[k] = true
	}
	seen := map[string]bool{}
	for _, m := range members {
		if replaced[m.key] && seen[m.key] {
			return nil, fmt.Errorf("%w: the json sidecar holds %q more than once", ErrMutationRefused, m.key)
		}
		seen[m.key] = true
	}

	// Members keep their bytes and the space around them. A removed member
	// takes the comma beside it along.
	var out bytes.Buffer
	last, sep, wrote := 0, "\n  ", false
	if len(members) > 0 {
		sep = string(existing[open:members[0].start])
	}
	out.Write(existing[:open])
	last = open
	for _, m := range members {
		value, updated := added[m.key]
		if replaced[m.key] && !updated {
			last = m.end
			continue
		}
		if wrote {
			out.WriteByte(',')
		}
		gap := existing[last:m.start]
		if last != open {
			gap = gap[bytes.IndexByte(gap, ',')+1:]
		}
		if !wrote {
			gap = []byte(sep)
		}
		out.Write(gap)
		if updated {
			out.Write(existing[m.start:m.value])
			out.Write(value)
			delete(added, m.key)
		} else {
			out.Write(existing[m.start:m.end])
		}
		last, wrote = m.end, true
	}
	for _, k := range slices.Sorted(maps.Keys(added)) {
		key, err := encodeJSON(k)
		if err != nil {
			return nil, err
		}
		if wrote {
			out.WriteByte(',')
		}
		out.WriteString(sep)
		out.Write(key)
		out.WriteString(": ")
		out.Write(added[k])
		wrote = true
	}
	tail := existing[last:]
	if len(members) == 0 && wrote {
		tail = append([]byte("\n"), bytes.TrimLeft(tail, " \t\r\n")...)
	}
	out.Write(tail)

	newMembers, _, err := jsonMembers(out.Bytes())
	other := func(m jsonMember) bool { return replaced[m.key] }
	if err != nil || !slices.EqualFunc(slices.DeleteFunc(members, other), slices.DeleteFunc(newMembers, other), func(a, b jsonMember) bool {
		return bytes.Equal(existing[a.start:a.end], out.Bytes()[b.start:b.end])
	}) {
		return nil, errChanged("other fields of the json sidecar")
	}
	return out.Bytes(), nil
}

// jsonShape is what a write must know of the value it replaces.
type jsonShape struct {
	texts []string
	// list is an array, literal a number or a boolean, and structured a value
	// that no list of texts can stand for.
	list, literal, structured bool
}

func shapeOfJSON(value []byte) jsonShape {
	var list []json.RawMessage
	switch value[0] {
	case '"':
		var text string
		_ = json.Unmarshal(value, &text) // jsonMembers has checked the syntax.
		return jsonShape{texts: []string{text}}
	case '[':
		_ = json.Unmarshal(value, &list)
		shape := jsonShape{list: true}
		for _, item := range list {
			if item[0] != '"' {
				return jsonShape{structured: true}
			}
			shape.texts = append(shape.texts, shapeOfJSON(item).texts...)
		}
		return shape
	case '{':
		return jsonShape{structured: true}
	case 'n':
		return jsonShape{}
	}
	return jsonShape{texts: []string{string(value)}, literal: true}
}

func encodeJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("  ", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, fmt.Errorf("tagwrite: encode json sidecar: %w", err)
	}
	return bytes.TrimSpace(buf.Bytes()), nil
}

// jsonMember is a member of an object, by where its key and value are.
type jsonMember struct {
	key               string
	start, value, end int
}

// jsonMembers returns the members of a JSON object, and where its text starts.
func jsonMembers(data []byte) (members []jsonMember, open int, err error) {
	if !json.Valid(data) {
		return nil, 0, errors.New("tagwrite: parse json sidecar: invalid JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, 0, errors.New("tagwrite: expected a JSON object")
	}
	open = int(dec.InputOffset())
	at := open
	for dec.More() {
		m := jsonMember{start: at + bytes.IndexByte(data[at:], '"')}
		tok, err := dec.Token()
		if err != nil {
			return nil, 0, fmt.Errorf("tagwrite: parse json sidecar: %w", err)
		}
		m.key, _ = tok.(string)
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, 0, fmt.Errorf("tagwrite: parse json sidecar: %w", err)
		}
		at = int(dec.InputOffset())
		m.value, m.end = at-len(value), at
		members = append(members, m)
	}
	return members, open, nil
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
	norm := make(map[string][]string, len(updates))
	for k, vals := range updates {
		if len(vals) > 0 || opts.AllowClear {
			norm[k] = vals
		}
	}
	layout, err := opfValues(data, norm)
	if err != nil {
		return nil, err
	}
	out, err := layout.replace(data, norm, "\n    ", func(key, val string) string {
		return strings.TrimSpace(string(opfFields(map[string][]string{key: {val}})))
	})
	if err != nil {
		return nil, err
	}
	if !sameXML(data, out, opfUpdated(norm)) || !keepsXMLValues(data, out, norm, opfValues) {
		return nil, errChanged("other metadata of the opf file")
	}
	return out, nil
}

// opfValues finds the children of the metadata element that updates names.
func opfValues(data []byte, updates map[string][]string) (xmlLayout, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	layout := xmlLayout{}
	used, err := usedXMLIDs(data)
	if err != nil {
		return layout, err
	}
	for {
		start := dec.InputOffset()
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return layout, errors.New("tagwrite: missing OPF metadata")
		}
		if err != nil {
			return layout, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			body := dec.InputOffset()
			if layout.body == 0 {
				if t.Name.Local == "metadata" {
					layout.root, layout.body = start, body
				}
				continue
			}
			if name := strings.ToLower(t.Name.Local); name == "dc-metadata" || name == "x-metadata" || name != t.Name.Local && strings.HasPrefix(opfKey(t), "dc:") {
				return layout, fmt.Errorf("%w: the opf file keeps its metadata in the old form, below <%s>", ErrMutationRefused, t.Name.Local)
			}
			f, err := parseNFOField(dec, t)
			if err != nil {
				return layout, err
			}
			key := opfKey(t)
			if _, replaced := updates[key]; !replaced {
				continue
			}
			value := opfValue(data, start, body, dec.InputOffset(), key, t, f)
			if id := nfoAttrValue(t.Attr, "id"); used[id] && value.fixed == "" {
				value.fixed = "an id that the rest of the file uses"
			}
			layout.values = append(layout.values, value)
		case xml.EndElement:
			if layout.body == 0 || t.Name.Local != "metadata" {
				continue
			}
			if !bytes.HasPrefix(data[start:], []byte("</")) {
				return layout, errors.New("tagwrite: self-closing OPF metadata")
			}
			layout.closing = start
			return layout, nil
		}
	}
}

func opfValue(data []byte, start, body, end int64, key string, t xml.StartElement, f NFOField) xmlValue {
	var value xmlValue
	if t.Name.Local == "meta" {
		value = newXMLValue(data, start, body, end, key, t, f, "name", "content")
		value.text = nfoAttrValue(t.Attr, "content")
		value.content = slices.IndexFunc(t.Attr, func(a xml.Attr) bool { return a.Name.Local == "content" })
		if value.content < 0 {
			value.open = 0
		}
		if value.extras == "" && (strings.TrimSpace(f.Value) != "" || !bytes.HasPrefix(value.raw, []byte("<meta"))) {
			value.extras = "a form of its own"
		}
	} else {
		named := ""
		if strings.HasPrefix(key, "dc:creator[") {
			named = "role"
		} else if strings.HasPrefix(key, "dc:identifier[") {
			named = "scheme"
		}
		value = newXMLValue(data, start, body, end, key, t, f, named)
	}
	if f.RawInner != "" {
		value.open, value.fixed = 0, "elements of its own"
	}
	return value
}

// usedXMLIDs returns the ids of elements that other elements refer to.
func usedXMLIDs(data []byte) (map[string]bool, error) {
	used := map[string]bool{}
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return used, nil
		}
		if err != nil {
			return nil, fmt.Errorf("tagwrite: parse opf: %w", err)
		}
		t, _ := tok.(xml.StartElement)
		for _, a := range t.Attr {
			if id, refers := strings.CutPrefix(a.Value, "#"); refers || a.Name.Local == "unique-identifier" {
				used[id] = true
			}
		}
	}
}

// opfKey is the update key that replaces a child of the metadata element.
func opfKey(t xml.StartElement) string {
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
	return key
}

// opfUpdated drops the elements that updates names from an opf file.
func opfUpdated(updates map[string][]string) xmlFilter {
	return func(_ int, path []string, t xml.StartElement) (xml.StartElement, bool) {
		if len(path) == 0 || path[len(path)-1] != "metadata" {
			return t, true
		}
		_, replaced := updates[opfKey(t)]
		return t, !replaced
	}
}
