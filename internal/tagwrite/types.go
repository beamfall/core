// Package tagwrite implements the Pure-Go (CGO_ENABLED=0) Safe On-Disk Tag &
// Sidecar Writeback Engine per ADR-0258.
package tagwrite

import (
	"os"
	"slices"
	"sort"
	"time"
)

// WriteOptions controls how tag and sidecar writeback behaves.
type WriteOptions struct {
	// Journal retains the original inode until the caller's catalog commit.
	Journal *Journal
	// PreserveTimestamps restores the target file's prior mtime/atime after atomic swap.
	PreserveTimestamps bool
	// ID3v23Compat writes ID3v2.3 frames (TYER+TDAT, "; " multi-value join) instead of ID3v2.4 UTF-8.
	ID3v23Compat bool
	// AllowClear permits an explicit empty slice in Tags[key] to delete/clear that tag.
	// When false, empty slices are ignored rather than deleting existing metadata.
	AllowClear bool
	// Restore holds embedded tags to put back as they were, in place of what the
	// file and Tags hold for their keys.
	Restore []RawTag
	// RAWAllowMutate defaults to false. When false, proprietary RAW camera files
	// are never mutated in place and are routed to an .xmp sidecar instead.
	RAWAllowMutate bool
	// XMPSidecarStyle selects sidecar naming when routing to XMP:
	// "" or "stem" uses <stem>.xmp; "full" uses <file>.xmp.
	XMPSidecarStyle string
}

// CoverArt holds embedded front cover artwork for audio containers.
type CoverArt struct {
	MIMEType    string
	Description string
	PictureType byte // 3 = Front Cover (default when 0)
	Data        []byte
}

// TagWriteRequest describes a single tag or sidecar writeback operation.
type TagWriteRequest struct {
	// RequireExisting prevents a disappeared companion being recreated.
	RequireExisting bool
	// Root confines all filesystem operations inside the library root.
	Root *os.Root
	// RelPath is the path relative to Root.
	RelPath string
	// Tags maps format-specific or canonical tag keys to values.
	Tags map[string][]string
	// CoverArt optionally embeds or replaces front cover art (audio formats).
	CoverArt *CoverArt
	// Options controls safety, compatibility, and timestamp behavior.
	Options WriteOptions
	// SidecarFormat optionally overrides format detection (e.g., "nfo", "lrc", "json", "abs-json", "opf", "xmp").
	SidecarFormat string
	// NFORoot optionally overrides the XML root element name when creating a new .nfo sidecar (defaults to "item").
	NFORoot string
	// MKVRunner optionally overrides the ffmpeg execution adapter for MKV/WebM files.
	MKVRunner *MKVAdapter
}

// TagDiff records the before/after values of a single tag key.
type TagDiff struct {
	Key string
	Old []string
	New []string
}

// PriorTagSnapshot captures the pre-write tag state so callers can journal
// or restore metadata cleanly.
type PriorTagSnapshot struct {
	Format string
	Path   string
	Tags   map[string][]string
	// Raw holds the embedded tags that the write replaced, as they were.
	Raw         []RawTag `json:",omitempty"`
	HasCoverArt bool
	RawSidecar  []byte
	CapturedAt  time.Time
}

// TagWriteResult summarizes a completed tag or sidecar writeback operation.
type TagWriteResult struct {
	SidecarHash         string
	Created             bool
	TargetPath          string
	Format              string
	RedirectedToSidecar bool
	Changed             bool
	Diffs               []TagDiff
	Prior               *PriorTagSnapshot
	NewSize             int64
	NewModTime          time.Time
}

// computeTagDiffs returns a deterministically sorted diff between oldTags and newTags.
func computeTagDiffs(oldTags, newTags map[string][]string) []TagDiff {
	keys := make(map[string]struct{}, len(oldTags)+len(newTags))
	for k := range oldTags {
		keys[k] = struct{}{}
	}
	for k := range newTags {
		keys[k] = struct{}{}
	}
	sortedKeys := make([]string, 0, len(keys))
	for k := range keys {
		sortedKeys = append(sortedKeys, k)
	}
	sort.Strings(sortedKeys)

	var diffs []TagDiff
	for _, k := range sortedKeys {
		ov := oldTags[k]
		nv := newTags[k]
		if !slices.Equal(ov, nv) {
			diffs = append(diffs, TagDiff{
				Key: k,
				Old: slices.Clone(ov),
				New: slices.Clone(nv),
			})
		}
	}
	return diffs
}

func cloneTagMap(in map[string][]string) map[string][]string {
	if len(in) == 0 {
		return map[string][]string{}
	}
	out := make(map[string][]string, len(in))
	for k, v := range in {
		out[k] = slices.Clone(v)
	}
	return out
}
