// Package chapters reads chapter lists for a timed Media item: a fetched
// chapters document (JSON with a chapters array) and chapter timestamps
// written at line starts in an item's description.
package chapters

import (
	"encoding/json"
	"html"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// MaxChapters bounds how many chapters one source yields.
const MaxChapters = 500

// maxTitleRunes bounds one chapter title.
const maxTitleRunes = 200

// Chapter is one titled chapter. EndSeconds is nil when the source gives no
// end, or an end not after the start.
type Chapter struct {
	Title        string
	StartSeconds float64
	EndSeconds   *float64
}

type document struct {
	Chapters []struct {
		StartTime json.RawMessage `json:"startTime"`
		EndTime   json.RawMessage `json:"endTime"`
		Title     string          `json:"title"`
		TOC       *bool           `json:"toc"`
	} `json:"chapters"`
}

// ParseDocument reads a JSON chapters document. Chapters without a title or
// a valid start, and chapters with toc set to false, are skipped. The result
// is ordered by start, with one chapter per start time.
func ParseDocument(body []byte) []Chapter {
	var doc document
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil
	}
	var out []Chapter
	for _, entry := range doc.Chapters {
		if entry.TOC != nil && !*entry.TOC {
			continue
		}
		start, ok := seconds(entry.StartTime)
		title := cleanTitle(entry.Title)
		if !ok || title == "" {
			continue
		}
		chapter := Chapter{Title: title, StartSeconds: start}
		if end, ok := seconds(entry.EndTime); ok && end > start {
			chapter.EndSeconds = &end
		}
		out = append(out, chapter)
	}
	return normalize(out)
}

var (
	noteStamp = regexp.MustCompile(`^[\s(\[]*(\d{1,2}:\d{1,2}:\d{2}|\d{1,3}:\d{2})[)\]]?\s*(?:[-–—:|.]\s*)?(\S.*)$`)
	breakTag  = regexp.MustCompile(`(?i)<\s*(?:br|/p|/div|/li|p|li)\b[^>]*>`)
	anyTag    = regexp.MustCompile(`<[^>]*>`)
)

// ParseNotes reads chapter timestamps written at line starts in an item
// description ("00:00 Intro", "(1:02:03) - Topic"). HTML descriptions are
// read line by line through their block and break tags. It returns nothing
// unless at least two timestamps appear in strictly ascending order, so a
// description that mentions a single time is not mistaken for a chapter
// list.
func ParseNotes(description string) []Chapter {
	text := breakTag.ReplaceAllString(description, "\n")
	text = html.UnescapeString(anyTag.ReplaceAllString(text, ""))
	var out []Chapter
	last := -1.0
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r", "\n"), "\n") {
		m := noteStamp.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		start, ok := clock(m[1])
		title := cleanTitle(m[2])
		if !ok || title == "" {
			continue
		}
		if start <= last {
			return nil
		}
		last = start
		out = append(out, Chapter{Title: title, StartSeconds: start})
	}
	if len(out) < 2 {
		return nil
	}
	return normalize(out)
}

func normalize(in []Chapter) []Chapter {
	sort.SliceStable(in, func(i, j int) bool { return in[i].StartSeconds < in[j].StartSeconds })
	out := make([]Chapter, 0, len(in))
	for _, chapter := range in {
		if len(out) > 0 && out[len(out)-1].StartSeconds == chapter.StartSeconds {
			continue
		}
		out = append(out, chapter)
	}
	if len(out) > MaxChapters {
		out = out[:MaxChapters]
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func seconds(raw json.RawMessage) (float64, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.Trim(string(raw), `" `), 64)
	if err != nil || v < 0 || math.IsInf(v, 0) || math.IsNaN(v) {
		return 0, false
	}
	return v, true
}

// clock parses [h:]m:ss into seconds; minutes and seconds past the first field
// must be under 60. Without an hour field the minutes count on past 99.
func clock(stamp string) (float64, bool) {
	parts := strings.Split(stamp, ":")
	total := 0
	for i, part := range parts {
		v, err := strconv.Atoi(part)
		if err != nil || v < 0 || (i > 0 && v >= 60) {
			return 0, false
		}
		total = total*60 + v
	}
	return float64(total), true
}

func cleanTitle(title string) string {
	title = strings.Join(strings.Fields(title), " ")
	if runes := []rune(title); len(runes) > maxTitleRunes {
		title = strings.TrimSpace(string(runes[:maxTitleRunes]))
	}
	return title
}
