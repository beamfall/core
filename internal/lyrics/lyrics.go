// Package lyrics reads the lyrics of a local audio file: an LRC or plain-text
// sidecar beside it, or lyric frames embedded in its ID3v2 tag. It parses the
// text into lines, timed when the source carries timestamps.
package lyrics

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxLines bounds how many lines one document returns.
const MaxLines = 2000

// maxOffsetMs bounds an LRC [offset:] tag; a larger shift is ignored.
const maxOffsetMs = 3_600_000

// Line is one lyric line. StartMs is set only for synced lyrics.
type Line struct {
	StartMs *int
	Text    string
}

// Document is a parsed lyric text. Synced documents have a StartMs on every
// line, in ascending order.
type Document struct {
	Synced bool
	Lines  []Line
}

// Empty reports whether the document has no text worth showing.
func (d Document) Empty() bool {
	for _, line := range d.Lines {
		if strings.TrimSpace(line.Text) != "" {
			return false
		}
	}
	return true
}

var (
	lrcStamp   = regexp.MustCompile(`^\[(\d{1,3}):(\d{1,2})(?:[.:](\d{1,3}))?\]`)
	lrcTag     = regexp.MustCompile(`^\[([A-Za-z#]+):([^\]]*)\]\s*$`)
	wordStamp  = regexp.MustCompile(`<\d{1,3}:\d{1,2}(?:[.:]\d{1,3})?>`)
	spaceTrail = regexp.MustCompile(`[ \t]+$`)
)

// Parse reads lyric text. Lines carrying LRC timestamps make the document
// synced: untimed lines are dropped and lines sort by start time. Otherwise the
// text is returned as plain lines, outer blank lines trimmed.
func Parse(text string) Document {
	text = strings.ToValidUTF8(strings.TrimPrefix(text, "\uFEFF"), string(utf8.RuneError))
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	raw := strings.Split(text, "\n")

	offset := 0
	var timed []Line
	var plain []string
	for _, line := range raw {
		trimmed := strings.TrimSpace(line)
		if m := lrcTag.FindStringSubmatch(trimmed); m != nil && !lrcStamp.MatchString(trimmed) {
			if strings.EqualFold(m[1], "offset") {
				if v, err := strconv.Atoi(strings.TrimSpace(m[2])); err == nil && v >= -maxOffsetMs && v <= maxOffsetMs {
					offset = v
				}
			}
			continue
		}
		var starts []int
		rest := trimmed
		malformed := false
		for {
			m := lrcStamp.FindStringSubmatch(rest)
			if m == nil {
				break
			}
			start, ok := stampMs(m[1], m[2], m[3])
			if !ok {
				malformed = true
				break
			}
			starts = append(starts, start)
			rest = rest[len(m[0]):]
		}
		if malformed {
			// A line whose stamp is out of range is neither timed nor shown.
			continue
		}
		if len(starts) == 0 {
			plain = append(plain, spaceTrail.ReplaceAllString(line, ""))
			continue
		}
		body := strings.TrimSpace(wordStamp.ReplaceAllString(rest, ""))
		for _, start := range starts {
			timed = append(timed, Line{StartMs: intPtr(start), Text: body})
		}
	}

	if len(timed) > 0 {
		for i := range timed {
			start := max(*timed[i].StartMs-offset, 0)
			timed[i].StartMs = &start
		}
		sort.SliceStable(timed, func(i, j int) bool { return *timed[i].StartMs < *timed[j].StartMs })
		return Document{Synced: true, Lines: capLines(timed)}
	}
	return plainDocument(plain)
}

// ParseLRC parses LRC-formatted lyrics, returning a synced Document when
// timestamps are present or a plain Document otherwise.
func ParseLRC(text string) Document {
	return Parse(text)
}

// ParsePlain reads plain lyric text without interpreting LRC timestamps or tags,
// trimming outer blank lines and bounding the result to MaxLines.
func ParsePlain(text string) Document {
	text = strings.ToValidUTF8(strings.TrimPrefix(text, "\uFEFF"), string(utf8.RuneError))
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	raw := strings.Split(text, "\n")
	lines := make([]string, len(raw))
	for i, line := range raw {
		lines[i] = spaceTrail.ReplaceAllString(line, "")
	}
	return plainDocument(lines)
}

func plainDocument(lines []string) Document {
	first, last := 0, len(lines)
	for first < last && strings.TrimSpace(lines[first]) == "" {
		first++
	}
	for last > first && strings.TrimSpace(lines[last-1]) == "" {
		last--
	}
	out := make([]Line, 0, last-first)
	for _, text := range lines[first:last] {
		out = append(out, Line{Text: strings.TrimSpace(text)})
	}
	return Document{Lines: capLines(out)}
}

// stampMs converts an LRC stamp to milliseconds. ok is false when the seconds
// field is 60 or more, which no valid stamp carries.
func stampMs(minutes, seconds, fraction string) (int, bool) {
	m, _ := strconv.Atoi(minutes)
	s, _ := strconv.Atoi(seconds)
	if s >= 60 {
		return 0, false
	}
	ms := 0
	if fraction != "" {
		f, _ := strconv.Atoi(fraction)
		switch len(fraction) {
		case 1:
			ms = f * 100
		case 2:
			ms = f * 10
		default:
			ms = f
		}
	}
	return (m*60+s)*1000 + ms, true
}

func capLines(lines []Line) []Line {
	if len(lines) > MaxLines {
		return lines[:MaxLines]
	}
	return lines
}

func intPtr(v int) *int { return &v }
