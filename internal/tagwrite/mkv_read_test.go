package tagwrite

import (
	"encoding/binary"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// ebml renders one element with an 8-byte size, so offsets are easy to know.
func ebml(id uint32, body ...[]byte) []byte {
	payload := slices.Concat(body...)
	return append(ebmlHead(id, len(payload)), payload...)
}

func ebmlHead(id uint32, size int) []byte {
	out := binary.BigEndian.AppendUint32(nil, id)
	for out[0] == 0 {
		out = out[1:]
	}
	return binary.BigEndian.AppendUint64(out, 1<<56|uint64(size)) //nolint:gosec // G115: a length is not negative.
}

func ebmlTag(name, value string, more ...[]byte) []byte {
	return ebml(mkvSimpleTag, append([][]byte{ebml(mkvTagName, []byte(name)), ebml(mkvTagString, []byte(value))}, more...)...)
}

func TestReadTagsMatroska(t *testing.T) {
	tags := ebml(mkvTags,
		ebml(mkvTag, ebml(mkvTargets, ebml(mkvTargetType, []byte{50})),
			ebmlTag("PART_NUMBER", "4"), ebmlTag("GENRE", "Drama"), ebmlTag("GENRE", "Mystery"),
			ebmlTag("COMMENT", "Hello", ebml(mkvTagLanguage, []byte("eng"))), ebmlTag("COMMENT", "Bonjour", ebml(mkvTagLanguage, []byte("fre")))),
		ebml(mkvTag, ebml(mkvTargets, ebml(mkvTargetType, []byte{70})), ebmlTag("TITLE", "The Collection")),
		ebml(mkvTag, ebml(mkvTargets, ebml(mkvTrackUID, []byte{9})), ebmlTag("BPS", "128000")),
	)
	info := ebml(mkvInfo, ebml(mkvTitle, []byte("Été\x00")))
	cluster := ebml(mkvCluster, make([]byte, 64))
	seekSize := len(ebml(mkvSeekHead, ebml(mkvSeek, ebml(mkvSeekID, make([]byte, 4)), ebml(mkvSeekPosition, make([]byte, 8)))))
	seek := func(offset int) []byte {
		return ebml(mkvSeekHead, ebml(mkvSeek,
			ebml(mkvSeekID, binary.BigEndian.AppendUint32(nil, mkvTags)),
			ebml(mkvSeekPosition, binary.BigEndian.AppendUint64(nil, uint64(offset))))) //nolint:gosec // G115: small test fixture.
	}
	head := ebml(mkvEBML)
	live := append(binary.BigEndian.AppendUint32(nil, mkvSegment), 0xFF) // unknown size
	want := map[string][]string{"TITLE": {"Été"}, "PART_NUMBER": {"4"}, "GENRE": {"Drama", "Mystery"}, "COMMENT": {"Hello"}}

	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	read := func(name string, data []byte) (map[string][]string, error) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
		got, _, err := ReadTags(root, name)
		return got, err
	}
	for name, data := range map[string][]byte{
		"before.mkv":  slices.Concat(head, ebml(mkvSegment, info, tags, cluster)),
		"after.mka":   slices.Concat(head, ebml(mkvSegment, seek(seekSize+len(info)+len(cluster)), info, cluster, tags)),
		"live.webm":   slices.Concat(head, live, info, tags, cluster),
		"both.mkv":    slices.Concat(head, ebml(mkvSegment, seek(seekSize+len(info)), info, tags, cluster)),
		"noindex.mkv": slices.Concat(head, ebml(mkvSegment, info, cluster, tags)),
		"stale.mkv":   slices.Concat(head, ebml(mkvSegment, seek(seekSize+3), info, tags, cluster)),
	} {
		want := want
		if name == "noindex.mkv" {
			want = map[string][]string{"TITLE": {"Été"}}
		}
		got, err := read(name, data)
		if err != nil || !maps.EqualFunc(got, want, slices.Equal) {
			t.Errorf("%s = %v, %v; want %v", name, got, err, want)
		}
	}
	for name, data := range map[string][]byte{
		"empty.mkv":     nil,
		"text.mkv":      []byte("not a video"),
		"truncated.mkv": slices.Concat(head, ebml(mkvSegment, info, tags))[:200],
	} {
		if got, err := read(name, data); !errors.Is(err, ErrInvalidContainer) {
			t.Errorf("%s = %v, %v; want a refusal", name, got, err)
		}
	}
}
