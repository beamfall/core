package scan

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/store"
)

// TestThemeMusicIsAnExtra (CORE-0398): theme-music folders and a bare theme
// audio file beside a titled video are Extras; a theme file with no video
// beside it stays ordinary Media.
func TestThemeMusicIsAnExtra(t *testing.T) {
	root := t.TempDir()
	touch := func(rel string) string {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	main := touch("Synthetic Show/Synthetic Show.mkv")
	theme := touch("Synthetic Show/theme.mp3")
	upper := touch("Synthetic Show/Theme.FLAC")
	folder := touch("Synthetic Show/theme-music/Opening.mp3")
	album := touch("Album/theme.mp3")
	touch("Album/Other Track.mp3")
	notAudio := touch("Synthetic Show/theme.txt")
	for path, want := range map[string]bool{main: false, theme: true, upper: true, folder: true, album: false, notAudio: false} {
		if got := isExtraPath(root, path); got != want {
			t.Errorf("isExtraPath(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestExtraParentMediaIDLinksBareThemeMP3(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "Synthetic Show")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(dir, "Synthetic Show.mkv")
	theme := filepath.Join(dir, "theme.mp3")
	if err := os.WriteFile(main, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(theme, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	byDir := map[string][]store.MediaID{
		filepath.Clean(dir): {"media-show"},
	}
	if got := extraParentMediaID(root, theme, byDir, nil); got != "media-show" {
		t.Fatalf("extraParentMediaID(theme.mp3) = %q, want media-show", got)
	}
}
