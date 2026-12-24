package tagwrite

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
)

// verifyMKV reports whether dst holds all of src, apart from the file tags in
// requested. It first puts back what FFmpeg changes without need.
func verifyMKV(ctx context.Context, src, dst string, requested map[string]string) error {
	oldFile, err := os.Open(src) // #nosec G304 -- private stage directory
	if err != nil {
		return err
	}
	defer oldFile.Close()
	newFile, err := os.OpenFile(dst, os.O_RDWR, 0) // #nosec G304 -- private stage directory
	if err != nil {
		return err
	}
	defer newFile.Close()
	was, err := openMKVTree(ctx, oldFile, nil)
	if err != nil {
		return err
	}
	is, err := openMKVTree(ctx, newFile, was)
	if err != nil {
		return err
	}
	if err := restoreMKVFields(newFile, was, is); err != nil {
		return err
	}
	return compareMKV(was, is, requested)
}

func openMKVTree(ctx context.Context, f *os.File, was *mkvTree) (*mkvTree, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	return readMKVTree(contextReaderAt{ctx, f}, info.Size(), was)
}

// contextReaderAt stops a long read when ctx ends.
type contextReaderAt struct {
	ctx context.Context
	r   io.ReaderAt
}

func (r contextReaderAt) ReadAt(p []byte, pos int64) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.ReadAt(p, pos)
}

// restoreMKVFields writes the UID of the file and the language of each chapter,
// which FFmpeg replaces, over those in out.
func restoreMKVFields(out interface {
	io.ReaderAt
	io.WriterAt
}, was, is *mkvTree) error {
	tops := map[int64]bool{}
	for path, leaf := range is.leaves {
		old, ok := was.leaves[path]
		if leaf.id != mkvSegmentUID && leaf.id != mkvChapterLanguage || !ok || old.value == leaf.value || int64(len(old.value)) != leaf.size {
			continue
		}
		if _, err := out.WriteAt([]byte(old.value), leaf.at); err != nil {
			return err
		}
		leaf.value = old.value
		is.leaves[path] = leaf
		tops[leaf.top] = true
	}
	for top := range tops {
		_, size, head, err := readMKVHeader(out, top)
		if err != nil {
			return err
		}
		if size > maxMKVMetadata {
			return fmt.Errorf("%w: Matroska metadata exceeds %d bytes", ErrMutationRefused, maxMKVMetadata)
		}
		body := make([]byte, max(size, 0))
		if n, err := out.ReadAt(body, top+head); n < len(body) {
			return err
		}
		// A checksum comes first, and is about all that follows it.
		if len(body) < 6 || body[0] != 0xBF || body[1] != 0x84 {
			continue
		}
		sum := binary.LittleEndian.AppendUint32(nil, crc32.ChecksumIEEE(body[6:]))
		if _, err := out.WriteAt(sum, top+head+2); err != nil {
			return err
		}
	}
	return nil
}

// compareMKV refuses every difference between two files that is not known to be
// harmless. mkvFields names the fields that belong to the layout of a file.
func compareMKV(was, is *mkvTree, requested map[string]string) error {
	if len(was.streams) != len(is.streams) {
		return errChanged("the number of tracks")
	}
	for i, stream := range was.streams {
		other := is.streams[i]
		if stream.frames != other.frames || string(stream.sum.Sum(nil)) != string(other.sum.Sum(nil)) {
			return errChanged(fmt.Sprintf("the content of track %d", i+1))
		}
	}
	paths := maps.Clone(was.leaves)
	maps.Copy(paths, is.leaves)
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		leaf := paths[path]
		_, had := was.leaves[path]
		_, has := is.leaves[path]
		if leaf.id != mkvTitle && was.get(path, leaf.id) != is.get(path, leaf.id) && !mkvExpected(was, path, leaf, had, has) {
			return errChanged(fmt.Sprintf("the Matroska element %X", leaf.id))
		}
	}

	skip := map[string]bool{}
	for key, name := range requested {
		skip[mkvTagKey(key)], skip[mkvTagKey(name)] = true, true
	}
	old, err := was.tagList(skip)
	if err != nil {
		return err
	}
	tags, err := is.tagList(skip)
	if err != nil {
		return err
	}
	if missing := missingLine(old, tags); missing != "" {
		return errChanged(fmt.Sprintf("the tag %.200s", missing))
	}
	// FFmpeg repeats a tag in some language as one without a language.
	for _, line := range old {
		if before, rest, ok := strings.Cut(line, " language="); ok {
			_, text, _ := strings.Cut(rest, " ")
			old = append(old, before+" "+text)
		}
	}
	// It also repeats these fields of a track as tags.
	tags = slices.DeleteFunc(tags, func(line string) bool {
		return !slices.Contains(old, line) && (strings.Contains(line, " ALPHA_MODE ") || strings.Contains(line, " STEREO_MODE "))
	})
	if extra := missingLine(tags, old); extra != "" {
		return errChanged(fmt.Sprintf("the file by adding the tag %.200s", extra))
	}
	return nil
}

// mkvExpected reports whether a remux may change the field, which leaf holds, in
// the file was. had and has say whether the field was and is there.
func mkvExpected(was *mkvTree, path string, leaf mkvLeaf, had, has bool) bool {
	track, _, _ := strings.Cut(strings.TrimPrefix(path, fmt.Sprintf("%X.0/", mkvTracks)), "/")
	of := func(id uint32) string {
		return was.get(fmt.Sprintf("%X.0/%s/%X.0", mkvTracks, track, id), id)
	}
	switch leaf.id {
	case mkvSegmentUID, mkvChapterEnd, mkvEditionDefault:
		// The file gets a UID, a chapter ends where the next starts, and the
		// first edition is the default one if none is.
		return !had
	case mkvDefaultDuration:
		// Every frame has a time. FFmpeg adds this for a picture and drops it for
		// sound.
		return !had || !has && of(mkvTrackType) == "2"
	case mkvBitDepth:
		// Only these codecs have samples of a set size.
		codec := of(mkvCodecID)
		return !strings.HasPrefix(codec, "A_PCM") && codec != "A_FLAC" && codec != "A_ALAC" && codec != "A_WAVPACK4" && codec != "A_TTA1" && codec != "A_MS/ACM"
	}
	// FFmpeg adds what the picture itself says about its colours.
	return leaf.parent == mkvColour && !had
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

// mkvTagKey returns a form that the Matroska name of a tag and FFmpeg's name
// for it share.
func mkvTagKey(name string) string {
	name = strings.TrimPrefix(strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(name)), " ", "_"), "LEAD_")
	if name == "PART_NUMBER" {
		return "TRACK"
	}
	return name
}

// mkvDispositions are FFmpeg's names for the flags of a track. FFmpeg takes
// "default" for what FlagDefault says, which is set when it is absent.
var mkvDispositions = map[uint32]string{
	0x55AA: "forced", 0x55AB: "hearing_impaired", 0x55AC: "visual_impaired",
	0x55AD: "descriptions", 0x55AE: "original", 0x55AF: "comment",
}

var errStop = errors.New("stop")

// mkvDispositionArgs name the flags that the first track of a file has already.
// Unless one is named, FFmpeg marks the first of several tracks of a type as the
// default where none is.
func mkvDispositionArgs(r io.ReaderAt) ([]string, error) {
	var args []string
	err := walkMKVMetadata(r, []uint32{mkvTracks}, func(_ uint32, body []byte) error {
		return eachMKVElement(body, func(id uint32, data []byte) error {
			if id != mkvTrackEntry {
				return nil
			}
			flags := map[string]bool{"default": true}
			if err := eachMKVElement(data, func(id uint32, data []byte) error {
				if name := mkvDispositions[id]; name != "" {
					flags[name] = mkvUint(data) != 0
				} else if id == mkvFlagDefault {
					flags["default"] = mkvUint(data) != 0
				}
				return nil
			}); err != nil {
				return err
			}
			maps.DeleteFunc(flags, func(_ string, on bool) bool { return !on })
			value := strings.Join(slices.Sorted(maps.Keys(flags)), "+")
			if value == "" {
				value = "0"
			}
			args = []string{"-disposition:0", value}
			return errStop
		})
	})
	if errors.Is(err, errStop) {
		err = nil
	}
	return args, err
}
