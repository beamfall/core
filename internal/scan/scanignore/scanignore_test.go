package scanignore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, root, rel, body string) string {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestMatcherHonoursMarkersAndInheritedGlobs(t *testing.T) {
	root := t.TempDir()
	write(t, root, "Hidden/.nomedia", "")
	write(t, root, "Emby/.ignore", "")
	write(t, root, ".beamfallignore", "# comment\n*.part\nScratch/\n/Top Only.mkv\nShow/Season */Bonus.mkv\n")
	write(t, root, "Show/.beamfallignore", "*.mkv\n!Keep.mkv\n")
	m := New(root)
	for _, tc := range []struct {
		rel   string
		isDir bool
		want  bool
	}{
		{"", true, false},
		{"Hidden", true, true},
		{"Emby", true, true},
		{"Plain", true, false},
		{"Film.mkv", false, false},
		{"Film.mkv.part", false, true},
		{"Deep/Er/Film.part", false, true},
		{"Scratch", true, true},
		{"Scratch", false, false},
		{"Deep/Scratch", true, true},
		{"Top Only.mkv", false, true},
		{"Deep/Top Only.mkv", false, false},
		{"Show/Season 1/Bonus.mkv", false, true},
		{"Show/Episode.mkv", false, true},
		{"Show/Keep.mkv", false, false},
		{"Show/Episode.mp4", false, false},
		{"Film.mp4", false, false},
	} {
		if got := m.Skip(filepath.Join(root, filepath.FromSlash(tc.rel)), tc.isDir); got != tc.want {
			t.Errorf("Skip(%q, dir=%v) = %v, want %v", tc.rel, tc.isDir, got, tc.want)
		}
	}
}

func TestMatcherReadsNoRulesOutsideRoot(t *testing.T) {
	parent := t.TempDir()
	write(t, parent, ".beamfallignore", "*.mkv\n")
	root := filepath.Join(parent, "Library")
	path := write(t, root, "Film.mkv", "")
	if New(root).Skip(path, false) {
		t.Fatal("a rules file above the root excluded a file inside it")
	}
}

func TestParseRulesBoundsHostileInput(t *testing.T) {
	var body strings.Builder
	for i := 0; i < 10*maxRulesPerFile; i++ {
		body.WriteString("*.x\n")
	}
	body.WriteString(strings.Repeat("a", 2*maxPatternBytes) + "\n[\n")
	if got := len(parseRules("/", strings.NewReader(body.String()))); got != maxRulesPerFile {
		t.Fatalf("parsed %d rules, want the cap %d", got, maxRulesPerFile)
	}
	if got := parseRules("/", strings.NewReader("[\n"+strings.Repeat("b", 2*maxPatternBytes)+"\n!\n/\n")); len(got) != 0 {
		t.Fatalf("invalid lines parsed into %#v, want none", got)
	}
}

func FuzzParseRules(f *testing.F) {
	f.Add("*.mkv\n!Keep.mkv\nScratch/\n/Top\n**/x\n")
	f.Add("[\n\\\n!\n/\n")
	f.Fuzz(func(t *testing.T, body string) {
		rules := parseRules("/lib", strings.NewReader(body))
		if len(rules) > maxRulesPerFile {
			t.Fatalf("parsed %d rules, over the cap", len(rules))
		}
		_ = matches(rules, "/lib/a/b.mkv", false)
	})
}

// RulesSkip answers for paths that are gone, from the globs alone.
func TestMatcherRulesSkip(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, RulesFileName), []byte("/nas/\n*.tmp\n/shows/old\n!keep.tmp\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	marked := filepath.Join(root, "marked")
	if err := os.Mkdir(marked, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(marked, ".nomedia"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m := New(root)
	for _, tc := range []struct {
		path  string
		isDir bool
		want  bool
	}{
		{"nas", true, true},
		{"nas/show/e1.mp4", false, true},
		{"nas", false, false},
		{"shows/old/e1.mp4", false, true},
		{"shows/new/e1.mp4", false, false},
		{"shows/x.tmp", false, true},
		{"shows/keep.tmp", false, false},
		{"marked", true, false},
		{"marked/e1.mp4", false, false},
		{".", true, false},
		{"..", true, false},
		{"../nas/e1.mp4", false, false},
	} {
		if got := m.RulesSkip(filepath.Join(root, tc.path), tc.isDir); got != tc.want {
			t.Errorf("RulesSkip(%q, %v) = %v, want %v", tc.path, tc.isDir, got, tc.want)
		}
	}
}

func TestMatcherRejectsSymlinkedRulesAndMarkers(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	outsideRules := filepath.Join(outside, "outside.rules")
	if err := os.WriteFile(outsideRules, []byte("*.mkv\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideRules, filepath.Join(root, RulesFileName)); err != nil {
		t.Fatal(err)
	}

	sub := filepath.Join(root, "Sub")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	outsideMarker := filepath.Join(outside, "outside.marker")
	if err := os.WriteFile(outsideMarker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideMarker, filepath.Join(sub, ".nomedia")); err != nil {
		t.Fatal(err)
	}

	m := New(root)
	if m.Skip(filepath.Join(root, "movie.mkv"), false) {
		t.Fatal("symlinked .beamfallignore should not be read")
	}
	if m.Skip(sub, true) {
		t.Fatal("symlinked .nomedia marker should not be honored")
	}
}

// The drive guard asks about files the catalog holds before the walk approves
// the linked folder they are in.
func TestAllowExternalDirDropsRulesCachedBelowIt(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "sub", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, RulesFileName), []byte("*.sample.mkv\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	m := New(root)
	paths := []string{
		filepath.Join(link, "a.sample.mkv"),
		filepath.Join(link, "sub", "a.sample.mkv"),
		filepath.Join(link, "sub", "deep", "a.sample.mkv"),
	}
	for _, p := range paths {
		if m.RulesSkip(p, false) {
			t.Fatalf("RulesSkip(%q) read rules behind a link nobody approved", p)
		}
	}
	real, err := filepath.EvalSymlinks(link)
	if err != nil {
		t.Fatal(err)
	}
	m.AllowExternalDir(link, real)
	for _, p := range paths {
		if !m.RulesSkip(p, false) || !m.Skip(p, false) {
			t.Fatalf("%q is not skipped once the link is approved", p)
		}
	}
}
