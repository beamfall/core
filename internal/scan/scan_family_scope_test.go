package scan

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/beamfall/core/internal/store/storetest"
)

// scopeRecordingParser records the FamilyScope each ParseWithContext call
// receives.
type scopeRecordingParser struct {
	mu     sync.Mutex
	scopes []string
}

func (*scopeRecordingParser) Parse(path string, _ ParseProbe) (ParsedMedia, bool) {
	return ParsedMedia{Title: filepath.Base(filepath.Dir(path)), Class: "video"}, true
}

func (p *scopeRecordingParser) ParseWithContext(path string, probe ParseProbe, context ParseContext) (ParsedMedia, bool) {
	p.mu.Lock()
	p.scopes = append(p.scopes, context.FamilyScope)
	p.mu.Unlock()
	return p.Parse(path, probe)
}

// TestScanForwardsLibraryFamilyScopeToParser pins CORE-2433: the Library's
// family scope (its library type, e.g. TV shows) reaches the parser in every
// ParseContext, whatever the root folder is called, so the plugin decides TV
// versus film by type rather than by a "tv"-named folder in the path.
func TestScanForwardsLibraryFamilyScopeToParser(t *testing.T) {
	for _, tc := range []struct {
		name  string
		scope string
	}{
		{name: "tv type under a series root", scope: "tvshows"},
		{name: "film type", scope: "films"},
		{name: "no scope", scope: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "series")
			writeScanFile(t, filepath.Join(root, "Show", "Show Series 3"), "3 01 From Hell.mkv", []byte("episode"))
			st := storetest.Open(t)
			library, err := st.CreateLibraryWithRoots(context.Background(), "Shows", false, "scoped", "profile-default", []string{root}, tc.scope)
			if err != nil {
				t.Fatalf("CreateLibraryWithRoots: %v", err)
			}
			parser := &scopeRecordingParser{}
			if _, err := Scan(context.Background(), st, nil, nil, map[string]FilenameParser{"scoped": parser}, nil, nil, Request{LibraryID: library.ID, Root: root}); err != nil {
				t.Fatalf("Scan: %v", err)
			}
			if len(parser.scopes) == 0 {
				t.Fatal("parser never saw a ParseContext")
			}
			for _, got := range parser.scopes {
				if got != tc.scope {
					t.Fatalf("ParseContext.FamilyScope = %q, want %q", got, tc.scope)
				}
			}
		})
	}
}
