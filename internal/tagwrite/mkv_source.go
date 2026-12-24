package tagwrite

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// maxMKVTagGroups and maxMKVSimpleTags bound the tags of a file that FFmpeg
	// gets. It compares each with all others: 10,000 take it minutes.
	maxMKVTagGroups  = 1 << 8
	maxMKVSimpleTags = 1 << 12
	// maxMKVTagValue is the longest value that a command line can put back.
	maxMKVTagValue = 100_000
)

// checkTagCount refuses a file with more tags than FFmpeg reads in good time.
func (tree *mkvTree) checkTagCount() error {
	groups, tags := 0, 0
	var count func(data []byte, depth int) error
	count = func(data []byte, depth int) error {
		return eachMKVElement(data, func(id uint32, data []byte) error {
			switch id {
			case mkvTag:
				groups++
			case mkvSimpleTag:
				tags++
			default:
				return nil
			}
			if groups > maxMKVTagGroups || tags > maxMKVSimpleTags || depth > maxMKVDepth {
				return fmt.Errorf("%w: too many Matroska tags", ErrMutationRefused)
			}
			return count(data, depth+1)
		})
	}
	for _, body := range tree.tags {
		if err := count(body, 0); err != nil {
			return err
		}
	}
	return nil
}

// requestedTags returns the value that the file has for each tag in requested, by
// FFmpeg's name for it. It refuses a value that writing the text alone would not
// give back: one of several, one in a language, or one under a name that FFmpeg
// does not write.
func (tree *mkvTree) requestedTags(requested map[string]string) (map[string]string, error) {
	lines, err := tree.tagList(nil)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(requested))
	for key := range requested {
		names[mkvTagKey(key)] = key
	}
	values := map[string]string{}
	for _, line := range lines {
		line, ok := strings.CutPrefix(line, "50 ")
		if !ok {
			continue
		}
		name, quoted, _ := strings.Cut(line, " ")
		key, ok := names[mkvTagKey(name)]
		if !ok {
			continue
		}
		value, err := strconv.Unquote(quoted)
		if _, seen := values[key]; seen || err != nil || strconv.Quote(value) != quoted || name != mkvStoredName(key) ||
			value == "" || len(value) > maxMKVTagValue || !utf8.ValidString(value) || strings.Contains(value, "\x00") {
			return nil, fmt.Errorf("%w: the file holds %q in a way that an undo cannot restore", ErrMutationRefused, name)
		}
		values[key] = value
	}
	return values, nil
}

// mkvStoredName returns the name under which FFmpeg stores the tag that it calls key.
func mkvStoredName(key string) string {
	name := strings.ReplaceAll(strings.ToUpper(key), " ", "_")
	if name == "TRACK" {
		return "PART_NUMBER"
	}
	return name
}

// checkWritten refuses a file that does not hold exactly the values that the write
// was about.
func (tree *mkvTree) checkWritten(requested, was, updates map[string]string) error {
	is, err := tree.requestedTags(requested)
	if err != nil {
		return err
	}
	for key := range requested {
		want, updated := updates[key]
		if !updated {
			want = was[key]
		}
		if is[key] != want {
			return errChanged(fmt.Sprintf("the tag %q to something else", key))
		}
	}
	return nil
}
