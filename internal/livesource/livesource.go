// Package livesource normalizes plugin-supplied live data for the core
// live-source seam (ADR-0244, CORE-3772). A Live Source is one tunable linear
// feed, a lineup is a Library's ordered set of Live Sources, and a Schedule
// Slot is one guide entry on a Live Source. The package is pure: callers pass
// provider data and receive a bounded, ordered model ready to store.
package livesource

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxKeyBytes caps a Live Source key.
	MaxKeyBytes = 128
	// MaxSources caps the Live Sources in one lineup.
	MaxSources = 5000
	// MaxSlotsPerSource caps the Schedule Slots kept per Live Source in one window.
	MaxSlotsPerSource = 2000
	// KeepBehind is how far before now the rolling schedule window reaches.
	KeepBehind = 6 * time.Hour
	// KeepAhead is how far after now the rolling schedule window reaches.
	KeepAhead = 14 * 24 * time.Hour
	// MaxWindow is the longest schedule window core keeps: KeepBehind plus KeepAhead.
	MaxWindow = KeepBehind + KeepAhead
	// MaxLocatorBytes caps a Live Source locator.
	MaxLocatorBytes = 1024
	// maxTextBytes caps every free-text field; longer text is cut on a rune boundary.
	maxTextBytes = 4096
	// maxTags caps the tags kept on one slot.
	maxTags = 16
	// maxTagBytes keeps one provider tag from dominating a guide page.
	maxTagBytes = 256
)

// Source is one Live Source in a lineup. Locator is the plugin's opaque
// handle, resolved to an origin only at tune time; it is never an origin URL.
type Source struct {
	Key        string
	Number     string
	Title      string
	ArtworkRef string
	Locator    string
	MaxTunes   int
}

// Slot is one Schedule Slot on a Live Source. End is exclusive.
type Slot struct {
	SourceKey  string
	Start      time.Time
	End        time.Time
	Title      string
	Subtitle   string
	Summary    string
	Tags       []string
	ArtworkRef string
	Rating     string
}

// Window is the half-open span [From, To) a schedule is kept for.
type Window struct {
	From time.Time
	To   time.Time
}

// ErrInvalidWindow reports a window that is empty, reversed or longer than MaxWindow.
var ErrInvalidWindow = errors.New("livesource: invalid schedule window")

// RollingWindow is the window core keeps at now: KeepBehind before it to
// KeepAhead after it.
func RollingWindow(now time.Time) Window {
	return Window{From: now.Add(-KeepBehind), To: now.Add(KeepAhead)}
}

// Validate reports whether w is non-empty and at most MaxWindow long.
func (w Window) Validate() error {
	if !w.To.After(w.From) || w.To.Sub(w.From) > MaxWindow {
		return ErrInvalidWindow
	}
	return nil
}

// LineupError names the Live Source key a lineup was refused for.
type LineupError struct {
	Key    string
	Reason string
}

func (e *LineupError) Error() string {
	return fmt.Sprintf("livesource: lineup refused: %s (key %q)", e.Reason, e.Key)
}

// ValidKey reports whether key is a non-empty printable token without spaces
// of at most MaxKeyBytes.
func ValidKey(key string) bool {
	if key == "" || len(key) > MaxKeyBytes || !utf8.ValidString(key) {
		return false
	}
	for _, r := range key {
		if unicode.IsSpace(r) || !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// ValidLocator reports whether locator is a usable opaque handle: non-empty,
// at most MaxLocatorBytes of printable UTF-8 with no spaces, and not an
// origin URL. A value with a scheme separator or userinfo is refused so an
// origin address or credential never reaches core storage.
func ValidLocator(locator string) bool {
	if locator == "" || len(locator) > MaxLocatorBytes || !utf8.ValidString(locator) {
		return false
	}
	if strings.Contains(locator, "://") || strings.Contains(locator, "@") {
		return false
	}
	for _, r := range locator {
		if !unicode.IsPrint(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

// NormalizeLineup validates and orders a lineup. It refuses the whole lineup
// on an invalid or duplicate key or when it holds more than MaxSources, so an
// ingest never stores part of one. Text is trimmed and capped, a negative
// MaxTunes becomes 0 (no limit), and the result is ordered by display number
// in natural order, then title, then key.
func NormalizeLineup(sources []Source) ([]Source, error) {
	if len(sources) > MaxSources {
		return nil, &LineupError{Reason: fmt.Sprintf("more than %d live sources", MaxSources)}
	}
	seen := make(map[string]struct{}, len(sources))
	out := make([]Source, 0, len(sources))
	for _, src := range sources {
		if !ValidKey(src.Key) {
			return nil, &LineupError{Key: src.Key, Reason: "invalid key"}
		}
		if _, dup := seen[src.Key]; dup {
			return nil, &LineupError{Key: src.Key, Reason: "duplicate key"}
		}
		if !ValidLocator(src.Locator) {
			return nil, &LineupError{Key: src.Key, Reason: "invalid locator"}
		}
		seen[src.Key] = struct{}{}
		src.Number = cleanText(src.Number)
		src.Title = cleanText(src.Title)
		src.ArtworkRef = cleanText(src.ArtworkRef)
		src.MaxTunes = max(src.MaxTunes, 0)
		out = append(out, src)
	}
	slices.SortStableFunc(out, func(a, b Source) int {
		if c := compareNumbers(a.Number, b.Number); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Title, b.Title); c != 0 {
			return c
		}
		return cmp.Compare(a.Key, b.Key)
	})
	return out, nil
}

// ScheduleStats counts what NormalizeSchedule removed or changed.
type ScheduleStats struct {
	Dropped   int // no duration, unknown source, outside the window, shared start or over the cap
	Clipped   int // cut to the window edge
	Truncated int // shortened because the next slot on the source starts before it ends
}

// NormalizeSchedule bounds slots to w and the lineup keys in known. It drops
// slots with no duration, for an unknown Live Source or wholly outside w,
// clips slots crossing an edge of w, orders slots by source then start, lets
// a later start truncate an overlapping earlier slot, drops a slot that
// shares its start with the previous one, and keeps at most
// MaxSlotsPerSource per source. Problems are repaired rather than refused so
// one bad airing never blanks a guide.
func NormalizeSchedule(slots []Slot, known map[string]struct{}, w Window) ([]Slot, ScheduleStats, error) {
	var stats ScheduleStats
	if err := w.Validate(); err != nil {
		return nil, stats, err
	}
	kept := make([]Slot, 0, len(slots))
	for _, slot := range slots {
		if _, ok := known[slot.SourceKey]; !ok || !slot.End.After(slot.Start) ||
			!slot.End.After(w.From) || !slot.Start.Before(w.To) {
			stats.Dropped++
			continue
		}
		if slot.Start.Before(w.From) || slot.End.After(w.To) {
			stats.Clipped++
			if slot.Start.Before(w.From) {
				slot.Start = w.From
			}
			if slot.End.After(w.To) {
				slot.End = w.To
			}
		}
		kept = append(kept, cleanSlot(slot))
	}
	slices.SortStableFunc(kept, func(a, b Slot) int {
		if c := cmp.Compare(a.SourceKey, b.SourceKey); c != 0 {
			return c
		}
		return a.Start.Compare(b.Start)
	})
	out := kept[:0]
	perSource := 0
	for _, slot := range kept {
		if n := len(out); n > 0 && out[n-1].SourceKey == slot.SourceKey {
			prev := &out[n-1]
			if !slot.Start.After(prev.Start) {
				stats.Dropped++
				continue
			}
			if slot.Start.Before(prev.End) {
				prev.End = slot.Start
				stats.Truncated++
			}
		} else {
			perSource = 0
		}
		if perSource == MaxSlotsPerSource {
			stats.Dropped++
			continue
		}
		perSource++
		out = append(out, slot)
	}
	return out, stats, nil
}

// NowNext returns the slot on sourceKey airing at at (Start <= at < End) and
// the first slot starting after at. slots must be normalized. A false ok
// means there is no such slot.
func NowNext(slots []Slot, sourceKey string, at time.Time) (now Slot, nowOK bool, next Slot, nextOK bool) {
	for _, slot := range slots {
		if slot.SourceKey != sourceKey {
			continue
		}
		switch {
		case !slot.Start.After(at) && slot.End.After(at):
			now, nowOK = slot, true
		case slot.Start.After(at):
			return now, nowOK, slot, true
		}
	}
	return now, nowOK, next, false
}

func cleanSlot(slot Slot) Slot {
	slot.Title = cleanText(slot.Title)
	slot.Subtitle = cleanText(slot.Subtitle)
	slot.Summary = cleanText(slot.Summary)
	slot.Rating = cleanText(slot.Rating)
	slot.ArtworkRef = cleanText(slot.ArtworkRef)
	tags := make([]string, 0, min(len(slot.Tags), maxTags))
	for _, tag := range slot.Tags {
		if tag = cleanTextLimit(tag, maxTagBytes); tag != "" && !slices.Contains(tags, tag) && len(tags) < maxTags {
			tags = append(tags, tag)
		}
	}
	slot.Tags = tags
	return slot
}

// cleanText trims s, replaces invalid UTF-8 and cuts it to maxTextBytes on a
// rune boundary.
func cleanText(s string) string {
	return cleanTextLimit(s, maxTextBytes)
}

func cleanTextLimit(s string, limit int) string {
	s = strings.TrimSpace(s)
	// Bound provider-controlled input before UTF-8 repair/control mapping so a
	// single oversized value cannot force an equally oversized normalization
	// allocation. A cut multibyte rune is repaired below, then capped again on
	// a rune boundary.
	if len(s) > limit {
		s = s[:limit]
	}
	s = strings.TrimSpace(strings.ToValidUTF8(s, "�"))
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return '�'
		}
		return r
	}, s)
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimSpace(s[:cut])
}

// compareNumbers orders display numbers naturally: digit runs compare by
// value, so "2" < "2.1" < "10". Empty numbers sort last.
func compareNumbers(a, b string) int {
	switch {
	case a == b:
		return 0
	case a == "":
		return 1
	case b == "":
		return -1
	}
	for a != "" && b != "" {
		da, ra := digitRun(a)
		db, rb := digitRun(b)
		if da != "" && db != "" {
			if c := compareDigits(da, db); c != 0 {
				return c
			}
			a, b = ra, rb
			continue
		}
		ca, sa := utf8.DecodeRuneInString(a)
		cb, sb := utf8.DecodeRuneInString(b)
		if c := cmp.Compare(ca, cb); c != 0 {
			return c
		}
		a, b = a[sa:], b[sb:]
	}
	return cmp.Compare(len(a), len(b))
}

func digitRun(s string) (digits, rest string) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return s[:i], s[i:]
}

// compareDigits compares two digit strings by numeric value without parsing,
// so arbitrarily long runs cannot overflow.
func compareDigits(a, b string) int {
	a = strings.TrimLeft(a, "0")
	b = strings.TrimLeft(b, "0")
	if c := cmp.Compare(len(a), len(b)); c != 0 {
		return c
	}
	return cmp.Compare(a, b)
}
