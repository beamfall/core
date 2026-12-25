package scan

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/beamfall/core/internal/store"
)

const maxCueSheetBytes = 1 << 20 // 1 MiB

type cueTrack struct {
	Title        string
	StartSeconds float64
}

func cuePathForPart(audioPath string) string {
	ext := filepath.Ext(audioPath)
	return strings.TrimSuffix(audioPath, ext) + ".cue"
}

func readCueSheetFileInRoot(rootDir string, approved *approvedScanDirs, cuePath string) ([]byte, bool, error) {
	f, err := openRegularScanFileInRoot(rootDir, approved, cuePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, true, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, true, err
	}
	if info.Size() > maxCueSheetBytes {
		return nil, true, fmt.Errorf("cue sheet exceeds %d bytes", maxCueSheetBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxCueSheetBytes+1))
	if err != nil {
		return nil, true, err
	}
	if len(data) > maxCueSheetBytes {
		return nil, true, fmt.Errorf("cue sheet exceeds %d bytes", maxCueSheetBytes)
	}
	return data, true, nil
}

// cueChaptersForPart parses a sibling .cue sheet for a single-part audio file
// and returns chapter Markers spanning the part duration. When no sibling .cue
// file exists it returns (nil, nil).
func cueChaptersForPart(audioPath string, durationMillis int64) ([]store.Marker, error) {
	return cueChaptersForPartInRoot("", nil, audioPath, durationMillis)
}

func cueChaptersForPartInRoot(rootDir string, approved *approvedScanDirs, audioPath string, durationMillis int64) ([]store.Marker, error) {
	if strings.EqualFold(filepath.Ext(audioPath), ".cue") {
		return nil, nil
	}
	cuePath := cuePathForPart(audioPath)
	data, exists, err := readCueSheetFileInRoot(rootDir, approved, cuePath)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, nil
	}
	tracks, err := parseCueSheet(data, filepath.Base(audioPath))
	if err != nil {
		return nil, err
	}
	partDuration := float64(durationMillis) / 1000
	if partDuration <= 0 || tracks[len(tracks)-1].StartSeconds >= partDuration {
		return nil, fmt.Errorf("last track start %.3f is not before part duration %.3f", tracks[len(tracks)-1].StartSeconds, partDuration)
	}
	markers := make([]store.Marker, len(tracks))
	for i, track := range tracks {
		end := partDuration
		if i+1 < len(tracks) {
			end = tracks[i+1].StartSeconds
		}
		markers[i] = store.Marker{
			Title:        track.Title,
			StartSeconds: track.StartSeconds,
			EndSeconds:   &end,
		}
	}
	return markers, nil
}

type parsedCueTrack struct {
	num          int
	title        string
	startSeconds float64
	hasIndex01   bool
}

func parseCueSheet(data []byte, audioBase string) ([]cueTrack, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if !utf8.Valid(data) {
		return nil, errors.New("cue sheet is not valid UTF-8")
	}

	var parsed []parsedCueTrack
	prevTrackNum := 0

	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" {
			continue
		}
		keyword, rest := splitCueKeyword(line)
		switch keyword {
		case "FILE":
			fileName, err := parseCueFileName(rest)
			if err != nil {
				return nil, err
			}
			cueBase := path.Base(strings.ReplaceAll(fileName, "\\", "/"))
			if cueBase == "." || cueBase == "/" || !strings.EqualFold(cueBase, audioBase) {
				return nil, fmt.Errorf("cue sheet names a different FILE %q (expected %q)", fileName, audioBase)
			}
		case "TRACK":
			fields := strings.Fields(rest)
			if len(fields) != 2 || !strings.EqualFold(fields[1], "AUDIO") {
				return nil, fmt.Errorf("malformed TRACK line %q", line)
			}
			num, err := parseCueUint(fields[0])
			if err != nil || num <= 0 {
				return nil, fmt.Errorf("invalid TRACK number %q", fields[0])
			}
			if num <= prevTrackNum {
				return nil, fmt.Errorf("TRACK number %d is not increasing after %d", num, prevTrackNum)
			}
			prevTrackNum = num
			parsed = append(parsed, parsedCueTrack{num: num})
		case "TITLE":
			title, err := parseCueTitle(rest)
			if err != nil {
				return nil, err
			}
			if len(parsed) == 0 {
				continue
			}
			parsed[len(parsed)-1].title = strings.TrimSpace(title)
		case "INDEX":
			if len(parsed) == 0 {
				return nil, errors.New("INDEX before TRACK")
			}
			fields := strings.Fields(rest)
			if len(fields) != 2 {
				return nil, fmt.Errorf("malformed INDEX line %q", line)
			}
			idxNum, err := parseCueUint(fields[0])
			if err != nil || idxNum > 99 {
				return nil, fmt.Errorf("invalid INDEX number %q", fields[0])
			}
			if idxNum == 0 {
				continue
			}
			if idxNum != 1 {
				continue
			}
			seconds, err := parseCueTimestamp(fields[1])
			if err != nil {
				return nil, err
			}
			current := &parsed[len(parsed)-1]
			if current.hasIndex01 {
				return nil, fmt.Errorf("TRACK %d has duplicate INDEX 01", current.num)
			}
			current.hasIndex01 = true
			current.startSeconds = seconds
		}
	}

	if len(parsed) == 0 {
		return nil, errors.New("cue sheet has no tracks")
	}

	out := make([]cueTrack, len(parsed))
	for i, tr := range parsed {
		if !tr.hasIndex01 {
			return nil, fmt.Errorf("TRACK %d missing INDEX 01", tr.num)
		}
		if i > 0 && tr.startSeconds <= parsed[i-1].startSeconds {
			return nil, fmt.Errorf("TRACK %d start time is not strictly increasing", tr.num)
		}
		title := tr.title
		if title == "" {
			title = fmt.Sprintf("Chapter %d", tr.num)
		}
		out[i] = cueTrack{
			Title:        title,
			StartSeconds: tr.startSeconds,
		}
	}
	return out, nil
}

func splitCueKeyword(line string) (string, string) {
	for i := 0; i < len(line); i++ {
		if line[i] == ' ' || line[i] == '\t' {
			return strings.ToUpper(line[:i]), strings.TrimLeft(line[i:], " \t")
		}
	}
	return strings.ToUpper(line), ""
}

func parseCueFileName(rest string) (string, error) {
	if rest == "" {
		return "", errors.New("malformed FILE line")
	}
	if rest[0] == '"' {
		closeIdx := strings.IndexByte(rest[1:], '"')
		if closeIdx < 0 {
			return "", errors.New("unterminated quote in FILE line")
		}
		name := rest[1 : 1+closeIdx]
		after := rest[1+closeIdx+1:]
		if after != "" && after[0] != ' ' && after[0] != '\t' {
			return "", errors.New("malformed FILE line")
		}
		if name == "" {
			return "", errors.New("empty FILE name")
		}
		return name, nil
	}
	if strings.ContainsRune(rest, '"') {
		return "", errors.New("unterminated quote in FILE line")
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 || fields[0] == "" {
		return "", errors.New("malformed FILE line")
	}
	return fields[0], nil
}

func parseCueTitle(rest string) (string, error) {
	if rest == "" {
		return "", nil
	}
	if rest[0] == '"' {
		closeIdx := strings.IndexByte(rest[1:], '"')
		if closeIdx < 0 {
			return "", errors.New("unterminated quote in TITLE line")
		}
		if strings.TrimSpace(rest[1+closeIdx+1:]) != "" {
			return "", errors.New("malformed TITLE line")
		}
		return rest[1 : 1+closeIdx], nil
	}
	return rest, nil
}

func parseCueTimestamp(ts string) (float64, error) {
	parts := strings.Split(ts, ":")
	if len(parts) != 3 {
		return 0, fmt.Errorf("invalid timestamp %q", ts)
	}
	mm, err := parseCueUint(parts[0])
	if err != nil || mm > (math.MaxInt-60)/60 {
		return 0, fmt.Errorf("invalid timestamp %q", ts)
	}
	ss, err := parseCueUint(parts[1])
	if err != nil || ss > 59 {
		return 0, fmt.Errorf("invalid timestamp %q", ts)
	}
	ff, err := parseCueUint(parts[2])
	if err != nil || ff > 74 {
		return 0, fmt.Errorf("invalid timestamp %q", ts)
	}
	return float64(mm*60+ss) + float64(ff)/75.0, nil
}

func parseCueUint(s string) (int, error) {
	if s == "" {
		return 0, errors.New("empty integer")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("invalid integer %q", s)
		}
	}
	return strconv.Atoi(s)
}
