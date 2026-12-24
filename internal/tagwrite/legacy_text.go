package tagwrite

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/beamfall/core/internal/ffmpeg"
)

// decodeLegacyTags returns raw tags as text, by the rule that scans follow
// (CORE-5044), and the original bytes of the values that were not UTF-8. The
// parsers keep such bytes, so a rewrite leaves the other fields as they are.
func decodeLegacyTags(raw map[string][]string) (tags map[string][]string, original map[string][][]byte) {
	if raw == nil {
		return nil, nil
	}
	tags = make(map[string][]string, len(raw))
	for rawKey, vals := range raw {
		key := legacyText(rawKey)
		tags[key] = vals
		if !slices.ContainsFunc(vals, func(v string) bool { return !utf8.ValidString(v) }) {
			continue
		}
		tags[key] = make([]string, len(vals))
		if original == nil {
			original = map[string][][]byte{}
		}
		original[key] = make([][]byte, len(vals))
		for i, v := range vals {
			tags[key][i] = legacyText(v)
			original[key][i] = []byte(v)
		}
	}
	return tags, original
}

func legacyText(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return string(ffmpeg.DecodeLegacyText([]byte(s)))
}

// DamagedText reports whether vals hold a character that was lost before, or
// bytes that are not text. Neither may replace what a file holds.
func DamagedText(vals []string) bool {
	return slices.ContainsFunc(vals, func(v string) bool {
		return strings.ContainsRune(v, utf8.RuneError)
	})
}

// RestoreTags returns the tags to write back, in their original bytes where the
// file did not hold UTF-8.
func (p *PriorTagSnapshot) RestoreTags() map[string][]string {
	out := cloneTagMap(p.Tags)
	for key, vals := range p.Original {
		out[key] = make([]string, len(vals))
		for i, v := range vals {
			out[key][i] = string(v)
		}
	}
	return out
}
