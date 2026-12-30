package store_test

import (
	"testing"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestOriginLibraryIsolation(t *testing.T) {
	t.Parallel()
	s := storetest.Open(t)
	ctx := t.Context()
	l, err := s.CreateLibrary(ctx, "Satellite fixture", false, "", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutNodehostNode("node-test", "active", []byte(`{"BuildID":"approved"}`)); err != nil {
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
	if err := s.PublishOrigin(ctx, l.ID, "node-test", "approved", nil); err != nil {
		t.Fatal(err)
	}
	after, err := s.PrimaryMediaFile(ctx, local.ID, filter)
	if err != nil || after.Path != before.Path {
		t.Fatalf("local file affected: %v", err)
	}
}

func TestOriginBoundLifecycle(t *testing.T) {
	t.Parallel()
	s := storetest.Open(t)
	ctx := t.Context()
	l, err := s.CreateLibrary(ctx, "Origin lifecycle", false, "", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	const node = "origin-bound"
	if err = s.PutNodehostNode(node, "active", []byte(`{"BuildID":"approved"}`)); err != nil {
		t.Fatal(err)
	}
	if err = s.BindOrigin(ctx, l.ID, node, "confirmed"); err != nil {
		t.Fatal(err)
	}
	if err = s.PutNodehostNode(node, "active", []byte(`{"BuildID":"approved","renewed":true}`)); err != nil {
		t.Fatal(err)
	}
	item := store.ImportMediaFile{LibraryID: l.ID, Path: "origin://test.mp4", Title: "Fixture", Container: "mp4", Codec: "h264", Class: store.MediaClassVideo, ContentFingerprint: "origin-bound-file", Streams: []store.MediaFileStream{{Index: 0, Type: "video", Codec: "h264"}, {Index: 1, Type: "audio", Codec: "ac3", Channels: 6}}}
	events := func() []string {
		t.Helper()
		rows, e := s.ReadEventOutbox(ctx, 0, 100)
		if e != nil {
			t.Fatal(e)
		}
		var kinds []string
		for _, row := range rows {
			if row.Kind == store.MediaEventDeleted || row.Kind == store.MediaEventCreated || row.Kind == store.MediaEventUpdated {
				kinds = append(kinds, row.Kind)
			}
		}
		return kinds
	}
	if err = s.PublishOrigin(ctx, l.ID, node, "approved", []store.ImportMediaFile{item}); err != nil {
		t.Fatal(err)
	}
	tracks, err := s.MediaFileStreams(ctx, item.ContentFingerprint)
	if err != nil || len(tracks) != 2 || tracks[1].Codec != "ac3" || tracks[1].Channels != 6 {
		t.Fatalf("tracks %+v %v", tracks, err)
	}
	if got := events(); len(got) != 1 || got[0] != store.MediaEventCreated {
		t.Fatalf("create events %v", got)
	}
	if err = s.PublishOrigin(ctx, l.ID, node, "approved", []store.ImportMediaFile{item, {}}); err == nil {
		t.Fatal("bad second item committed")
	}
	if got := events(); len(got) != 1 {
		t.Fatalf("events escaped rollback %v", got)
	}
	item.Title = "Revised"
	if err = s.PublishOrigin(ctx, l.ID, node, "approved", []store.ImportMediaFile{item}); err != nil {
		t.Fatal(err)
	}
	if got := events(); len(got) != 2 || got[1] != store.MediaEventUpdated {
		t.Fatalf("update events %v", got)
	}
	if err = s.PutNodehostNode(node, "active", []byte(`{"BuildID":"new"}`)); err != nil {
		t.Fatal(err)
	}
	if err = s.PublishOrigin(ctx, l.ID, node, "approved", nil); err == nil {
		t.Fatal("superseded build published")
	}
	if err = s.PublishOrigin(ctx, l.ID, node, "new", []store.ImportMediaFile{item}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = s.PublishOrigin(ctx, l.ID, node, "new", nil); err != nil {
			t.Fatal(err)
		}
	}
	if got := events(); len(got) != 4 || got[3] != store.MediaEventDeleted {
		t.Fatalf("removal events %v", got)
	}
	if err = s.PutNodehostNode(node, "revoked", []byte(`{"BuildID":"approved"}`)); err != nil {
		t.Fatal(err)
	}
	if err = s.PublishOrigin(ctx, l.ID, node, "approved", nil); err == nil {
		t.Fatal("revoked node published")
	}
	if id, pin, e := s.OriginBinding(ctx, l.ID); e != nil || id != node || pin != "confirmed" {
		t.Fatalf("binding lost %q %q %v", id, pin, e)
	}
}
