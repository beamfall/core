package tagwrite

import (
	"errors"
	"fmt"
	"path"
	"strings"
)

// ErrMutationRefused is returned when a hard safety guard forbids mutating a file type.
var ErrMutationRefused = errors.New("tagwrite: mutation refused by safety guard")

// Limits on what one file may hold, so that a small file cannot take much
// memory. Reading and writing refuse a file past them.
const (
	// maxTagItems bounds the frames, comments, items or chunks of a file.
	maxTagItems = 1 << 16
	// maxTagText bounds the text of the tags of a file.
	maxTagText = 16 << 20
	// maxSidecar bounds a sidecar and an XMP packet, whose parsers take many
	// times its size.
	maxSidecar = 4 << 20
	// maxMP4Boxes bounds the boxes of one level, and maxMP4Depth the levels.
	maxMP4Boxes = 1 << 19
	maxMP4Depth = 16
	// maxMP4Offsets bounds the media offsets of a file. A day of sound with an
	// offset for every packet has fewer.
	maxMP4Offsets = 1 << 22
)

// proprietaryRAWExts lists proprietary camera RAW extensions that must never
// be mutated in place unless WriteOptions.RAWAllowMutate is explicitly set.
var proprietaryRAWExts = map[string]struct{}{
	".cr2": {},
	".cr3": {},
	".nef": {},
	".arw": {},
	".raf": {},
	".orf": {},
	".rw2": {},
	".pef": {},
	".srw": {},
}

// forbiddenMutationExts lists sidecar/graphics formats that must never be mutated.
var forbiddenMutationExts = map[string]struct{}{
	".aae": {},
	".cdg": {},
}

// IsProprietaryRAW reports whether p has a proprietary camera RAW extension.
func IsProprietaryRAW(p string) bool {
	ext := strings.ToLower(path.Ext(p))
	_, ok := proprietaryRAWExts[ext]
	return ok
}

// IsForbiddenMutation reports whether p is an unconditionally immutable format (.aae, .cdg).
func IsForbiddenMutation(p string) bool {
	ext := strings.ToLower(path.Ext(p))
	_, ok := forbiddenMutationExts[ext]
	return ok
}

// XMPSidecarPath returns the MWG-compliant XMP sidecar path for mediaPath.
// style "full" produces "<file>.xmp"; "" or "stem" produces "<stem>.xmp".
func XMPSidecarPath(mediaPath, style string) string {
	if strings.EqualFold(style, "full") {
		return mediaPath + ".xmp"
	}
	ext := path.Ext(mediaPath)
	if ext == "" {
		return mediaPath + ".xmp"
	}
	return strings.TrimSuffix(mediaPath, ext) + ".xmp"
}

// ResolveWriteTarget enforces hard safety guards on relPath and returns the
// actual target path to write.
//   - .aae and .cdg are always refused with ErrMutationRefused.
//   - Proprietary RAW files are routed to an .xmp sidecar unless opts.RAWAllowMutate is true.
func ResolveWriteTarget(relPath string, opts WriteOptions) (targetPath string, redirected bool, err error) {
	clean := path.Clean(strings.ReplaceAll(relPath, "\\", "/"))
	if clean == "." || clean == "" || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "..") {
		return "", false, fmt.Errorf("%w: invalid relative path %q", ErrMutationRefused, relPath)
	}
	if IsForbiddenMutation(clean) {
		return "", false, fmt.Errorf("%w: %s files are never mutated", ErrMutationRefused, strings.ToLower(path.Ext(clean)))
	}
	if IsProprietaryRAW(clean) && !opts.RAWAllowMutate {
		return XMPSidecarPath(clean, opts.XMPSidecarStyle), true, nil
	}
	return clean, false, nil
}
