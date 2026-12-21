package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPreviewMediaStaysOutOfListingsAndExpires(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	filter := LibraryFilter{AllLibraries: true, Revealed: true}
	const feedURL = "https://example.test/feed.xml"
	mediaID, _, err := st.RegisterProvisionalMedia(ctx, ProvisionalMedia{
		LibraryID: "library-local", GUID: PreviewStreamKey(feedURL, "guid-1"), Title: "Zyxwvu Preview Needle",
		TeePath: "/tmp/preview-needle.partial", Class: MediaClassAudio,
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := PreviewMediaID("library-local", feedURL, "guid-1"); mediaID != want {
		t.Fatalf("media id = %s, want %s", mediaID, want)
	}
	if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
		ProfileID: "profile-default", MediaID: mediaID, PositionSeconds: 9, DurationSeconds: 60,
	}, false, ResumePolicy{Class: MediaClassAudio, Override: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}

	absent := func(stage string) {
		t.Helper()
		browse, err := st.LibraryBrowse(ctx, filter, LibraryBrowseQuery{LibraryID: "library-local", ProfileID: "profile-default", Limit: 500})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range browse.Items {
			if item.ID == mediaID {
				t.Fatalf("%s: preview in library browse", stage)
			}
		}
		found, err := st.SearchMedia(ctx, filter, "Zyxwvu", 20)
		if err != nil || len(found) != 0 {
			t.Fatalf("%s: search = %+v, %v", stage, found, err)
		}
		for _, kind := range []string{"continue-watching", "all-items", "recently-added"} {
			items, err := st.SourceItems(ctx, filter, SourceQuery{Kind: kind, ProfileID: "profile-default", Limit: 500})
			if err != nil {
				t.Fatalf("%s source: %v", kind, err)
			}
			for _, item := range items {
				if item.ID == mediaID {
					t.Fatalf("%s: preview in %s source", stage, kind)
				}
			}
		}
	}
	absent("registered")
	if _, err := st.Media(ctx, mediaID, filter); err != nil {
		t.Fatalf("preview not addressable for playback: %v", err)
	}

	// Not yet expired: a recent preview survives the sweep.
	now := time.Now().UTC()
	if n, err := st.TrashExpiredPreviewMedia(ctx, now.Add(-PreviewMediaTTL), now); err != nil || n != 0 {
		t.Fatalf("early sweep trashed %d, %v", n, err)
	}
	// Past the TTL it moves to the recoverable trash.
	if n, err := st.TrashExpiredPreviewMedia(ctx, now.Add(time.Hour), now); err != nil || n != 1 {
		t.Fatalf("expiry sweep trashed %d, %v; want 1", n, err)
	}
	if _, err := st.Media(ctx, mediaID, filter); err == nil {
		t.Fatal("expired preview still resolves")
	}
	absent("expired")
}

func boolPtr(v bool) *bool { return &v }

type previewKeeperTest struct {
	fail     bool
	retained int
	prunes   int
	pruneErr error
}

func (k *previewKeeperTest) RetainPreview(ProfileID, MediaID) error {
	if k.fail {
		return ErrQueueMediaNotFound
	}
	k.retained++
	return nil
}
func (k *previewKeeperTest) ReleasePreview(MediaID)               { k.retained-- }
func (k *previewKeeperTest) PrunePreviews(map[MediaID]bool) error { k.prunes++; return k.pruneErr }

func TestPreviewQueueCommitAndDuplicateRemoval(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	id, _, err := st.RegisterProvisionalMedia(ctx, ProvisionalMedia{LibraryID: "library-local", GUID: PreviewStreamKey("https://example.org/feed", "item"), Title: "Preview", TeePath: "/tmp/preview-queue.partial", Class: MediaClassAudio})
	if err != nil {
		t.Fatal(err)
	}
	keeper := &previewKeeperTest{fail: true}
	if err := st.SetQueuePreviewKeeper(ctx, keeper); err != nil {
		t.Fatal(err)
	}
	auth := QueueWriteAuthorization{ProfileID: "profile-default", SessionID: "session-revealed", Filter: LibraryFilter{AllLibraries: true, Revealed: true}, Now: time.Now, ResolveCertification: testQueueCertification}
	add := func() (PlayQueue, error) { return st.QueueAddMany(ctx, auth, []MediaID{id}, QueueEnd) }
	if _, err := add(); err != ErrQueueMediaNotFound || st.PreviewQueued(ctx, auth.ProfileID, id) {
		t.Fatalf("queue committed without a source: %v", err)
	}
	keeper.fail = false
	if _, err := add(); err != nil {
		t.Fatal(err)
	}
	q, err := add()
	if err != nil || len(q.Entries) != 2 || keeper.retained != 1 {
		t.Fatalf("duplicate: %v %d %d", err, len(q.Entries), keeper.retained)
	}
	if err := st.QueueRemoveEntry(ctx, auth.ProfileID, q.Entries[0].ID, auth.Filter); err != nil || keeper.retained != 1 {
		t.Fatalf("first removal: %v %d", err, keeper.retained)
	}
	if err := st.QueueClear(ctx, auth.ProfileID, auth.Filter); err != nil || keeper.retained != 0 {
		t.Fatalf("last removal: %v %d", err, keeper.retained)
	}
}

func TestPreviewQueuePrivacyCleanupRetriesAfterEventsCommitted(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	keeper := &previewKeeperTest{}
	if err := st.SetQueuePreviewKeeper(ctx, keeper); err != nil {
		t.Fatal(err)
	}
	activity := ActivityEntry{OperationID: "preview-cleanup-retry", OccurredAt: time.Unix(101, 0).UTC(), Action: ActivityMyDataDelete, ProfileID: "profile-default", TargetType: "all"}
	run := func() error {
		_, err := st.DeleteMyEngagementAudited(ctx, activity.ProfileID, MyDataDeleteAll, "", LibraryFilter{AllLibraries: true, Revealed: true}, activity, nil)
		return err
	}
	keeper.pruneErr = errors.New("injected cleanup failure")
	if err := run(); !errors.Is(err, keeper.pruneErr) {
		t.Fatalf("first cleanup: %v", err)
	}
	before := keeper.prunes
	keeper.pruneErr = nil
	if err := run(); err != nil || keeper.prunes <= before {
		t.Fatalf("cleanup retry: calls %d -> %d, err %v", before, keeper.prunes, err)
	}
}
