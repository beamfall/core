package ffmpeg

import (
	"encoding/json"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// probeJSONFormat is the ffprobe output format for every probe that reads tag
// or chapter text. By default ffprobe replaces bytes that are not UTF-8 with
// U+FFFD, which loses the accented characters of legacy tags (ID3v1 declares no
// encoding). Decode the output with unmarshalProbe, which repairs those bytes.
const probeJSONFormat = "json=string_validation=ignore"

// unmarshalProbe decodes ffprobe JSON written with probeJSONFormat, reading
// each string that is not valid UTF-8 as Windows-1252.
func unmarshalProbe(data []byte, v any) error {
	return json.Unmarshal(decodeLegacyStrings(data), v)
}

// decodeLegacyStrings rewrites the JSON strings in data that are not valid
// UTF-8. Each string is judged on its own, because one file can mix encodings
// between its tags.
func decodeLegacyStrings(data []byte) []byte {
	if utf8.Valid(data) {
		return data
	}
	out := make([]byte, 0, len(data)+len(data)/8)
	for i := 0; i < len(data); {
		if data[i] != '"' {
			out = append(out, data[i])
			i++
			continue
		}
		end := i + 1
		for end < len(data) && data[end] != '"' {
			if data[end] == '\\' {
				end++
			}
			end++
		}
		end = min(end, len(data))
		out = append(out, '"')
		out = append(out, decodeLegacyText(data[i+1:end])...)
		if end < len(data) {
			out = append(out, '"')
		}
		i = end + 1
	}
	return out
}

// decodeLegacyText returns text as UTF-8. Valid UTF-8 is unchanged. UTF-8 cut
// inside its last character, as a fixed-width ID3v1 field cuts it, loses only
// that partial character. Anything else is read as Windows-1252.
func decodeLegacyText(text []byte) []byte {
	if utf8.Valid(text) {
		return text
	}
	if whole := trimPartialRune(text); utf8.Valid(whole) && hasNonASCII(whole) {
		return whole
	}
	decoded := make([]byte, 0, len(text)+len(text)/2)
	for _, b := range text {
		r := charmap.Windows1252.DecodeByte(b)
		if r >= 0x80 && r < 0xA0 {
			r = utf8.RuneError // one of the five bytes Windows-1252 leaves undefined
		}
		decoded = utf8.AppendRune(decoded, r)
	}
	return decoded
}

// trimPartialRune drops an incomplete UTF-8 sequence from the end of text.
func trimPartialRune(text []byte) []byte {
	for i := len(text) - 1; i >= 0 && i >= len(text)-utf8.UTFMax; i-- {
		if utf8.RuneStart(text[i]) {
			if !utf8.FullRune(text[i:]) {
				return text[:i]
			}
			break
		}
	}
	return text
}

func hasNonASCII(text []byte) bool {
	for _, b := range text {
		if b >= utf8.RuneSelf {
			return true
		}
	}
	return false
}
