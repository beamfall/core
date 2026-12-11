package scan

import (
	"path/filepath"
	"regexp"
	"strings"
)

// sampleWord matches "sample" as a whole word of a file stem or folder name:
// "movie-sample", "Sample", "sample.1080p", but not "Samples of Joy".
var sampleWord = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])sample(?:[^a-z0-9]|$)`)

// dropReason reports why the walk leaves a video file out (CORE-0364): a
// release sample, by its name or a Sample folder below the Library root, or
// a file under Request.MinVideoBytes. Any file under the Library's minimum
// file size is dropped whatever its class.
func (s *scanWalkState) dropReason(path string, size int64) string {
	if s.minFileBytes > 0 && size < s.minFileBytes {
		return "below library minimum size"
	}
	if !videoExtensions[strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")] {
		return ""
	}
	if isSamplePath(s.req.Root, path) {
		return "sample"
	}
	if s.req.MinVideoBytes > 0 && size < s.req.MinVideoBytes {
		return "below minimum size"
	}
	return ""
}

// isSamplePath looks at the file stem and the folders between root and the
// file; the root and the folders above it never count.
func isSamplePath(root, path string) bool {
	stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if sampleWord.MatchString(stem) {
		return true
	}
	rel, err := filepath.Rel(root, filepath.Dir(path))
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return false
	}
	for _, dir := range strings.Split(rel, string(filepath.Separator)) {
		if strings.EqualFold(dir, "sample") {
			return true
		}
	}
	return false
}
