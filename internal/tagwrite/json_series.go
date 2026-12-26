package tagwrite

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
)

// An Audiobookshelf file holds the place of a title in a series inside the
// name of the series, as "Name #1.5". Others hold it in a member of its own.
const (
	jsonSeries       = "series"
	jsonSeriesNumber = "seriesSequence"
)

// splitSeries returns the name and the number of a series entry, and where the
// number starts. An entry without a number is all name.
func splitSeries(entry string) (name, number string, at int) {
	mark := strings.LastIndexByte(entry, '#')
	if mark <= 0 {
		return entry, "", 0
	}
	name, number = strings.TrimSpace(entry[:mark]), strings.TrimSpace(entry[mark+1:])
	digit := number != "" && number[0] >= '0' && number[0] <= '9'
	word := number != "" && entry[mark-1] == ' ' && !strings.ContainsAny(entry[mark+1:], " \t\r\n")
	if name == "" || !digit && !word {
		return entry, "", 0
	}
	return name, number, mark + 1 + strings.Index(entry[mark+1:], number)
}

// joinSeries is the entry that reads as name and number.
func joinSeries(name, number string) (string, error) {
	entry := name + " #" + number
	if n, seq, _ := splitSeries(entry); n != name || seq != number || strings.ContainsAny(number, " \t\r\n") {
		return "", fmt.Errorf("%w: the series %q cannot hold the number %q in its name", ErrMutationRefused, name, number)
	}
	return entry, nil
}

func sameSeriesNumber(a, b string) bool {
	if a == b {
		return true
	}
	x, errX := strconv.ParseFloat(a, 64)
	y, errY := strconv.ParseFloat(b, 64)
	return errX == nil && errY == nil && x == y
}

func holdsSeriesNumbers(entries []string) bool {
	return slices.ContainsFunc(entries, func(entry string) bool {
		_, number, _ := splitSeries(entry)
		return number != ""
	})
}

// numberedSeriesUpdates fits updates to entries that hold numbers. The entries
// that updates does not name stay, as a write may name the first series alone.
// target is the entry the number belongs to, or -1 when that is unknown.
func numberedSeriesUpdates(entries []string, ownMember bool, updates map[string][]string) (out map[string][]string, target int, err error) {
	names, numbers := updates[jsonSeries], updates[jsonSeriesNumber]
	_, renames := updates[jsonSeries]
	_, renumbers := updates[jsonSeriesNumber]
	target = -1
	if !renames && !renumbers || renames && len(names) == 0 {
		return updates, target, nil
	}
	refuse := func(why string) (map[string][]string, int, error) {
		return nil, target, fmt.Errorf("%w: the json sidecar holds numbers in its series names, and %s", ErrMutationRefused, why)
	}
	if renumbers && (len(numbers) != 1 || strings.TrimSpace(numbers[0]) == "") {
		return refuse("the new number is not one value")
	}
	number := ""
	if renumbers {
		number = strings.TrimSpace(numbers[0])
	}
	out = maps.Clone(updates)
	delete(out, jsonSeries)
	delete(out, jsonSeriesNumber)

	whole := false // The name was found as the whole entry, with any number in it.
	for i, name := range names {
		name = strings.TrimSpace(name)
		var found, exact []int
		for at, entry := range entries {
			base, own, _ := splitSeries(entry)
			switch {
			case strings.TrimSpace(entry) == name:
				exact = append(exact, at)
			case base == name:
				if i == 0 && renumbers && sameSeriesNumber(own, number) {
					found = append([]int{at}, found...)
				} else {
					found = append(found, at)
				}
			}
		}
		if len(exact) > 0 {
			found = exact
		}
		switch {
		case len(found) == 0 && len(entries) == 1 && len(names) == 1 && renumbers:
			target = 0
			entry, err := joinSeries(name, number)
			if err != nil {
				return nil, target, err
			}
			out[jsonSeries] = []string{entry}
			return out, target, nil
		case len(found) == 0:
			return refuse(fmt.Sprintf("which of them %q replaces is unclear", name))
		}
		if i > 0 {
			continue
		}
		target, whole = found[0], len(exact) > 0
		if _, own, _ := splitSeries(entries[target]); len(found) > 1 && renumbers && !sameSeriesNumber(own, number) {
			return refuse(fmt.Sprintf("%q is there more than once", name))
		}
	}
	if !renumbers {
		return out, target, nil
	}
	if !renames {
		target = slices.IndexFunc(entries, func(entry string) bool {
			_, own, _ := splitSeries(entry)
			return sameSeriesNumber(own, number)
		})
		if target < 0 && len(entries) > 1 {
			return refuse("which of them the number belongs to is unclear")
		}
		target = max(target, 0)
	}
	name, own, at := splitSeries(entries[target])
	switch {
	case sameSeriesNumber(own, number):
		return out, target, nil
	case own == "" && target == 0 && ownMember:
		out[jsonSeriesNumber] = numbers
		return out, target, nil
	case own != "" && whole:
		return refuse(fmt.Sprintf("%q would get a second number", name))
	}
	entry, err := joinSeries(name, number)
	if err != nil {
		return nil, target, err
	}
	if own != "" {
		entry = entries[target][:at] + number
	}
	next := slices.Clone(entries)
	next[target] = entry
	out[jsonSeries] = next
	return out, target, nil
}

// JSONSeriesFor returns the tags of a json sidecar with the numbers in its
// series names set apart, as a write of updates to it compares them.
func JSONSeriesFor(base string, tags, updates map[string][]string) map[string][]string {
	entries := tags[jsonSeries]
	if !strings.EqualFold(path.Ext(base), ".json") || !numbersSeries(strings.EqualFold(base, "metadata.json"), entries, updates) {
		return tags
	}
	_, ownMember := tags[jsonSeriesNumber]
	next, target, err := numberedSeriesUpdates(entries, ownMember, updates)
	tags = maps.Clone(tags)
	name, number, _ := splitSeries(entries[max(target, 0)])
	if err == nil && len(next[jsonSeries]) == 0 {
		// The names stay, so only a number of its own can differ.
		if names := updates[jsonSeries]; len(names) > 0 {
			tags[jsonSeries] = names
		}
		if _, changes := next[jsonSeriesNumber]; !changes && len(updates[jsonSeriesNumber]) > 0 {
			tags[jsonSeriesNumber] = updates[jsonSeriesNumber]
		}
		return tags
	}
	tags[jsonSeries] = []string{name}
	if number != "" {
		tags[jsonSeriesNumber] = []string{number}
	}
	return tags
}

// numbersSeries reports whether a write must mind numbers in the series names.
func numbersSeries(isABS bool, entries []string, updates map[string][]string) bool {
	_, numbered := updates[jsonSeriesNumber]
	return (isABS || numbered) && holdsSeriesNumbers(entries)
}
