package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestSubscriptionSettingsDefaultsAndPatch(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)

	got, err := st.SubscriptionSettings(ctx)
	if err != nil {
		t.Fatalf("SubscriptionSettings default: %v", err)
	}
	if got.DefaultDownloadPolicy != store.DownloadPolicyLatest || got.DefaultDownloadLatestN != 3 || !got.ViewerFollowAllowed {
		t.Fatalf("defaults = %+v, want latest/3/true", got)
	}

	policy := store.DownloadPolicyNewOnly
	latestN := 5
	allow := false
	updated, err := st.SetSubscriptionSettings(ctx, store.SubscriptionSettingsPatch{
		DefaultDownloadPolicy:  &policy,
		DefaultDownloadLatestN: &latestN,
		ViewerFollowAllowed:    &allow,
	}, now)
	if err != nil {
		t.Fatalf("SetSubscriptionSettings: %v", err)
	}
	if updated.DefaultDownloadPolicy != store.DownloadPolicyNewOnly || updated.DefaultDownloadLatestN != 5 || updated.ViewerFollowAllowed {
		t.Fatalf("updated = %+v, want new-only/5/false", updated)
	}

	badPolicy := store.DownloadPolicy("bogus")
	if _, err := st.SetSubscriptionSettings(ctx, store.SubscriptionSettingsPatch{DefaultDownloadPolicy: &badPolicy}, now); err == nil {
		t.Fatal("expected error for unsupported download policy")
	}
	badN := 0
	if _, err := st.SetSubscriptionSettings(ctx, store.SubscriptionSettingsPatch{DefaultDownloadLatestN: &badN}, now); err == nil {
		t.Fatal("expected error for defaultDownloadLatestN=0")
	}
}

func TestSubscriptionFollowerCount(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)

	sub, err := st.AddSubscription(ctx, store.Subscription{
		LibraryID: "library-local",
		FeedURL:   "https://feeds.example.com/followers.xml",
		Root:      "/media/followers",
		Title:     "Followers Feed",
	}, now)
	if err != nil {
		t.Fatalf("AddSubscription: %v", err)
	}
	count, err := st.SubscriptionFollowerCount(ctx, sub.ID)
	if err != nil {
		t.Fatalf("SubscriptionFollowerCount initial: %v", err)
	}
	if count != 0 {
		t.Fatalf("initial follower count = %d, want 0", count)
	}

	p1, err := st.CreateProfile(ctx, "Alex", store.ProfileAdult, store.LibraryFilter{})
	if err != nil {
		t.Fatalf("CreateProfile Alex: %v", err)
	}
	p2, err := st.CreateProfile(ctx, "Sam", store.ProfileAdult, store.LibraryFilter{})
	if err != nil {
		t.Fatalf("CreateProfile Sam: %v", err)
	}
	if err := st.SetFollow(ctx, p1.ID, sub.ID, true, now); err != nil {
		t.Fatalf("SetFollow p1: %v", err)
	}
	if err := st.SetFollow(ctx, p2.ID, sub.ID, true, now); err != nil {
		t.Fatalf("SetFollow p2: %v", err)
	}
	count, err = st.SubscriptionFollowerCount(ctx, sub.ID)
	if err != nil {
		t.Fatalf("SubscriptionFollowerCount after follows: %v", err)
	}
	if count != 2 {
		t.Fatalf("follower count = %d, want 2", count)
	}
	if err := st.SetFollow(ctx, p1.ID, sub.ID, false, now); err != nil {
		t.Fatalf("unfollow p1: %v", err)
	}
	count, err = st.SubscriptionFollowerCount(ctx, sub.ID)
	if err != nil {
		t.Fatalf("SubscriptionFollowerCount after unfollow: %v", err)
	}
	if count != 1 {
		t.Fatalf("follower count after unfollow = %d, want 1", count)
	}
}
