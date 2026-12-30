package store

import (
	"context"
	"testing"
	"time"
)

func TestPreviewMediaStaysOutOfListingsAndExpires(t *testing.T) {
	t.Parallel()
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
