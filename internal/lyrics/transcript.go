package lyrics

import (
	"encoding/json"
	"html"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxTranscriptLines bounds how many lines one transcript returns. Transcripts
// run far longer than song lyrics, so they get their own cap.
const MaxTranscriptLines = 20000

// maxMergedLineRunes is the length at which consecutive JSON segments of one
// speaker stop merging into a single line.
const maxMergedLineRunes = 160

var (
	cueTiming = regexp.MustCompile(`^\s*((?:\d+:)?\d{1,2}:\d{1,2}(?:[.,]\d{1,3})?)\s*-->\s*((?:\d+:)?\d{1,2}:\d{1,2}(?:[.,]\d{1,3})?)`)
	markupTag = regexp.MustCompile(`<[^>]*>`)
	vttVoice  = regexp.MustCompile(`^<v(?:\.[^ >]*)?\s+([^>]+)>`)
	blockTag  = regexp.MustCompile(`(?i)<\s*(?:br|/p|/div|/li|/h[1-6])\s*/?\s*>`)
	cueIndex  = regexp.MustCompile(`^\d+$`)
)

// ParseTranscript reads a transcript document. mediaType is the declared
// type (text/vtt, application/x-subrip, application/json, text/html,
// text/plain); when it is empty or unknown the body is sniffed. SRT, WebVTT
// and JSON segments give a synced document; HTML and plain text give plain
// lines.
func ParseTranscript(body []byte, mediaType string) Document {
	text := strings.ToValidUTF8(strings.TrimPrefix(string(body), "\uFEFF"), string(utf8.RuneError))
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	switch transcriptFormat(text, mediaType) {
	case "json":
		return parseJSONTranscript(text)
	case "cues":
		return parseCues(text)
	case "html":
		return plainTranscript(htmlText(text))
	default:
		return plainTranscript(text)
	}
}

// PlainText joins a document's lines into searchable text without timing.
func PlainText(doc Document) string {
	var b strings.Builder
	for _, line := range doc.Lines {
		text := strings.TrimSpace(line.Text)
		if text == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(text)
	}
	return b.String()
}

func transcriptFormat(text, mediaType string) string {
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if i := strings.IndexByte(mediaType, ';'); i >= 0 {
		mediaType = strings.TrimSpace(mediaType[:i])
	}
	switch {
	case strings.HasSuffix(mediaType, "json"):
		return "json"
	case mediaType == "text/vtt", strings.Contains(mediaType, "subrip"), strings.HasSuffix(mediaType, "/srt"):
		return "cues"
	case mediaType == "text/html", mediaType == "application/xhtml+xml":
		return "html"
	}
	trimmed := strings.TrimSpace(text)
	switch {
	case strings.HasPrefix(trimmed, "{"):
		return "json"
	case strings.HasPrefix(trimmed, "WEBVTT"):
		return "cues"
	case strings.HasPrefix(trimmed, "<"):
		return "html"
	}
	for i, line := range strings.SplitN(trimmed, "\n", 4) {
		if i < 3 && cueTiming.MatchString(line) {
			return "cues"
		}
	}
	return "plain"
}

// parseCues reads SRT and WebVTT alike: every block with a timing line becomes
// one line at the cue start, with markup stripped and a WebVTT voice span
// kept as a "Speaker: " prefix.
func parseCues(text string) Document {
	var lines []Line
	blocks := strings.Split(text, "\n\n")
	for _, block := range blocks {
		rows := strings.Split(strings.Trim(block, "\n"), "\n")
		timing := -1
		for i, row := range rows {
			if cueTiming.MatchString(row) {
				timing = i
				break
			}
			if i > 0 && !cueIndex.MatchString(strings.TrimSpace(rows[0])) {
				break
			}
		}
		if timing < 0 {
			continue
		}
		start, ok := clockMs(cueTiming.FindStringSubmatch(rows[timing])[1])
		if !ok {
			continue
		}
		var parts []string
		for _, row := range rows[timing+1:] {
			row = strings.TrimSpace(row)
			if row == "" {
				continue
			}
			if m := vttVoice.FindStringSubmatch(row); m != nil {
				row = strings.TrimSpace(m[1]) + ": " + row[len(m[0]):]
			}
			if row = cleanMarkup(row); row != "" {
				parts = append(parts, row)
			}
		}
		if len(parts) == 0 {
			continue
		}
		lines = append(lines, Line{StartMs: intPtr(start), Text: strings.Join(parts, " ")})
	}
	return syncedTranscript(lines)
}

type jsonTranscript struct {
	Segments []struct {
		StartTime json.RawMessage `json:"startTime"`
		Speaker   string          `json:"speaker"`
		Body      string          `json:"body"`
	} `json:"segments"`
}

// parseJSONTranscript reads the JSON transcript format: segments with a
// startTime in seconds, an optional speaker and a body. Word-level segments
// merge into lines: a line breaks on a speaker change, after sentence-ending
// punctuation or once it grows past maxMergedLineRunes. A line that opens a
// new speaker's turn is prefixed "Speaker: ".
func parseJSONTranscript(text string) Document {
	var doc jsonTranscript
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		return Document{}
	}
	var lines []Line
	var current strings.Builder
	currentStart, currentSpeaker, haveSpeaker := 0, "", false
	flush := func() {
		if body := strings.TrimSpace(current.String()); body != "" {
			lines = append(lines, Line{StartMs: intPtr(currentStart), Text: body})
		}
		current.Reset()
	}
	for _, segment := range doc.Segments {
		body := cleanMarkup(segment.Body)
		seconds, err := strconv.ParseFloat(strings.Trim(string(segment.StartTime), `" `), 64)
		if body == "" || err != nil || seconds < 0 || math.IsInf(seconds, 0) || math.IsNaN(seconds) {
			continue
		}
		speaker := strings.TrimSpace(segment.Speaker)
		turn := !haveSpeaker || speaker != currentSpeaker
		if turn || utf8.RuneCountInString(current.String()) >= maxMergedLineRunes || endsSentence(current.String()) {
			flush()
		}
		if current.Len() == 0 {
			currentStart = int(math.Round(seconds * 1000))
			if turn && speaker != "" {
				current.WriteString(speaker + ": ")
			}
		} else {
			current.WriteByte(' ')
		}
		current.WriteString(body)
		currentSpeaker, haveSpeaker = speaker, true
	}
	flush()
	return syncedTranscript(lines)
}

func endsSentence(text string) bool {
	text = strings.TrimSpace(text)
	return text != "" && strings.ContainsAny(text[len(text)-1:], ".?!")
}

func syncedTranscript(lines []Line) Document {
	if len(lines) == 0 {
		return Document{}
	}
	sort.SliceStable(lines, func(i, j int) bool { return *lines[i].StartMs < *lines[j].StartMs })
	if len(lines) > MaxTranscriptLines {
		lines = lines[:MaxTranscriptLines]
	}
	return Document{Synced: true, Lines: lines}
}

func plainTranscript(text string) Document {
	var lines []Line
	for _, row := range strings.Split(text, "\n") {
		if row = strings.TrimSpace(row); row != "" {
			lines = append(lines, Line{Text: row})
		}
	}
	if len(lines) > MaxTranscriptLines {
		lines = lines[:MaxTranscriptLines]
	}
	return Document{Lines: lines}
}

// htmlText turns an HTML transcript into text lines: block ends become line
// breaks, other markup is dropped and entities are decoded.
func htmlText(text string) string {
	text = blockTag.ReplaceAllString(text, "\n")
	text = markupTag.ReplaceAllString(text, "")
	return html.UnescapeString(text)
}

func cleanMarkup(text string) string {
	return strings.Join(strings.Fields(html.UnescapeString(markupTag.ReplaceAllString(text, ""))), " ")
}

// maxClockSeconds bounds a cue timestamp (68 years): far past any recording,
// and small enough that the millisecond product below cannot overflow int.
const maxClockSeconds = 1<<31 - 1

// clockMs parses [h:]mm:ss[.,fff] into milliseconds. A timestamp beyond
// maxClockSeconds is unparseable rather than wrapped negative.
func clockMs(stamp string) (int, bool) {
	stamp = strings.ReplaceAll(stamp, ",", ".")
	whole, fraction, _ := strings.Cut(stamp, ".")
	parts := strings.Split(whole, ":")
	total := 0
	for _, part := range parts {
		v, err := strconv.Atoi(part)
		if err != nil || v < 0 {
			return 0, false
		}
		total = total*60 + v
		if total > maxClockSeconds {
			return 0, false
		}
	}
	ms := 0
	if fraction != "" {
		f, err := strconv.Atoi(fraction)
		if err != nil {
			return 0, false
		}
		for i := len(fraction); i < 3; i++ {
			f *= 10
		}
		ms = f
	}
	return total*1000 + ms, true
}
