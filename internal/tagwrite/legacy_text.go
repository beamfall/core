package tagwrite

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/beamfall/core/internal/ffmpeg"
)

// decodeLegacyTags returns raw tags as text, by the rule that scans follow
// (CORE-5044).
func decodeLegacyTags(raw map[string][]string) map[string][]string {
	if raw == nil {
		return nil
	}
	tags := make(map[string][]string, len(raw))
	for key, vals := range raw {
		tags[legacyText(key)] = legacyTexts(vals)
	}
	return tags
}

func legacyTexts(vals []string) []string {
	out := make([]string, len(vals))
	for i, v := range vals {
		out[i] = legacyText(v)
	}
	return out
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
