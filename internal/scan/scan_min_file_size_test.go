package scan

import (
	"context"
	"slices"
	"testing"

	"github.com/beamfall/core/internal/store/storetest"
)

// CORE-0619: a Library's minimum file size keeps smaller files out of the
// index, whatever their class; the default of 0 changes nothing.
func TestScanHonoursLibraryMinFileSize(t *testing.T) {
	for _, tc := range []struct {
		name string
		min  int64
		drop int
		want func(small, big string) []string
	}{
		{"default keeps everything", 0, 0, func(small, big string) []string { return []string{big, small} }},
		{"minimum drops the small file", 1024, 1, func(_, big string) []string { return []string{big} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			big := writeScanFile(t, root, "Film/Film.mp4", make([]byte, 4096))
			small := writeScanFile(t, root, "Music/Track.mp3", []byte("short audio"))
			st := storetest.Open(t)
			lib, err := st.CreateLibrary(context.Background(), "Mixed", false, "", "profile-default")
			if err != nil {
				t.Fatalf("CreateLibrary: %v", err)
			}
			if err := st.SetLibraryMinFileSize(context.Background(), lib.ID, tc.min); err != nil {
				t.Fatalf("SetLibraryMinFileSize: %v", err)
			}
			result, err := ScanWithWorkerGovernor(context.Background(), st, nil, nil, nil, nil, nil, nil, nil, nil, Request{LibraryID: lib.ID, Root: root})
			if err != nil {
				t.Fatalf("scan: %v", err)
			}
			got := importedPaths(result)
			want := tc.want(small, big)
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) || result.FilesDropped != tc.drop {
				t.Fatalf("imported %q dropped %d, want %q dropped %d", got, result.FilesDropped, want, tc.drop)
			}
		})
	}
}
