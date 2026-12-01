package scan

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestRescanKeepsOperatorCombinedAndReorderedParts: Parts an operator combined
// and reordered (CORE-3137) are pinned, so neither a fast-path nor a full
// rescan regroups them or resets their order.
func TestRescanKeepsOperatorCombinedAndReorderedParts(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	p1 := writeScanFile(t, root, "Author/BookOne/01 - Opening.mp3", []byte("disc-one"))
	p2 := writeScanFile(t, root, "Author/BookTwo/01 - Ending.mp3", []byte("disc-two"))

	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "Audio", false, "ord", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllowedIDs: []store.LibraryID{lib.ID}}
	prober := &pathProber{probes: map[string]ffmpeg.Probe{
		p1: {Container: "mp3", AudioCodec: "mp3", DurationSeconds: 120},
		p2: {Container: "mp3", AudioCodec: "mp3", DurationSeconds: 180},
	}}
	parsers := map[string]FilenameParser{"ord": ordinalParser{}}
	scanOnce := func() {
		t.Helper()
		if _, err := Scan(ctx, st, prober, nil, parsers, nil, nil, Request{LibraryID: lib.ID, Root: root}); err != nil {
			t.Fatalf("Scan: %v", err)
		}
	}
	res, err := Scan(ctx, st, prober, nil, parsers, nil, nil, Request{LibraryID: lib.ID, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]store.MediaID{}
	for _, f := range res.Files {
		ids[f.Path] = f.MediaID
	}
	target, source := ids[p1], ids[p2]
	if target == "" || source == "" || target == source {
		t.Fatalf("expected two Media, got %v", ids)
	}
	if _, err := st.CombineMedia(ctx, target, []store.MediaID{source}, filter, time.Now()); err != nil {
		t.Fatal(err)
	}
	order := func() []string {
		t.Helper()
		files, err := st.MediaFilesForMedia(ctx, target, filter)
		if err != nil {
			t.Fatal(err)
		}
		byOrdinal := map[int]string{}
		for _, f := range files {
			byOrdinal[f.PartOrdinal] = f.Path
		}
		return []string{byOrdinal[0], byOrdinal[1]}
	}
	first := order()
	if first[0] != p1 || first[1] != p2 {
		t.Fatalf("combined order = %v", first)
	}
	fps := map[string]string{}
	files, err := st.MediaFilesForMedia(ctx, target, filter)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		fps[f.Path] = f.ContentFingerprint
	}
	if _, err := st.ReorderParts(ctx, target, []string{fps[p2], fps[p1]}, filter, time.Now()); err != nil {
		t.Fatal(err)
	}

	scanOnce() // unchanged files: fast path
	if got := order(); got[0] != p2 || got[1] != p1 {
		t.Fatalf("order after fast rescan = %v, want [%s %s]", got, p2, p1)
	}
	earlier := time.Now().Add(-time.Hour)
	if err := os.Chtimes(p1, earlier, earlier); err != nil {
		t.Fatal(err)
	}
	scanOnce() // touched file: full import path
	if got := order(); got[0] != p2 || got[1] != p1 {
		t.Fatalf("order after full rescan = %v, want [%s %s]", got, p2, p1)
	}
	if _, err := st.Media(ctx, source, filter); err == nil {
		t.Fatal("combined source Media came back live after rescan")
	}
}
