package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestClientPrefsRoundTrip(t *testing.T) {
	store := openSeeded(t)
	ctx := context.Background()
	now := time.Date(2026, 6, 11, 12, 0, 0, 0, time.UTC)

	if err := store.SetClientPref(ctx, "profile-default", "web.subtitle-style", `{"size":"large"}`, now); err != nil {
		t.Fatalf("SetClientPref returned error: %v", err)
	}
	if err := store.SetClientPref(ctx, "profile-default", "tv.theme", "dark", now.Add(time.Minute)); err != nil {
		t.Fatalf("SetClientPref returned error: %v", err)
	}

	prefs, err := store.ClientPrefs(ctx, "profile-default")
	if err != nil {
		t.Fatalf("ClientPrefs returned error: %v", err)
	}
	if len(prefs) != 2 {
		t.Fatalf("len(prefs) = %d, want 2", len(prefs))
	}
	// Ordered by key.
	if prefs[0].Key != "tv.theme" || prefs[0].Value != "dark" {
		t.Fatalf("prefs[0] = %+v", prefs[0])
	}
	if prefs[1].Key != "web.subtitle-style" || prefs[1].Value != `{"size":"large"}` {
		t.Fatalf("prefs[1] = %+v", prefs[1])
	}
	if !prefs[0].UpdatedAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("prefs[0].UpdatedAt = %v", prefs[0].UpdatedAt)
	}
}

func TestClientPrefUpsertAndDelete(t *testing.T) {
	store := openSeeded(t)
	ctx := context.Background()
	now := time.Date(2026, 6, 11, 12, 0, 0, 0, time.UTC)

	if err := store.SetClientPref(ctx, "profile-default", "web.theme", "light", now); err != nil {
		t.Fatal(err)
	}
	if err := store.SetClientPref(ctx, "profile-default", "web.theme", "dark", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	prefs, err := store.ClientPrefs(ctx, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if len(prefs) != 1 || prefs[0].Value != "dark" || !prefs[0].UpdatedAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("after upsert prefs = %+v", prefs)
	}

	// Empty value deletes — clients reset to their own defaults.
	if err := store.SetClientPref(ctx, "profile-default", "web.theme", "", now); err != nil {
		t.Fatal(err)
	}
	prefs, err = store.ClientPrefs(ctx, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if len(prefs) != 0 {
		t.Fatalf("after delete prefs = %+v", prefs)
	}
}

func TestClientPrefsAreScopedPerProfile(t *testing.T) {
	store := openSeeded(t)
	ctx := context.Background()
	now := time.Date(2026, 6, 11, 12, 0, 0, 0, time.UTC)

	if err := store.SetClientPref(ctx, "profile-default", "web.theme", "dark", now); err != nil {
		t.Fatal(err)
	}
	prefs, err := store.ClientPrefs(ctx, "profile-managed")
	if err != nil {
		t.Fatal(err)
	}
	if len(prefs) != 0 {
		t.Fatalf("other profile sees prefs = %+v", prefs)
	}
}

func TestSetClientPrefValidation(t *testing.T) {
	store := openSeeded(t)
	ctx := context.Background()
	now := time.Date(2026, 6, 11, 12, 0, 0, 0, time.UTC)

	cases := map[string]struct {
		profile ProfileID
		key     string
		value   string
	}{
		"missing profile":  {"", "web.theme", "dark"},
		"unknown profile":  {"profile-ghost", "web.theme", "dark"},
		"empty key":        {"profile-default", "", "dark"},
		"unnamespaced key": {"profile-default", "theme", "dark"},
		"dot-prefixed key": {"profile-default", ".theme", "dark"},
		"oversized key":    {"profile-default", "web." + strings.Repeat("k", 200), "dark"},
		"oversized value":  {"profile-default", "web.theme", strings.Repeat("v", 5000)},
	}
	for name, tc := range cases {
		if err := store.SetClientPref(ctx, tc.profile, tc.key, tc.value, now); err == nil {
			t.Errorf("%s: SetClientPref accepted", name)
		}
	}
}

// CORE-3670: the per-container skip offsets are ordinary per-Profile prefs, so
// one Profile never reads or overwrites another's, and a long Entity id still
// fits the key limit the web client guards.
func TestContainerSkipPrefsAreScopedPerProfile(t *testing.T) {
	store := openSeeded(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	first := "playback.skip-first.container.entity%2F1"
	last := "playback.skip-last.container.entity%2F1"

	for key, value := range map[string]string{first: "30", last: "15"} {
		if err := store.SetClientPref(ctx, "profile-default", key, value, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetClientPref(ctx, "profile-managed", first, "5", now); err != nil {
		t.Fatal(err)
	}
	owner, err := store.ClientPrefs(ctx, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if len(owner) != 2 || owner[0].Key != first || owner[0].Value != "30" || owner[1].Value != "15" {
		t.Fatalf("owner prefs = %+v", owner)
	}
	other, err := store.ClientPrefs(ctx, "profile-managed")
	if err != nil {
		t.Fatal(err)
	}
	if len(other) != 1 || other[0].Value != "5" {
		t.Fatalf("other profile prefs = %+v", other)
	}
}

// CORE-3012: per-book speed is an ordinary per-Profile pref keyed by Media ID
// (playback.speed.media.<id>). Every session of the Profile reads the same
// value, another Media keeps the Profile default, and another Profile neither
// reads nor overwrites it.
func TestMediaSpeedPrefsAreScopedPerProfile(t *testing.T) {
	store := openSeeded(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	book := "playback.speed.media.media%2Fbook-1"

	for key, value := range map[string]string{"playback.speed-default": "1.2", book: "1.75"} {
		if err := store.SetClientPref(ctx, "profile-default", key, value, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetClientPref(ctx, "profile-managed", book, "2", now); err != nil {
		t.Fatal(err)
	}
	if err := store.SetClientPref(ctx, "profile-default", book, "2.5", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	owner, err := store.ClientPrefs(ctx, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, pref := range owner {
		got[pref.Key] = pref.Value
	}
	if len(got) != 2 || got[book] != "2.5" || got["playback.speed-default"] != "1.2" {
		t.Fatalf("owner prefs = %+v", owner)
	}
	other, err := store.ClientPrefs(ctx, "profile-managed")
	if err != nil {
		t.Fatal(err)
	}
	if len(other) != 1 || other[0].Key != book || other[0].Value != "2" {
		t.Fatalf("other profile prefs = %+v", other)
	}
	if err := store.SetClientPref(ctx, "profile-default", book, "", now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	owner, err = store.ClientPrefs(ctx, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if len(owner) != 1 || owner[0].Key != "playback.speed-default" {
		t.Fatalf("after clearing the book speed: %+v", owner)
	}
}

// Audiobook bookmarks (CORE-3703, contracts/listening-playback) live in one
// per-Media preference of the Profile. The published limits fit the store's:
// a full list is accepted, another Profile neither reads nor overwrites it,
// and an empty value clears it.
func TestBookmarkPrefsAreScopedPerProfile(t *testing.T) {
	store := openSeeded(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	key := "playback.bookmarks.media.media%2Fbook-1"

	// 50 entries of an 80-character note: the largest list the contract allows
	// before the 4096-byte value limit stops a client.
	entries := make([]string, 0, 50)
	for i := 0; i < 50; i++ {
		entries = append(entries, `[3600.5,"`+strings.Repeat("n", 40)+`",1790000000000]`)
	}
	full := "[" + strings.Join(entries[:30], ",") + "]"
	if len(full) > 4096 {
		t.Fatalf("fixture value is %d bytes", len(full))
	}
	if err := store.SetClientPref(ctx, "profile-default", key, full, now); err != nil {
		t.Fatal(err)
	}
	if err := store.SetClientPref(ctx, "profile-managed", key, `[[5,"",1]]`, now); err != nil {
		t.Fatal(err)
	}
	prefs, err := store.ClientPrefs(ctx, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if len(prefs) != 1 || prefs[0].Key != key || prefs[0].Value != full {
		t.Fatalf("owner prefs = %+v", prefs)
	}
	if err := store.SetClientPref(ctx, "profile-default", key, "["+strings.Repeat(`[1,"",1],`, 700)+"]", now); err == nil {
		t.Fatal("a value past the 4096-byte limit was accepted")
	}
	if err := store.SetClientPref(ctx, "profile-default", key, "", now); err != nil {
		t.Fatal(err)
	}
	if prefs, _ = store.ClientPrefs(ctx, "profile-default"); len(prefs) != 0 {
		t.Fatalf("after deleting the last bookmark: %+v", prefs)
	}
	other, err := store.ClientPrefs(ctx, "profile-managed")
	if err != nil || len(other) != 1 || other[0].Value != `[[5,"",1]]` {
		t.Fatalf("other profile prefs = %+v, %v", other, err)
	}
}

func TestSaveCircleBindingsConcurrent(t *testing.T) {
	s := openSeeded(t)
	ctx := t.Context()
	const profile = "profile-default"
	const key = "circles.library.v1.group"
	const marker = "circles.library.v1.initialized"
	now := time.Now()
	if err := s.SetClientPref(ctx, profile, "web.theme", "dark", now); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, value := range []string{"one", "two"} {
		go func() {
			<-start
			results <- s.SaveCircleBindings(ctx, profile, map[string]string{}, map[string]string{key: value}, now)
		}()
	}
	close(start)
	winners := 0
	for range 2 {
		err := <-results
		if err != nil && !strings.Contains(err.Error(), "circle_bindings_changed") {
			t.Fatal(err)
		}
		if err == nil {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("got %d winners, want one", winners)
	}
	prefs, err := s.ClientPrefs(ctx, profile)
	if err != nil || len(prefs) != 3 || prefs[0].Key != key || prefs[1].Key != marker || prefs[1].Value != "1" || prefs[2].Value != "dark" {
		t.Fatalf("unexpected saved preferences %v, %v", prefs, err)
	}
	expected := map[string]string{key: prefs[0].Value, marker: "1"}
	if err := s.SaveCircleBindings(ctx, profile, expected, map[string]string{"web.theme": "light"}, now); err == nil {
		t.Fatal("accepted unrelated preference")
	}
	if err := s.SaveCircleBindings(ctx, profile, expected, map[string]string{key: ""}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveCircleBindings(ctx, profile, map[string]string{}, map[string]string{key: "stale"}, now); err == nil {
		t.Fatal("accepted stale migration after deletion")
	}
	prefs, err = s.ClientPrefs(ctx, profile)
	if err != nil || len(prefs) != 2 || prefs[0].Key != marker || prefs[1].Value != "dark" {
		t.Fatalf("unexpected preferences after removal %v, %v", prefs, err)
	}
}

func TestClientPrefsForKeys(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	now := time.Now()
	for _, p := range []ProfileID{"profile-default", "profile-managed"} {
		for _, k := range []string{"preplay.enabled", "preplay.extras", "other.setting"} {
			if err := st.SetClientPref(ctx, p, k, string(p), now); err != nil {
				t.Fatal(err)
			}
		}
	}
	got, err := st.ClientPrefsForKeys(ctx, "profile-default", "preplay.extras", "preplay.enabled", "preplay.enabled", "absent")
	if err != nil || len(got) != 2 || got[0].Key != "preplay.enabled" || got[1].Key != "preplay.extras" || got[0].Value != "profile-default" || got[1].Value != "profile-default" {
		t.Fatalf("filtered prefs=%+v, %v", got, err)
	}
	if got, err := st.ClientPrefsForKeys(ctx, "profile-default"); err != nil || len(got) != 0 {
		t.Fatalf("empty request=%+v, %v", got, err)
	}
}
