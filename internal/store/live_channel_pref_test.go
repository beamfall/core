package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestLiveChannelPrefsAreStoredPerProfile(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	t0 := time.UnixMilli(1_800_000_000_000)
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), nil)
	ten := storedLiveSourceID(t, st, liveTestLibrary, "k10")
	two := storedLiveSourceID(t, st, liveTestLibrary, "k2")
	yes, no := true, false

	if err := st.SetLiveChannelPref(ctx, "profile-default", ten, LiveChannelPrefPatch{Favorite: &yes}, allLibraries, t0); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLiveChannelPref(ctx, "profile-default", two, LiveChannelPrefPatch{Hidden: &yes}, allLibraries, t0); err != nil {
		t.Fatal(err)
	}
	prefs, err := st.LiveChannelPrefs(ctx, "profile-default", allLibraries)
	if err != nil || len(prefs) != 2 {
		t.Fatalf("prefs = %+v, %v", prefs, err)
	}
	for _, pref := range prefs {
		if pref.MediaID == ten && (!pref.Favorite || pref.Hidden) || pref.MediaID == two && (pref.Favorite || !pref.Hidden) {
			t.Fatalf("pref = %+v", pref)
		}
	}
	if other, err := st.LiveChannelPrefs(ctx, "profile-other", allLibraries); err != nil || len(other) != 0 {
		t.Fatalf("another profile sees %+v, %v", other, err)
	}

	// Flags return to default: the row goes away.
	if err := st.SetLiveChannelPref(ctx, "profile-default", ten, LiveChannelPrefPatch{Favorite: &no}, allLibraries, t0); err != nil {
		t.Fatal(err)
	}
	if prefs, _ := st.LiveChannelPrefs(ctx, "profile-default", allLibraries); len(prefs) != 1 || prefs[0].MediaID != two {
		t.Fatalf("after unstar = %+v", prefs)
	}
}

func TestReorderLiveChannelsPlacesAndClears(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	t0 := time.UnixMilli(1_800_000_000_000)
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), nil)
	ten := storedLiveSourceID(t, st, liveTestLibrary, "k10")
	two := storedLiveSourceID(t, st, liveTestLibrary, "k2")
	yes := true

	if err := st.ReorderLiveChannels(ctx, "profile-default", []MediaID{ten, two}, allLibraries, t0); err != nil {
		t.Fatal(err)
	}
	order := func() []MediaID {
		prefs, err := st.LiveChannelPrefs(ctx, "profile-default", allLibraries)
		if err != nil {
			t.Fatal(err)
		}
		var ids []MediaID
		for _, p := range prefs {
			if p.Position != nil {
				ids = append(ids, p.MediaID)
			}
		}
		return ids
	}
	if got := order(); !slices.Equal(got, []MediaID{ten, two}) {
		t.Fatalf("order = %v", got)
	}
	if err := st.SetLiveChannelPref(ctx, "profile-default", two, LiveChannelPrefPatch{Favorite: &yes}, allLibraries, t0); err != nil {
		t.Fatal(err)
	}
	// A new order keeps the star on the channel it drops from the order.
	if err := st.ReorderLiveChannels(ctx, "profile-default", []MediaID{ten}, allLibraries, t0); err != nil {
		t.Fatal(err)
	}
	prefs, _ := st.LiveChannelPrefs(ctx, "profile-default", allLibraries)
	if len(prefs) != 2 || prefs[0].MediaID != ten || prefs[1].MediaID != two || !prefs[1].Favorite || prefs[1].Position != nil {
		t.Fatalf("after reorder = %+v", prefs)
	}
	if err := st.ReorderLiveChannels(ctx, "profile-default", []MediaID{ten, ten}, allLibraries, t0); err == nil {
		t.Fatal("a repeated channel was accepted")
	}
}

func TestLiveChannelPrefsRefuseNonLiveAndHiddenMedia(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	yes := true
	ingestLive(t, st, liveTestHiddenLibrary, liveTestLineup()[:1], nil)
	hidden := storedLiveSourceID(t, st, liveTestHiddenLibrary, "k10")

	err := st.SetLiveChannelPref(ctx, "profile-default", "media-alpha", LiveChannelPrefPatch{Favorite: &yes}, allLibraries, time.Now())
	if !errors.Is(err, ErrLiveSourceNotFound) {
		t.Fatalf("non-live media: %v", err)
	}
	err = st.SetLiveChannelPref(ctx, "profile-default", hidden, LiveChannelPrefPatch{Favorite: &yes}, LibraryFilter{}, time.Now())
	if !errors.Is(err, ErrLiveSourceNotFound) {
		t.Fatalf("hidden library: %v", err)
	}
}
