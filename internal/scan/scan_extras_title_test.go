package scan

import (
	"path/filepath"
	"testing"
)

// TestExtraDisplayTitle (CORE-3084): trailing Extra filename suffixes are
// stripped from the display title, while bare suffixes, normal files, and
// unsuffixed files inside an Extras folder keep their titles unchanged.
func TestExtraDisplayTitle(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "mnt", "media")
	cases := []struct {
		name  string
		path  string
		title string
		want  string
	}{
		{
			name:  "trailer suffix stripped",
			path:  filepath.Join(root, "Movies", "X", "Synthetic Film Two Trailer-trailer.mkv"),
			title: "Synthetic Film Two Trailer-trailer",
			want:  "Synthetic Film Two Trailer",
		},
		{
			name:  "featurette suffix case-insensitive",
			path:  filepath.Join(root, "Movies", "X", "Film-Featurette.mkv"),
			title: "Film-Featurette",
			want:  "Film",
		},
		{
			name:  "behindthescenes suffix stripped",
			path:  filepath.Join(root, "Movies", "X", "Film-behindthescenes.mkv"),
			title: "Film-behindthescenes",
			want:  "Film",
		},
		{
			name:  "bare suffix unchanged",
			path:  filepath.Join(root, "Movies", "X", "-trailer.mkv"),
			title: "-trailer",
			want:  "-trailer",
		},
		{
			name:  "normal file unchanged",
			path:  filepath.Join(root, "Movies", "X", "Film.mkv"),
			title: "Film",
			want:  "Film",
		},
		{
			name:  "Extras folder without suffix unchanged",
			path:  filepath.Join(root, "Movies", "X", "Extras", "Making Of.mkv"),
			title: "Making Of",
			want:  "Making Of",
		},
	}
	for _, tc := range cases {
		if got := extraDisplayTitle(root, tc.path, tc.title); got != tc.want {
			t.Errorf("%s: extraDisplayTitle(%q, %q, %q) = %q, want %q", tc.name, root, tc.path, tc.title, got, tc.want)
		}
	}
}
