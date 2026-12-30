package store

import (
	"errors"
	"testing"
	"time"
)

func TestFeedSettingsDefaultsAndRoundTrip(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	now := time.Unix(1700, 0).UTC()

	got, err := st.FeedSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := SubscriptionPolicy{Policy: DownloadPolicyLatest, LatestN: DefaultDownloadLatestN}
	if !got.ViewerFollowAllowed || got.DefaultPolicy != want {
		t.Fatalf("default FeedSettings = %+v, want follow allowed and %+v", got, want)
	}

	off := false
	policy := SubscriptionPolicy{Policy: DownloadPolicyNewOnly, LatestN: 7}
	got, err = st.SetFeedSettings(ctx, FeedSettingsPatch{ViewerFollowAllowed: &off, DefaultPolicy: &policy}, now)
	if err != nil {
		t.Fatal(err)
	}
	if got.ViewerFollowAllowed || got.DefaultPolicy != policy {
		t.Fatalf("FeedSettings after set = %+v", got)
	}

	on := true
	got, err = st.SetFeedSettings(ctx, FeedSettingsPatch{ViewerFollowAllowed: &on}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !got.ViewerFollowAllowed || got.DefaultPolicy != policy {
		t.Fatalf("partial patch changed the policy: %+v", got)
	}
}

func TestSetFeedSettingsRefusesInvalidDefaults(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	for _, policy := range []SubscriptionPolicy{
		{Policy: DownloadPolicyEverything, LatestN: 3},
		{Policy: "sometimes", LatestN: 3},
		{Policy: DownloadPolicyLatest, LatestN: 0},
		{Policy: DownloadPolicyLatest, LatestN: MaxFeedDefaultLatestN + 1},
	} {
		_, err := st.SetFeedSettings(ctx, FeedSettingsPatch{DefaultPolicy: &policy}, time.Unix(1, 0))
		var validation ValidationError
		if !errors.As(err, &validation) {
			t.Fatalf("SetFeedSettings(%+v) = %v, want ValidationError", policy, err)
		}
	}
}

func TestSubscriptionFollowerCounts(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	filter := LibraryFilter{AllowedIDs: []LibraryID{"library-local"}}
	sub, _ := subscriptionRetentionFixture(t, st, RetentionDeleteAfterPlayed, nil, 1)
	counts, err := st.SubscriptionFollowerCounts(ctx)
	if err != nil || len(counts) != 0 {
		t.Fatalf("counts before follow = %v, %v; want empty", counts, err)
	}
	second, err := st.CreateProfile(ctx, "Counted Follower", ProfileAdult, filter)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []ProfileID{"profile-default", second.ID} {
		if err := st.SetFollow(ctx, id, sub.ID, true, sub.AddedAt); err != nil {
			t.Fatal(err)
		}
	}
	counts, err = st.SubscriptionFollowerCounts(ctx)
	if err != nil || counts[sub.ID] != 2 {
		t.Fatalf("counts after two follows = %v, %v; want 2", counts, err)
	}
}
