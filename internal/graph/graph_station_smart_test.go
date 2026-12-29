package graph

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/libencrypt"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

type smartRadioFixture struct {
	libraryID store.LibraryID
	genre     store.EntityID
	genreB    store.EntityID
	artists   []store.EntityID
	albums    []store.EntityID
	tracks    []store.MediaID
}

func seedSmartRadioFixture(t *testing.T, st *store.Store) smartRadioFixture {
	t.Helper()
	ctx := context.Background()
	lib, err := st.CreateLibrary(ctx, "Smart Tunes", false, stationPluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSonicAnalysisEnabled(ctx, lib.ID, true, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	genre := store.Entity{ID: "smart-genre-1", LibraryID: lib.ID, Kind: "genre", Title: "Ambient"}
	genreB := store.Entity{ID: "smart-genre-2", LibraryID: lib.ID, Kind: "genre", Title: "Synthwave"}
	for _, e := range []store.Entity{genre, genreB} {
		if err := st.UpsertEntity(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	var artists []store.EntityID
	var albums []store.EntityID
	for a := range 4 {
		art := store.Entity{
			ID:        store.EntityID(fmt.Sprintf("smart-art-%d", a)),
			LibraryID: lib.ID,
			Kind:      "person",
			Title:     fmt.Sprintf("Artist %d", a),
		}
		if err := st.UpsertEntity(ctx, art); err != nil {
			t.Fatal(err)
		}
		artists = append(artists, art.ID)
		for b := range 2 {
			alb := store.Entity{
				ID:        store.EntityID(fmt.Sprintf("smart-alb-%d-%d", a, b)),
				LibraryID: lib.ID,
				Kind:      "container",
				Title:     fmt.Sprintf("Album %d-%d", a, b),
			}
			if err := st.UpsertEntity(ctx, alb); err != nil {
				t.Fatal(err)
			}
			albums = append(albums, alb.ID)
		}
	}

	var tracks []store.MediaID
	for i := range 16 {
		artistIdx := i % 4
		if i < 6 {
			// Give Artist 0 extra tracks so anti-clump and even-interval spread are tested cleanly.
			artistIdx = 0
		}
		albumIdx := artistIdx*2 + (i % 2)
		year := 1990 + (i%4)*10
		fp := fmt.Sprintf("fp-smart-%02d", i)
		m, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: lib.ID, Path: fmt.Sprintf("/smart/t%02d.flac", i),
			Title: fmt.Sprintf("Smart Track %02d", i), Container: "flac", Codec: "flac",
			Class: store.MediaClassAudio, ContentFingerprint: fp,
			DurationSecondsHint: 210, Year: year,
		})
		if err != nil {
			t.Fatal(err)
		}
		tracks = append(tracks, m.ID)

		for _, rel := range []store.EntityRelation{
			{FromEntityID: artists[artistIdx], Name: "appears-on", ToMediaID: m.ID},
			{FromEntityID: albums[albumIdx], Name: "contains", ToMediaID: m.ID},
			{FromEntityID: genre.ID, Name: "classifies", ToMediaID: m.ID},
		} {
			if err := st.UpsertEntityRelation(ctx, rel); err != nil {
				t.Fatal(err)
			}
		}
		if i >= 10 {
			if err := st.UpsertEntityRelation(ctx, store.EntityRelation{
				FromEntityID: genreB.ID, Name: "classifies", ToMediaID: m.ID,
			}); err != nil {
				t.Fatal(err)
			}
		}
		bpm := 75.0 + float64(i)*6.0
		energy := float64(i) / 15.0
		if err := st.SetMediaFields(ctx, m.ID, []store.MediaField{
			{Name: "bpm", Type: store.EntityFieldNumber, Number: bpm},
			{Name: "energy", Type: store.EntityFieldNumber, Number: energy},
		}); err != nil {
			t.Fatal(err)
		}
		// Smooth sonic arc from [1, 0] (track 0) toward [0, 1] (track 15).
		angle := float32(i) / 15.0
		if err := st.UpsertEmbedding(ctx, fp, store.SonicEmbeddingKind, []float32{1.0 - angle, angle}); err != nil {
			t.Fatal(err)
		}
	}
	return smartRadioFixture{
		libraryID: lib.ID,
		genre:     genre.ID,
		genreB:    genreB.ID,
		artists:   artists,
		albums:    albums,
		tracks:    tracks,
	}
}

func TestStationDJAntiClumpAndEvenIntervalMergeShuffle(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	h := newStationTestHandler(t, st)
	fx := seedSmartRadioFixture(t, st)
	ctx := context.Background()

	got, _, err := h.generateStation(ctx, defaultScope(), stationSeed{kind: "genre", id: string(fx.genre)}, stationRules{}, stationTuning{ShuffleMode: "smart"}, 11)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) < 10 {
		t.Fatalf("expected >= 10 candidates, got %d", len(got))
	}
	links, err := h.store.MediaEntityLinks(ctx, func() []store.MediaID {
		out := make([]store.MediaID, len(got))
		for i, c := range got {
			out[i] = store.MediaID(c.MediaID)
		}
		return out
	}())
	if err != nil {
		t.Fatal(err)
	}
	artistOf := func(id string) string {
		for _, l := range links[store.MediaID(id)] {
			if l.Kind == "person" {
				return string(l.EntityID)
			}
		}
		return ""
	}
	var artist0Positions []int
	for i, c := range got {
		a := artistOf(c.MediaID)
		if a == string(fx.artists[0]) {
			artist0Positions = append(artist0Positions, i)
		}
		if i > 0 && a != "" && a == artistOf(got[i-1].MediaID) {
			t.Fatalf("back-to-back artist repeat at %d (%s): %v", i, a, candidateIDs(got))
		}
	}
	// Artist 0 has 7+ tracks; spread across the full window rather than clumped at the tail.
	if len(artist0Positions) >= 4 {
		span := artist0Positions[len(artist0Positions)-1] - artist0Positions[0]
		if span < len(got)/2 {
			t.Fatalf("artist 0 clumped at positions %v in %d-track list", artist0Positions, len(got))
		}
	}
}

func TestStationLiveVibeTunerAndFeedbackSteering(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	h := newStationTestHandler(t, st)
	fx := seedSmartRadioFixture(t, st)
	ctx := context.Background()
	now := time.Now().UTC()

	// Record heavy plays on track 0 (older) and recent play on track 1.
	for i := range 5 {
		if err := st.UpsertPlaybackProgress(ctx, store.PlaybackProgress{
			ProfileID: "profile-default", MediaID: fx.tracks[0],
			PositionSeconds: 200, DurationSeconds: 210, Watched: true, PlayCount: i + 1,
			UpdatedAt: now.Add(-20 * 24 * time.Hour),
		}, false, store.ResumePolicy{Class: store.MediaClassAudio}); err != nil {
			t.Fatal(err)
		}
	}
	// Early skip (< 20s) on track 14.
	if err := st.UpsertPlaybackProgress(ctx, store.PlaybackProgress{
		ProfileID: "profile-default", MediaID: fx.tracks[14],
		PositionSeconds: 9, DurationSeconds: 210, Watched: false, PlayCount: 0,
		UpdatedAt: now.Add(-10 * time.Minute),
	}, false, store.ResumePolicy{Class: store.MediaClassAudio}); err != nil {
		t.Fatal(err)
	}

	chill, _, err := h.generateStationAt(ctx, defaultScope(), stationSeed{kind: "genre", id: string(fx.genre)}, stationRules{}, stationTuning{Energy: "chill"}, 5, now)
	if err != nil {
		t.Fatal(err)
	}
	energetic, _, err := h.generateStationAt(ctx, defaultScope(), stationSeed{kind: "genre", id: string(fx.genre)}, stationRules{}, stationTuning{Energy: "energetic"}, 5, now)
	if err != nil {
		t.Fatal(err)
	}
	if chill[0].MediaID == energetic[0].MediaID {
		t.Fatalf("chill and energetic picked identical top track %s", chill[0].MediaID)
	}

	// "More like this" on track 15 vs "Less like this" on track 15.
	liked, _, err := h.generateStationAt(ctx, defaultScope(), stationSeed{kind: "genre", id: string(fx.genre)}, stationRules{}, stationTuning{
		PreferMediaIDs: []string{string(fx.tracks[15])},
	}, 5, now)
	if err != nil {
		t.Fatal(err)
	}
	disliked, _, err := h.generateStationAt(ctx, defaultScope(), stationSeed{kind: "genre", id: string(fx.genre)}, stationRules{}, stationTuning{
		AvoidMediaIDs:     []string{string(fx.tracks[15])},
		EarlySkipMediaIDs: []string{string(fx.tracks[13])},
	}, 5, now)
	if err != nil {
		t.Fatal(err)
	}
	idxOf := func(cs []StationCandidate, id store.MediaID) int {
		for i, c := range cs {
			if c.MediaID == string(id) {
				return i
			}
		}
		return -1
	}
	if idxOf(liked, fx.tracks[15]) >= idxOf(disliked, fx.tracks[15]) {
		t.Fatalf("preferMediaIDs did not rank track 15 ahead of avoidMediaIDs: liked=%d disliked=%d",
			idxOf(liked, fx.tracks[15]), idxOf(disliked, fx.tracks[15]))
	}
	// Hard filter must remain unbroken by tuning feedback.
	filtered, _, err := h.generateStationAt(ctx, defaultScope(), stationSeed{kind: "genre", id: string(fx.genre)}, stationRules{MaxYear: 1995}, stationTuning{
		PreferMediaIDs: []string{string(fx.tracks[15])},
	}, 5, now)
	if err != nil {
		t.Fatal(err)
	}
	if candidatesContain(filtered, string(fx.tracks[1])) {
		t.Fatalf("tuning readmitted filtered track: %v", candidateIDs(filtered))
	}
}

func TestStationMultiSeedBlendAndSonicAdventure(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	h := newStationTestHandler(t, st)
	fx := seedSmartRadioFixture(t, st)
	ctx := context.Background()

	// Multi-seed blend combining track 0 + genreB + artist 3.
	blended, _, err := h.generateStation(ctx, defaultScope(), stationSeed{kind: "track", id: string(fx.tracks[0])}, stationRules{}, stationTuning{
		ExtraSeeds: []stationSeedRef{
			{Kind: "genre", ID: string(fx.genreB)},
			{Kind: "artist", ID: string(fx.artists[3])},
		},
	}, 9)
	if err != nil {
		t.Fatal(err)
	}
	if !candidatesContain(blended, string(fx.tracks[0])) || !candidatesContain(blended, string(fx.tracks[15])) {
		t.Fatalf("blended station missing primary or extra seed coverage: %v", candidateIDs(blended))
	}

	// Sonic Adventure A -> B path from track 0 toward track 15.
	adventure, _, err := h.generateStation(ctx, defaultScope(), stationSeed{kind: "track", id: string(fx.tracks[0])}, stationRules{}, stationTuning{
		DestinationSeed: &stationSeedRef{Kind: "track", ID: string(fx.tracks[15])},
	}, 9)
	if err != nil {
		t.Fatal(err)
	}
	if adventure[0].MediaID != string(fx.tracks[0]) {
		t.Fatalf("sonic adventure did not start at seed A: %v", candidateIDs(adventure))
	}
	if !candidatesContain(adventure, string(fx.tracks[15])) {
		t.Fatalf("sonic adventure missing destination B: %v", candidateIDs(adventure))
	}
	hasBridge := false
	for _, c := range adventure {
		if strings.Contains(c.Explanation, "Bridging") {
			hasBridge = true
			break
		}
	}
	if !hasBridge {
		t.Fatalf("sonic adventure produced no bridge explanation: %+v", adventure)
	}
}

func TestStationGuestDJsAndDiscoveryShuffle(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	h := newStationTestHandler(t, st)
	fx := seedSmartRadioFixture(t, st)
	ctx := context.Background()

	// Guest DJ: Twofer should pair tracks by the same artist back-to-back.
	twofer, _, err := h.generateStation(ctx, defaultScope(), stationSeed{kind: "genre", id: string(fx.genre)}, stationRules{}, stationTuning{
		GuestDJ: "twofer",
	}, 3)
	if err != nil {
		t.Fatal(err)
	}
	foundTwofer := false
	for _, c := range twofer {
		if strings.Contains(c.Explanation, "Double-play") {
			foundTwofer = true
			break
		}
	}
	if !foundTwofer {
		t.Fatalf("guestDJ=twofer did not emit any twofer pair: %+v", twofer)
	}

	// Discovery Shuffle: 1-in-3 discovery picks at index 2, 5, ...
	if err := st.UpsertPlaybackProgress(ctx, store.PlaybackProgress{
		ProfileID: "profile-default", MediaID: fx.tracks[0],
		PositionSeconds: 200, DurationSeconds: 210, Watched: true, PlayCount: 3,
		UpdatedAt: time.Now().UTC(),
	}, false, store.ResumePolicy{Class: store.MediaClassAudio}); err != nil {
		t.Fatal(err)
	}
	disc, _, err := h.generateStation(ctx, defaultScope(), stationSeed{kind: "genre", id: string(fx.genre)}, stationRules{}, stationTuning{
		ShuffleMode: "discovery",
	}, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(disc) < 6 || !strings.Contains(disc[2].Explanation, "discovery") {
		t.Fatalf("discovery shuffle did not place a discovery pick at index 2: %+v", disc[:min(4, len(disc))])
	}
}

func TestStationAutoCuratedPresetsAndSealedFreeGuarantee(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	h := newStationTestHandler(t, st)
	fx := seedSmartRadioFixture(t, st)
	ctx := context.Background()
	now := time.Now().UTC()

	// Seed history for forgotten-favorites (played 21 days ago, 4 plays) and heavy-rotation (recent, 8 plays).
	if err := st.UpsertPlaybackProgress(ctx, store.PlaybackProgress{
		ProfileID: "profile-default", MediaID: fx.tracks[2],
		PositionSeconds: 200, DurationSeconds: 210, Watched: true, PlayCount: 4,
		UpdatedAt: now.Add(-21 * 24 * time.Hour),
	}, false, store.ResumePolicy{Class: store.MediaClassAudio}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertPlaybackProgress(ctx, store.PlaybackProgress{
		ProfileID: "profile-default", MediaID: fx.tracks[5],
		PositionSeconds: 200, DurationSeconds: 210, Watched: true, PlayCount: 8,
		UpdatedAt: now.Add(-2 * time.Hour),
	}, false, store.ResumePolicy{Class: store.MediaClassAudio}); err != nil {
		t.Fatal(err)
	}

	for _, presetID := range []string{
		"time-of-day",
		"forgotten-favorites",
		"deep-cuts",
		"heavy-rotation",
		"library-neighborhoods",
	} {
		got, _, err := h.generateStationAt(ctx, defaultScope(), stationSeed{kind: "preset", id: presetID}, stationRules{}, stationTuning{}, 17, now)
		if err != nil {
			t.Fatalf("preset %s failed: %v", presetID, err)
		}
		if len(got) == 0 {
			t.Fatalf("preset %s returned empty window", presetID)
		}
		for _, c := range got {
			if strings.Contains(c.Explanation, "Smart Tunes") {
				t.Fatalf("preset %s leaked library name in explanation: %q", presetID, c.Explanation)
			}
		}
	}

	// Sealed-free guarantee: sealing the music library empties every preset and
	// hides sealed IDs passed via feedback/extraSeeds without leaking library names.
	h.SetLibEncrypt(stubLibEncrypt{sealed: map[string]bool{string(fx.libraryID): true}})
	for _, presetID := range []string{
		"time-of-day",
		"forgotten-favorites",
		"deep-cuts",
		"heavy-rotation",
		"library-neighborhoods",
	} {
		got, expl, err := h.generateStationAt(ctx, defaultScope(), stationSeed{kind: "preset", id: presetID}, stationRules{}, stationTuning{
			PreferMediaIDs: []string{string(fx.tracks[0])},
			ExtraSeeds:     []stationSeedRef{{Kind: "track", ID: string(fx.tracks[1])}},
		}, 17, now)
		if err != nil {
			t.Fatalf("sealed preset %s errored: %v", presetID, err)
		}
		if len(got) != 0 {
			t.Fatalf("sealed preset %s leaked candidates: %v", presetID, candidateIDs(got))
		}
		if strings.Contains(expl, "Smart Tunes") || strings.Contains(expl, string(fx.libraryID)) {
			t.Fatalf("sealed preset %s leaked library identity: %q", presetID, expl)
		}
	}
	var _ libencrypt.RecoveryKey
}
