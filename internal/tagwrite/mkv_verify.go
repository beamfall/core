package tagwrite

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
)

// maxMKVSummary bounds what FFmpeg may tell about one file.
const maxMKVSummary = 64 << 20

// mkvSummaryArgs are the outputs that describe an FFmpeg input next to path: a
// hash of every stream with its codec, and the metadata of streams and chapters.
func mkvSummaryArgs(path string) []string {
	return []string{
		"-map", "0", "-c", "copy", "-f", "streamhash", "-hash", "sha256", path + ".hash",
		"-map", "0", "-c", "copy", "-f", "ffmetadata", path + ".meta",
	}
}

// verifyMKV reports whether dst has every stream, chapter and tag of src, apart
// from the file tags in requested. The remux has already described src, so only
// dst is read once more.
func verifyMKV(ctx context.Context, src, dst string, requested map[string]string) error {
	oldFile, err := os.Open(src) // #nosec G304 -- private stage directory
	if err != nil {
		return err
	}
	defer oldFile.Close()
	newFile, err := os.Open(dst) // #nosec G304 -- private stage directory
	if err != nil {
		return err
	}
	defer newFile.Close()
	args := append([]string{"-y", "-v", "error", "-protocol_whitelist", "file", "-i", dst}, mkvSummaryArgs(dst)...)
	if err := runMKVFFmpeg(ctx, dst, dst, args); err != nil {
		return err
	}
	was, err := readMKVStreams(src + ".hash")
	if err != nil {
		return err
	}
	is, err := readMKVStreams(dst + ".hash")
	if err != nil {
		return err
	}
	if !slices.Equal(was, is) {
		return errChanged("the streams of the file")
	}
	before, err := readFFMetadata(src + ".meta")
	if err != nil {
		return err
	}
	after, err := readFFMetadata(dst + ".meta")
	if err != nil {
		return err
	}
	if len(before) != len(after) {
		return errChanged("the streams or chapters of the file")
	}
	for i, section := range before {
		if missing := missingLine(section, after[i]); missing != "" {
			return errChanged(fmt.Sprintf("%q of a stream or chapter", missing))
		}
	}

	layout, err := listMKVLayout(oldFile)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrMutationRefused, err)
	}
	newLayout, err := listMKVLayout(newFile)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrMutationRefused, err)
	}
	if !slices.Equal(layout, newLayout) {
		return errChanged("the track flags, covers or chapters of the file")
	}

	skip := map[string]bool{}
	for key, name := range requested {
		skip[mkvTagKey(key)], skip[mkvTagKey(name)] = true, true
	}
	old, err := listMKVTags(oldFile, skip)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrMutationRefused, err)
	}
	tags, err := listMKVTags(newFile, skip)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrMutationRefused, err)
	}
	if missing := missingLine(old, tags); missing != "" {
		return errChanged(fmt.Sprintf("the tag %q", missing))
	}
	return nil
}

// missingLine returns the first of was that is not in is as often, or "".
func missingLine(was, is []string) string {
	count := map[string]int{}
	for _, line := range is {
		count[line]++
	}
	for _, line := range was {
		if count[line]--; count[line] < 0 {
			return line
		}
	}
	return ""
}

func readMKVStreams(path string) ([]string, error) {
	var streams []string
	err := readSummary(path, func(line string) {
		if !strings.HasPrefix(line, "#software") {
			streams = append(streams, line)
		}
	})
	return streams, err
}

// readFFMetadata returns the tags of each stream and chapter in order. FFmpeg
// writes ENCODER and DURATION itself, and the end of a chapter may be implied.
func readFFMetadata(path string) ([][]string, error) {
	var sections [][]string
	entry := ""
	err := readSummary(path, func(line string) {
		entry += line
		if escapes := len(entry) - len(strings.TrimRight(entry, "\\")); escapes%2 == 1 {
			entry += "\n"
			return
		}
		line, entry = entry, ""
		if strings.HasPrefix(line, "[") {
			sections = append(sections, []string{line})
			return
		}
		key, value, _ := strings.Cut(line, "=")
		key = strings.ReplaceAll(strings.ToUpper(key), " ", "_")
		if n := len(sections); n > 0 && key != "ENCODER" && !strings.HasPrefix(key, "DURATION") && key != "END" {
			sections[n-1] = append(sections[n-1], key+"="+value)
		}
	})
	return sections, err
}

func readSummary(path string, fn func(line string)) error {
	f, err := os.Open(path) // #nosec G304 -- private stage directory
	if err != nil {
		return err
	}
	defer f.Close()
	limited := &io.LimitedReader{R: f, N: maxMKVSummary}
	r := bufio.NewReader(limited)
	for {
		line, err := r.ReadString('\n')
		if line != "" {
			fn(strings.TrimSuffix(line, "\n"))
		}
		if errors.Is(err, io.EOF) {
			if limited.N == 0 {
				return fmt.Errorf("%w: the file's metadata is too large", ErrMutationRefused)
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// mkvTagKey returns a form that the Matroska name of a tag and FFmpeg's name
// for it share.
func mkvTagKey(name string) string {
	name = strings.TrimPrefix(strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(name)), " ", "_"), "LEAD_")
	if name == "PART_NUMBER" {
		return "TRACK"
	}
	return name
}

// listMKVTags returns a line for every tag in a Matroska file with its level
// and the kind of thing it is about, but not its language. It leaves out file
// tags named in skip and what FFmpeg writes itself.
func listMKVTags(r io.ReaderAt, skip map[string]bool) ([]string, error) {
	var lines []string
	var title string
	err := walkMKVMetadata(r, []uint32{mkvInfo, mkvTags}, func(id uint32, body []byte) error {
		if id == mkvInfo {
			return eachMKVElement(body, func(id uint32, data []byte) error {
				if id == mkvTitle {
					title = mkvString(data)
				}
				return nil
			})
		}
		return eachMKVElement(body, func(id uint32, data []byte) error {
			if id != mkvTag {
				return nil
			}
			level, about := uint64(mkvWholeFile), ""
			if err := eachMKVElement(data, func(id uint32, data []byte) error {
				if id != mkvTargets {
					return nil
				}
				return eachMKVElement(data, func(id uint32, data []byte) error {
					value := mkvUint(data)
					switch id {
					case mkvTargetType:
						if value != 0 {
							level = value
						}
					case mkvTrackUID, mkvEditionUID, mkvChapterUID, mkvAttachmentUID:
						if value != 0 {
							about += fmt.Sprintf("%X ", id)
						}
					}
					return nil
				})
			}); err != nil {
				return err
			}
			var add func(data []byte, parent string, depth int) error
			add = func(data []byte, parent string, depth int) error {
				name, text, nested := "", "", [][]byte(nil)
				if err := eachMKVElement(data, func(id uint32, data []byte) error {
					switch id {
					case mkvTagName:
						name = strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(mkvString(data))), " ", "_")
					case mkvTagString:
						text = mkvString(data)
					case mkvTagBinary:
						text = "binary\x00" + string(data)
					case mkvSimpleTag:
						nested = append(nested, data)
					}
					return nil
				}); err != nil {
					return err
				}
				if parent == "" && (about == "" && level == mkvWholeFile && skip[mkvTagKey(name)] ||
					name == "ENCODER" || name == "DURATION" || about != "" && name == "TITLE") {
					return nil
				}
				if len(lines) == maxMKVTags || depth == 8 {
					return fmt.Errorf("%w: too many Matroska tags", ErrMutationRefused)
				}
				if name = parent + name; text != "" {
					lines = append(lines, fmt.Sprintf("%s%d %s=%s", about, level, name, text))
				}
				for _, data := range nested {
					if err := add(data, name+"\x00", depth+1); err != nil {
						return err
					}
				}
				return nil
			}
			return eachMKVElement(data, func(id uint32, data []byte) error {
				if id != mkvSimpleTag {
					return nil
				}
				return add(data, "", 0)
			})
		})
	})
	// The title has a place of its own, and a tag may repeat it.
	if line := fmt.Sprintf("%d TITLE=%s", mkvWholeFile, title); title != "" && !skip["TITLE"] && !slices.Contains(lines, line) {
		lines = append(lines, line)
	}
	return lines, err
}

// mkvTrackDefaults are the fields of a track, besides its type, that FFmpeg may
// lose without an error, with the value that each has when it is absent. They are
// its flags and what a player needs to display the picture right.
var mkvTrackDefaults = map[uint32]uint64{
	mkvFlagDefault: 1,
	0x55AA:         0, // FlagForced
	0x55AB:         0, // FlagHearingImpaired
	0x55AC:         0, // FlagVisualImpaired
	0x55AD:         0, // FlagTextDescriptions
	0x55AE:         0, // FlagOriginal
	0x55AF:         0, // FlagCommentary
	0x53B8:         0, // StereoMode
	0x54AA:         0, // PixelCropBottom
	0x54BB:         0, // PixelCropTop
	0x54CC:         0, // PixelCropLeft
	0x54DD:         0, // PixelCropRight
	0x55BC:         0, // MaxCLL
	0x55BD:         0, // MaxFALL
	0x7671:         0, // ProjectionType
}

// listMKVLayout returns a line for every track, edition and chapter in a
// Matroska file with what FFmpeg's own summary does not tell.
func listMKVLayout(r io.ReaderAt) ([]string, error) {
	var tracks, chapters []string
	var chapter func(data []byte, depth int) error
	chapter = func(data []byte, depth int) error {
		if len(chapters) == maxMKVTags || depth == 8 {
			return fmt.Errorf("%w: too many Matroska chapters", ErrMutationRefused)
		}
		at := len(chapters)
		chapters = append(chapters, "")
		line := fmt.Sprintf("chapter %d", depth)
		err := eachMKVElement(data, func(id uint32, data []byte) error {
			switch id {
			case mkvChapterAtom:
				return chapter(data, depth+1)
			case mkvChapterText:
				return eachMKVElement(data, func(id uint32, data []byte) error {
					if id == mkvChapterString {
						line += fmt.Sprintf(" %q", mkvString(data))
					}
					return nil
				})
			case 0x98: // ChapterFlagHidden
				if mkvUint(data) != 0 {
					line += " hidden"
				}
			case 0x4598: // ChapterFlagEnabled
				if mkvUint(data) == 0 {
					line += " disabled"
				}
			case 0x6E67: // ChapterSegmentUUID
				line += fmt.Sprintf(" from %x", data)
			}
			return nil
		})
		chapters[at] = line
		return err
	}
	err := walkMKVMetadata(r, []uint32{mkvTracks, mkvChapters}, func(id uint32, body []byte) error {
		return eachMKVElement(body, func(id uint32, data []byte) error {
			switch id {
			case mkvTrackEntry:
				track, err := readMKVTrack(data)
				tracks = append(tracks, fmt.Sprintf("track %+v", track))
				return err
			case mkvEditionEntry:
				at := len(chapters)
				chapters = append(chapters, "edition")
				err := eachMKVElement(data, func(id uint32, data []byte) error {
					switch {
					case id == mkvChapterAtom:
						return chapter(data, 0)
					case id == 0x45DD && mkvUint(data) != 0: // EditionFlagOrdered
						chapters[at] = "ordered edition"
					}
					return nil
				})
				if len(chapters) == at+1 {
					chapters = chapters[:at] // it has no chapters
				}
				return err
			}
			return nil
		})
	})
	return append(tracks, chapters...), err
}

// mkvDispositions are FFmpeg's names for the flags of a track. FFmpeg takes
// "default" for what FlagDefault says, which is set when it is absent.
var mkvDispositions = map[uint32]string{
	0x55AA: "forced", 0x55AB: "hearing_impaired", 0x55AC: "visual_impaired",
	0x55AD: "descriptions", 0x55AE: "original", 0x55AF: "comment",
}

// mkvDispositionArgs name the flags that the first track of a file has already.
// Unless one is named, FFmpeg marks the first of several tracks of a type as the
// default where none is.
func mkvDispositionArgs(r io.ReaderAt) ([]string, error) {
	var args []string
	err := walkMKVMetadata(r, []uint32{mkvTracks}, func(_ uint32, body []byte) error {
		return eachMKVElement(body, func(id uint32, data []byte) error {
			if id != mkvTrackEntry || args != nil {
				return nil
			}
			track, err := readMKVTrack(data)
			flags := []string{"0"}
			if _, off := track.fields[mkvFlagDefault]; !off {
				flags = []string{"default"}
			}
			for _, id := range slices.Sorted(maps.Keys(mkvDispositions)) {
				if track.fields[id] != 0 {
					flags = append(flags, mkvDispositions[id])
				}
			}
			args = []string{"-disposition:0", strings.TrimPrefix(strings.Join(flags, "+"), "0+")}
			return err
		})
	})
	return args, err
}

// mkvTrack is what a remux may lose of a track without an error: the fields that
// differ from their defaults, and the kinds of data blocks may add.
type mkvTrack struct {
	kind   uint64
	fields map[uint32]uint64
	mapped []uint64
}

func readMKVTrack(entry []byte) (mkvTrack, error) {
	kind := uint64(0)
	found := map[uint32]uint64{}
	var mapped []uint64
	var read func(id uint32, data []byte) error
	read = func(id uint32, data []byte) error {
		switch id {
		case 0x83: // TrackType
			kind = mkvUint(data)
		case 0xE0, 0x55B0, 0x7670, 0x41E4: // Video, Colour, Projection, BlockAdditionMapping
			return eachMKVElement(data, read)
		case 0x55D0: // MasteringMetadata
			if len(data) > 0 {
				found[id] = 1
			}
		case 0x41E7: // BlockAddIDType, such as Dolby Vision
			mapped = append(mapped, mkvUint(data))
		default:
			if normal, ok := mkvTrackDefaults[id]; ok && mkvUint(data) != normal {
				found[id] = mkvUint(data)
			}
		}
		return nil
	}
	err := eachMKVElement(entry, read)
	slices.Sort(mapped)
	return mkvTrack{kind, found, mapped}, err
}
