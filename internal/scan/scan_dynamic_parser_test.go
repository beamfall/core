package scan

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

type dynamicTitleParser struct {
	prefix string
}

func (p dynamicTitleParser) Parse(path string, _ ParseProbe) (ParsedMedia, bool) {
	return ParsedMedia{
		Title: p.prefix + ":" + filepath.Base(path),
		Class: "video",
	}, true
}

type fallbackDirParser struct {
	calls       int
	singleCalls int
	handled     bool
}

func (p *fallbackDirParser) Parse(path string, _ ParseProbe) (ParsedMedia, bool) {
	p.singleCalls++
	return ParsedMedia{
		Title: "fallback:" + filepath.Base(path),
		Class: "audio",
	}, true
}

func (p *fallbackDirParser) ParseDirectory(dir string, probes map[string]ParseProbe, _ bool) (map[string]ParsedMedia, string, bool) {
	p.calls++
	if !p.handled {
		return nil, "", false
	}
	out := make(map[string]ParsedMedia, len(probes))
	i := 1
	for path := range probes {
		out[path] = ParsedMedia{
			Title: "dir:" + filepath.Base(dir),
			Class: "audio",
		}
		i++
	}
	return out, "", true
}

func TestDynamicParserLookupLibraryScopedAndHotReload(t *testing.T) {
	t.Cleanup(func() { SetDynamicParserLookup(nil) })

	ctx := context.Background()
	st := storetest.Open(t)
	rootA := t.TempDir()
	rootB := t.TempDir()
	writeScanFile(t, rootA, "alpha.mkv", []byte("alpha-bytes"))
	writeScanFile(t, rootB, "beta.mkv", []byte("beta-bytes"))

	pluginID := "wasm-parser"
	libA, err := st.CreateLibrary(ctx, "Lib A", false, pluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	libB, err := st.CreateLibrary(ctx, "Lib B", false, pluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}

	var seenLibs []store.LibraryID
	version := "v1"
	SetDynamicParserLookup(func(pid string, libraryID store.LibraryID) (FilenameParser, bool) {
		if pid != pluginID {
			return nil, false
		}
		seenLibs = append(seenLibs, libraryID)
		return dynamicTitleParser{prefix: version + ":" + string(libraryID)}, true
	})

	// nil static parsers map proves dynamic lookup works without boot-time snapshot.
	if _, err := Scan(ctx, st, nil, nil, nil, nil, nil, Request{LibraryID: libA.ID, Root: rootA}); err != nil {
		t.Fatalf("Scan libA: %v", err)
	}
	version = "v2"
	if _, err := Scan(ctx, st, nil, nil, nil, nil, nil, Request{LibraryID: libB.ID, Root: rootB}); err != nil {
		t.Fatalf("Scan libB: %v", err)
	}

	if len(seenLibs) != 2 || seenLibs[0] != libA.ID || seenLibs[1] != libB.ID {
		t.Fatalf("seenLibs = %v, want [%s %s]", seenLibs, libA.ID, libB.ID)
	}
	itemsA, err := st.SourceItems(ctx, store.LibraryFilter{AllowedIDs: []store.LibraryID{libA.ID}}, store.SourceQuery{Kind: "recently-added"})
	if err != nil {
		t.Fatal(err)
	}
	if len(itemsA) != 1 || itemsA[0].Title != "v1:"+string(libA.ID)+":alpha.mkv" {
		t.Fatalf("libA items = %+v", itemsA)
	}
	itemsB, err := st.SourceItems(ctx, store.LibraryFilter{AllowedIDs: []store.LibraryID{libB.ID}}, store.SourceQuery{Kind: "recently-added"})
	if err != nil {
		t.Fatal(err)
	}
	if len(itemsB) != 1 || itemsB[0].Title != "v2:"+string(libB.ID)+":beta.mkv" {
		t.Fatalf("libB items = %+v", itemsB)
	}
}

func TestDynamicDirectoryParserFallbackWhenUnhandled(t *testing.T) {
	t.Cleanup(func() { SetDynamicParserLookup(nil) })

	ctx := context.Background()
	st := storetest.Open(t)
	root := t.TempDir()
	writeScanFile(t, root, "album/track1.mp3", []byte("t1-bytes"))
	writeScanFile(t, root, "album/track2.mp3", []byte("t2-bytes"))

	pluginID := "wasm-dir"
	lib, err := st.CreateLibrary(ctx, "Dir Lib", false, pluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	dp := &fallbackDirParser{handled: false}
	SetDynamicParserLookup(func(pid string, _ store.LibraryID) (FilenameParser, bool) {
		if pid == pluginID {
			return dp, true
		}
		return nil, false
	})

	if _, err := Scan(ctx, st, nil, nil, nil, nil, nil, Request{LibraryID: lib.ID, Root: root}); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if dp.calls != 1 || dp.singleCalls != 2 {
		t.Fatalf("batch calls = %d, single calls = %d, want 1 and 2", dp.calls, dp.singleCalls)
	}
	items, err := st.SourceItems(ctx, store.LibraryFilter{AllowedIDs: []store.LibraryID{lib.ID}}, store.SourceQuery{Kind: "recently-added"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 standalone items on handled=false fallback, got %d (%+v)", len(items), items)
	}
}

func TestDynamicDirectoryParserSkipsSingleFileParseOnBatchHit(t *testing.T) {
	t.Cleanup(func() { SetDynamicParserLookup(nil) })

	ctx := context.Background()
	st := storetest.Open(t)
	root := t.TempDir()
	writeScanFile(t, root, "album/track1.mp3", []byte("t1-bytes"))
	writeScanFile(t, root, "album/track2.mp3", []byte("t2-bytes"))
	writeScanFile(t, root, "album/track3.mp3", []byte("t3-bytes"))

	pluginID := "wasm-dir-batch"
	lib, err := st.CreateLibrary(ctx, "Batch Dir Lib", false, pluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	dp := &fallbackDirParser{handled: true}
	SetDynamicParserLookup(func(pid string, _ store.LibraryID) (FilenameParser, bool) {
		if pid == pluginID {
			return dp, true
		}
		return nil, false
	})

	if _, err := Scan(ctx, st, nil, nil, nil, nil, nil, Request{LibraryID: lib.ID, Root: root}); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if dp.calls != 1 {
		t.Fatalf("ParseDirectory calls = %d, want 1", dp.calls)
	}
	if dp.singleCalls != 0 {
		t.Fatalf("single-file Parse calls = %d, want 0 when ParseDirectory handled the folder", dp.singleCalls)
	}
}

type mediaAndImageDirParser struct {
	batchCalls int
	imageCalls int
}

func (p *mediaAndImageDirParser) Parse(path string, _ ParseProbe) (ParsedMedia, bool) {
	if imageClassForPath(path) {
		p.imageCalls++
		return ParsedMedia{Title: "photo:" + filepath.Base(path), Class: "image"}, true
	}
	return ParsedMedia{Title: "fallback:" + filepath.Base(path), Class: "video"}, true
}

func (p *mediaAndImageDirParser) ParseDirectory(dir string, probes map[string]ParseProbe, _ bool) (map[string]ParsedMedia, string, bool) {
	p.batchCalls++
	out := make(map[string]ParsedMedia, len(probes))
	i := 1
	for path := range probes {
		out[path] = ParsedMedia{
			Title:     "batch:" + filepath.Base(dir),
			Class:     "video",
			Index:     i,
			PartGroup: filepath.Clean(dir),
		}
		i++
	}
	return out, "", true
}

func TestDynamicDirectoryParserPreservesPerFileImageParsing(t *testing.T) {
	t.Run("video", func(t *testing.T) { checkBatchImage(t, nil) })
	t.Run("audio parts", func(t *testing.T) { checkBatchImage(t, taggedPartsProber{}) })
}

func checkBatchImage(t *testing.T, prober Prober) {
	t.Cleanup(func() { SetDynamicParserLookup(nil) })

	ctx := context.Background()
	st := storetest.Open(t)
	root := t.TempDir()
	writeScanFile(t, root, "mixed/clip1.mkv", []byte("v1-bytes"))
	writeScanFile(t, root, "mixed/clip2.mkv", []byte("v2-bytes"))
	writeScanFile(t, root, "mixed/photo1.jpg", []byte("img-bytes"))

	pluginID := "wasm-mixed-dir"
	lib, err := st.CreateLibrary(ctx, "Mixed Dir Lib", false, pluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	dp := &mediaAndImageDirParser{}
	SetDynamicParserLookup(func(pid string, _ store.LibraryID) (FilenameParser, bool) {
		if pid == pluginID {
			return dp, true
		}
		return nil, false
	})

	if _, err := Scan(ctx, st, prober, nil, nil, nil, nil, Request{LibraryID: lib.ID, Root: root}); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if dp.batchCalls != 1 {
		t.Fatalf("ParseDirectory calls = %d, want 1", dp.batchCalls)
	}
	if dp.imageCalls != 1 {
		t.Fatalf("image calls = %d, want 1", dp.imageCalls)
	}
	items, err := st.SourceItems(ctx, store.LibraryFilter{AllowedIDs: []store.LibraryID{lib.ID}}, store.SourceQuery{Kind: "recently-added"})
	if err != nil {
		t.Fatal(err)
	}
	foundImageTitle := false
	for _, it := range items {
		if it.Title == "photo:photo1.jpg" {
			foundImageTitle = true
		}
	}
	if !foundImageTitle {
		t.Fatalf("expected photo:photo1.jpg parsed title in %+v", items)
	}
}
