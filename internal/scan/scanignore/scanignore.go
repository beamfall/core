// Package scanignore decides which folders and files under a Library root the
// scan and the watcher leave alone (CORE-0364). A folder holding a .nomedia or
// .ignore marker file is skipped whole, as Kodi, Android and Emby do. A
// .beamfallignore file lists gitignore-style globs that exclude matching
// entries in its folder and every folder below it.
package scanignore

import (
	"bufio"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
)

// RulesFileName is the per-folder glob file.
const RulesFileName = ".beamfallignore"

// markerNames are the files whose presence excludes their folder's subtree.
var markerNames = []string{".nomedia", ".ignore"}

// IsMarkerName reports whether name is a file that excludes its folder.
func IsMarkerName(name string) bool {
	for _, marker := range markerNames {
		if name == marker {
			return true
		}
	}
	return false
}

// Bounds on one rules file: anything past them is ignored, so a hostile or
// accidental huge file costs a bounded read.
const (
	maxRulesFileBytes = 64 << 10
	maxRulesPerFile   = 256
	maxPatternBytes   = 512
)

type rule struct {
	dir      string // folder the rules file sits in
	pattern  string // slash-separated glob
	anchored bool   // matched against the path relative to dir, not the base name
	dirOnly  bool
	negate   bool
}

// Matcher answers skip questions for one walk of one root. It caches each
// folder's effective rules (its own plus every ancestor's up to root), so it
// should live only as long as one walk: a rules file edited later is read by
// the next walk's Matcher. It is safe for concurrent use.
type Matcher struct {
	root  string
	mu    sync.Mutex
	rules map[string][]rule
}

// New returns a Matcher for the Library root.
func New(root string) *Matcher {
	return &Matcher{root: filepath.Clean(root), rules: map[string][]rule{}}
}

// Skip reports whether the walk leaves out the entry at path; for a folder
// that means its whole subtree. The root itself is never skipped.
func (m *Matcher) Skip(entryPath string, isDir bool) bool {
	entryPath = filepath.Clean(entryPath)
	if entryPath == m.root {
		return false
	}
	if isDir && HasMarker(entryPath) {
		return true
	}
	return matches(m.rulesFor(filepath.Dir(entryPath)), entryPath, isDir)
}

// RulesSkip reports whether the .beamfallignore globs leave out entryPath,
// directly or through a folder above it. Unlike Skip it disregards marker files
// and needs no folder at entryPath: it asks what the operator's rules say of a
// path that may be gone.
func (m *Matcher) RulesSkip(entryPath string, isDir bool) bool {
	entryPath = filepath.Clean(entryPath)
	for entryPath != m.root && m.within(entryPath) {
		dir := filepath.Dir(entryPath)
		if matches(m.rulesFor(dir), entryPath, isDir) {
			return true
		}
		entryPath, isDir = dir, true
	}
	return false
}

// HasMarker reports whether dir directly holds a .nomedia or .ignore file.
func HasMarker(dir string) bool {
	for _, marker := range markerNames {
		if _, err := os.Lstat(filepath.Join(dir, marker)); err == nil {
			return true
		}
	}
	return false
}

func (m *Matcher) within(dir string) bool {
	if dir == m.root {
		return true
	}
	prefix := m.root
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	return strings.HasPrefix(dir, prefix)
}

// rulesFor returns the rules in force for entries directly inside dir. Rules
// files are read only inside the root.
func (m *Matcher) rulesFor(dir string) []rule {
	if !m.within(dir) {
		return nil
	}
	m.mu.Lock()
	cached, ok := m.rules[dir]
	m.mu.Unlock()
	if ok {
		return cached
	}
	var inherited []rule
	if dir != m.root {
		inherited = m.rulesFor(filepath.Dir(dir))
	}
	own := readRules(dir)
	combined := inherited
	if len(own) > 0 {
		combined = append(append(make([]rule, 0, len(inherited)+len(own)), inherited...), own...)
	}
	m.mu.Lock()
	m.rules[dir] = combined
	m.mu.Unlock()
	return combined
}

func readRules(dir string) []rule {
	file, err := os.Open(filepath.Join(dir, RulesFileName)) // #nosec G304 -- dir is a folder inside the operator's Library root, the tree the scan reads.
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	return parseRules(dir, io.LimitReader(file, maxRulesFileBytes))
}

// parseRules reads gitignore-style lines: blank lines and "#" comments are
// skipped, "!" re-includes, a trailing "/" matches folders only, and a
// pattern holding a "/" (or starting with one) matches the path relative to
// the rules file's folder; any other pattern matches a base name at any depth.
// A leading "**/" is dropped, since an unanchored name already matches at any
// depth. Invalid globs are dropped.
func parseRules(dir string, r io.Reader) []rule {
	var rules []rule
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 1024), maxRulesFileBytes)
	for scanner.Scan() && len(rules) < maxRulesPerFile {
		line := strings.TrimRight(scanner.Text(), " \t\r")
		if line == "" || strings.HasPrefix(line, "#") || len(line) > maxPatternBytes {
			continue
		}
		var parsed rule
		parsed.dir = dir
		if rest, ok := strings.CutPrefix(line, "!"); ok {
			parsed.negate, line = true, rest
		}
		if rest, ok := strings.CutSuffix(line, "/"); ok {
			parsed.dirOnly, line = true, rest
		}
		line = strings.TrimPrefix(line, "**/")
		if rest, ok := strings.CutPrefix(line, "/"); ok {
			parsed.anchored, line = true, rest
		}
		if strings.Contains(line, "/") {
			parsed.anchored = true
		}
		if line == "" {
			continue
		}
		if _, err := path.Match(line, ""); err != nil {
			continue
		}
		parsed.pattern = line
		rules = append(rules, parsed)
	}
	return rules
}

// matches applies rules in order; the last rule that matches decides, as in
// gitignore.
func matches(rules []rule, entryPath string, isDir bool) bool {
	ignored := false
	base := filepath.Base(entryPath)
	for _, r := range rules {
		if r.dirOnly && !isDir {
			continue
		}
		subject := base
		if r.anchored {
			rel, err := filepath.Rel(r.dir, entryPath)
			if err != nil {
				continue
			}
			subject = filepath.ToSlash(rel)
		}
		if ok, _ := path.Match(r.pattern, subject); ok {
			ignored = !r.negate
		}
	}
	return ignored
}
