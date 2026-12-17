package store_test

import (
	"testing"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestOriginLibraryIsolation(t *testing.T) {
	s := storetest.Open(t)
	ctx := t.Context()
	l, err := s.CreateLibrary(ctx, "Satellite fixture", false, "", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutNodehostNode("node-test", "active", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := s.BindOrigin(ctx, l.ID, "node-test", "fixture-pin"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetLibraryRoots(ctx, l.ID, []string{t.TempDir()}); err == nil {
		t.Fatal("local root attached")
	}
	if roots, err := s.LibraryRoots(ctx, l.ID); err != nil || len(roots) != 0 {
		t.Fatalf("roots changed: %v %v", roots, err)
	}
	local, _, err := s.ImportMediaFile(ctx, store.ImportMediaFile{LibraryID: l.ID, Path: "/local/sample.mp4", Title: "local", Container: "mp4", Codec: "h264", Class: store.MediaClassVideo, ContentFingerprint: "fixture-local"})
	if err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true}
	before, err := s.PrimaryMediaFile(ctx, local.ID, filter)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PublishOrigin(ctx, l.ID, "node-test", nil); err != nil {
		t.Fatal(err)
	}
	after, err := s.PrimaryMediaFile(ctx, local.ID, filter)
	if err != nil || after.Path != before.Path {
		t.Fatalf("local file affected: %v", err)
	}
}
