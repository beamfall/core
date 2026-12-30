package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"testing"
	"time"
)

func stacksOfKind(stacks []PhotoStack, kind PhotoStackKind) []PhotoStack {
	out := []PhotoStack{}
	for _, s := range stacks {
		if s.Kind == kind {
			out = append(out, s)
		}
	}
	return out
}

// TestGroupPhotoStacksNearDuplicates: hashes within MaxDistance bits stack
// with the highest-resolution photo as primary; a distinct hash stays alone.
func TestGroupPhotoStacksNearDuplicates(t *testing.T) {
	t.Parallel()
	photos := []PhotoStackCandidate{
		{MediaID: "m-small", Path: "/p/a-small.jpg", PHash: "f0f0aaaa12345678", Width: 640, Height: 480, SizeBytes: 50},
		{MediaID: "m-orig", Path: "/p/a.jpg", PHash: "f0f0aaaa12345679", Width: 4032, Height: 3024, SizeBytes: 900},
		{MediaID: "m-reenc", Path: "/p/a-80.jpg", PHash: "f0f0aaab12345678", Width: 4032, Height: 3024, SizeBytes: 400},
		{MediaID: "m-other", Path: "/p/b.jpg", PHash: "0f0f5555edcba987", Width: 4032, Height: 3024, SizeBytes: 800},
		{MediaID: "m-unhashed", Path: "/p/c.heic"},
	}
	stacks := GroupPhotoStacks(photos, PhotoStackOptions{})
	dups := stacksOfKind(stacks, PhotoStackDuplicate)
	if len(dups) != 1 {
		t.Fatalf("duplicate stacks = %+v, want one", dups)
	}
	want := []MediaID{"m-orig", "m-reenc", "m-small"}
	if dups[0].Primary != "m-orig" || !slices.Equal(dups[0].Members, want) {
		t.Fatalf("duplicate stack = %+v, want primary m-orig members %v", dups[0], want)
	}
	// Input order never changes the answer.
	reversed := slices.Clone(photos)
	slices.Reverse(reversed)
	if again := GroupPhotoStacks(reversed, PhotoStackOptions{}); !slices.EqualFunc(again, stacks, photoStackEqual) {
		t.Fatalf("reversed input gave %+v, want %+v", again, stacks)
	}
}

// TestGroupPhotoStacksDistanceThreshold: one bit past MaxDistance is a
// different photo, and the threshold is configurable.
func TestGroupPhotoStacksDistanceThreshold(t *testing.T) {
	t.Parallel()
	base := uint64(0x0123456789abcdef)
	photos := []PhotoStackCandidate{
		{MediaID: "a", PHash: fmt.Sprintf("%016x", base)},
		{MediaID: "b", PHash: fmt.Sprintf("%016x", base^0x1f)}, // 5 bits apart
	}
	if got := stacksOfKind(GroupPhotoStacks(photos, PhotoStackOptions{MaxDistance: 4}), PhotoStackDuplicate); len(got) != 0 {
		t.Fatalf("5 bits apart at MaxDistance 4 stacked: %+v", got)
	}
	if got := stacksOfKind(GroupPhotoStacks(photos, PhotoStackOptions{MaxDistance: 5}), PhotoStackDuplicate); len(got) != 1 {
		t.Fatalf("5 bits apart at MaxDistance 5 did not stack: %+v", got)
	}
}

// TestGroupPhotoStacksSpreadBitsStillFound: differing bits spread over every
// band but one are still caught, since one band always matches exactly.
func TestGroupPhotoStacksSpreadBitsStillFound(t *testing.T) {
	t.Parallel()
	base := uint64(0xdeadbeefcafef00d)
	// One bit in each of the first four of five bands (bits 0, 13, 26, 39).
	flipped := base ^ (1 | 1<<13 | 1<<26 | 1<<39)
	photos := []PhotoStackCandidate{
		{MediaID: "a", PHash: fmt.Sprintf("%016x", base)},
		{MediaID: "b", PHash: fmt.Sprintf("%016x", flipped)},
	}
	if got := stacksOfKind(GroupPhotoStacks(photos, PhotoStackOptions{MaxDistance: 4}), PhotoStackDuplicate); len(got) != 1 {
		t.Fatalf("4 spread bits did not stack: %+v", got)
	}
}

// TestGroupPhotoStacksBucketCapBoundsWork: a band bucket past the cap is not
// compared pairwise, so thousands of identical hashes cannot go quadratic.
func TestGroupPhotoStacksBucketCapBoundsWork(t *testing.T) {
	photos := make([]PhotoStackCandidate, 0, 5000)
	for i := range 5000 {
		photos = append(photos, PhotoStackCandidate{MediaID: MediaID(fmt.Sprintf("flat-%05d", i)), PHash: "0000000000000000"})
	}
	start := time.Now()
	got := stacksOfKind(GroupPhotoStacks(photos, PhotoStackOptions{}), PhotoStackDuplicate)
	if len(got) != 0 {
		t.Fatalf("over-cap bucket produced %d stacks, want none", len(got))
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("5000 identical hashes took %v", elapsed)
	}
}

// TestGroupPhotoStacksBurst: a 5-frame burst within one second per frame
// becomes one stack whose primary is the earliest frame, whatever the order;
// a different camera at the same instant and a frame after a long gap stay
// out, and a 2-frame run is not a burst.
func TestGroupPhotoStacksBurst(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 4, 12, 0, 0, 0, time.UTC)
	photos := []PhotoStackCandidate{}
	for i := range 5 {
		photos = append(photos, PhotoStackCandidate{
			MediaID:    MediaID(fmt.Sprintf("burst-%d", 4-i)), // IDs run against time
			Path:       fmt.Sprintf("/p/burst-%d.jpg", i),
			CapturedAt: t0.Add(time.Duration(i) * 300 * time.Millisecond),
			Camera:     "Apple iPhone 15",
		})
	}
	photos = append(photos,
		PhotoStackCandidate{MediaID: "other-camera", CapturedAt: t0.Add(100 * time.Millisecond), Camera: "Canon EOS R5"},
		PhotoStackCandidate{MediaID: "later", CapturedAt: t0.Add(10 * time.Second), Camera: "Apple iPhone 15"},
		PhotoStackCandidate{MediaID: "pair-1", CapturedAt: t0.Add(time.Hour), Camera: "Apple iPhone 15"},
		PhotoStackCandidate{MediaID: "pair-2", CapturedAt: t0.Add(time.Hour + 200*time.Millisecond), Camera: "Apple iPhone 15"},
		PhotoStackCandidate{MediaID: "no-camera-1", CapturedAt: t0},
		PhotoStackCandidate{MediaID: "no-camera-2", CapturedAt: t0},
		PhotoStackCandidate{MediaID: "no-camera-3", CapturedAt: t0},
	)
	for _, order := range [][]PhotoStackCandidate{photos, reversedCandidates(photos)} {
		bursts := stacksOfKind(GroupPhotoStacks(order, PhotoStackOptions{}), PhotoStackBurst)
		if len(bursts) != 1 {
			t.Fatalf("burst stacks = %+v, want one", bursts)
		}
		want := []MediaID{"burst-4", "burst-0", "burst-1", "burst-2", "burst-3"}
		if bursts[0].Primary != "burst-4" || !slices.Equal(bursts[0].Members, want) {
			t.Fatalf("burst = %+v, want primary burst-4 (earliest) members %v", bursts[0], want)
		}
	}
}

// TestGroupPhotoStacksBurstWindowConfigurable: a wider window takes in the
// frame a one-second window leaves out.
func TestGroupPhotoStacksBurstWindowConfigurable(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 4, 12, 0, 0, 0, time.UTC)
	photos := []PhotoStackCandidate{
		{MediaID: "a", CapturedAt: t0, Camera: "cam"},
		{MediaID: "b", CapturedAt: t0.Add(2 * time.Second), Camera: "cam"},
		{MediaID: "c", CapturedAt: t0.Add(4 * time.Second), Camera: "cam"},
	}
	if got := stacksOfKind(GroupPhotoStacks(photos, PhotoStackOptions{}), PhotoStackBurst); len(got) != 0 {
		t.Fatalf("2 s gaps under a 1 s window made a burst: %+v", got)
	}
	if got := stacksOfKind(GroupPhotoStacks(photos, PhotoStackOptions{BurstWindow: 2 * time.Second}), PhotoStackBurst); len(got) != 1 {
		t.Fatalf("2 s gaps under a 2 s window made no burst: %+v", got)
	}
}

// TestGroupPhotoStacksAppleEditedCopy: IMG_E0001.JPG stacks under
// IMG_0001.JPG in the same directory, not across directories, and not when
// their capture times disagree.
func TestGroupPhotoStacksAppleEditedCopy(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 7, 4, 12, 0, 0, 0, time.UTC)
	photos := []PhotoStackCandidate{
		{MediaID: "z-orig", Path: "/roll/IMG_0001.JPG", CapturedAt: t0},
		{MediaID: "a-edit", Path: "/roll/IMG_E0001.JPG", CapturedAt: t0},
		{MediaID: "elsewhere", Path: "/other/IMG_E0001.JPG", CapturedAt: t0},
		{MediaID: "orig-2", Path: "/roll/img_0002.heic", CapturedAt: t0},
		{MediaID: "edit-2-late", Path: "/roll/IMG_E0002.JPG", CapturedAt: t0.Add(time.Hour)},
		{MediaID: "not-apple", Path: "/roll/IMG_EDIT.JPG"},
	}
	edited := stacksOfKind(GroupPhotoStacks(photos, PhotoStackOptions{}), PhotoStackEdited)
	if len(edited) != 1 {
		t.Fatalf("edited stacks = %+v, want one", edited)
	}
	if edited[0].Primary != "z-orig" || !slices.Equal(edited[0].Members, []MediaID{"z-orig", "a-edit"}) {
		t.Fatalf("edited stack = %+v, want IMG_E0001 under IMG_0001", edited[0])
	}
}

func reversedCandidates(in []PhotoStackCandidate) []PhotoStackCandidate {
	out := slices.Clone(in)
	slices.Reverse(out)
	return out
}

func photoStackEqual(a, b PhotoStack) bool {
	return a.Kind == b.Kind && a.Primary == b.Primary && slices.Equal(a.Members, b.Members)
}

// seedPhoto imports one still image with a perceptual hash and its
// local-metadata capture time and camera.
func seedPhoto(t *testing.T, st *Store, path, phash string, captured time.Time, width float64) MediaID {
	t.Helper()
	ctx := context.Background()
	media, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID:          "library-local",
		Path:               path,
		Title:              path,
		Class:              MediaClassImage,
		Container:          "jpeg",
		ContentFingerprint: photoFingerprint(path),
		PHash:              phash,
		SizeBytes:          1000,
	})
	if err != nil {
		t.Fatalf("ImportMediaFile(%s): %v", path, err)
	}
	fields := []MediaField{
		{Name: "camera-make", Type: EntityFieldText, Text: "Apple"},
		{Name: "camera-model", Type: EntityFieldText, Text: "iPhone 15"},
		{Name: "width", Type: EntityFieldNumber, Number: width},
		{Name: "height", Type: EntityFieldNumber, Number: width * 3 / 4},
	}
	if !captured.IsZero() {
		fields = append(fields, MediaField{Name: "capture-date", Type: EntityFieldDate, Date: captured})
	}
	if err := st.UpsertMediaFields(ctx, media.ID, fields); err != nil {
		t.Fatalf("UpsertMediaFields(%s): %v", path, err)
	}
	return media.ID
}

// TestPhotoStacksFromStore covers the stored path end to end: a still
// image's phash persists with its file and survives a rescan that could not
// hash it, the store proposes duplicate, burst and edited stacks from stored
// hashes and fields, trashed and invisible photos stay out, and proposing
// removes nothing.
func TestPhotoStacksFromStore(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	all := LibraryFilter{AllowedIDs: []LibraryID{"library-local"}}
	t0 := time.Date(2026, 7, 4, 12, 0, 0, 0, time.UTC)

	orig := seedPhoto(t, st, "/photos/IMG_0001.JPG", "a5a5f0f012345678", t0, 4032)
	reenc := seedPhoto(t, st, "/photos/copy/IMG_0001-80.jpg", "a5a5f0f012345679", time.Time{}, 1024)
	edit := seedPhoto(t, st, "/photos/IMG_E0001.JPG", "", t0, 4032)
	distinct := seedPhoto(t, st, "/photos/dog.jpg", "5a5a0f0fedcba987", time.Time{}, 4032)
	var burst []MediaID
	for i := range 5 {
		burst = append(burst, seedPhoto(t, st, fmt.Sprintf("/photos/burst/IMG_%04d.JPG", 100+i), "", t0.Add(time.Hour+time.Duration(i)*250*time.Millisecond), 4032))
	}
	trashed := seedPhoto(t, st, "/photos/copy/IMG_0001-trashed.jpg", "a5a5f0f012345678", time.Time{}, 4032)
	if err := st.TrashMedia(ctx, trashed, all); err != nil {
		t.Fatalf("TrashMedia: %v", err)
	}

	// Round trip: the hash is stored with the file, and an import that could
	// not hash the image (an empty phash) leaves it in place.
	file, err := st.PrimaryMediaFile(ctx, orig, all)
	if err != nil {
		t.Fatalf("PrimaryMediaFile: %v", err)
	}
	if file.PHash != "a5a5f0f012345678" {
		t.Fatalf("stored PHash = %q, want a5a5f0f012345678", file.PHash)
	}
	if _, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: "library-local", Path: "/photos/IMG_0001.JPG", Title: "IMG_0001", Class: MediaClassImage,
		Container: "jpeg", ContentFingerprint: photoFingerprint("/photos/IMG_0001.JPG"), SizeBytes: 1000,
	}); err != nil {
		t.Fatalf("re-import without phash: %v", err)
	}
	if file, err = st.PrimaryMediaFile(ctx, orig, all); err != nil || file.PHash != "a5a5f0f012345678" {
		t.Fatalf("after re-import PHash = %q (err %v), want it kept", file.PHash, err)
	}

	before := countLiveMedia(t, st)
	stacks, err := st.PhotoStacks(ctx, "library-local", all, PhotoStackOptions{})
	if err != nil {
		t.Fatalf("PhotoStacks: %v", err)
	}
	if after := countLiveMedia(t, st); after != before {
		t.Fatalf("PhotoStacks changed the live Media count from %d to %d", before, after)
	}
	dups := stacksOfKind(stacks, PhotoStackDuplicate)
	if len(dups) != 1 || dups[0].Primary != orig || !slices.Equal(dups[0].Members, []MediaID{orig, reenc}) {
		t.Fatalf("duplicate stacks = %+v, want [%s %s] with the 4032 px original primary", dups, orig, reenc)
	}
	for _, s := range stacks {
		if slices.Contains(s.Members, distinct) || slices.Contains(s.Members, trashed) {
			t.Fatalf("stack %+v holds the distinct or trashed photo", s)
		}
	}
	bursts := stacksOfKind(stacks, PhotoStackBurst)
	if len(bursts) != 1 || bursts[0].Primary != burst[0] || len(bursts[0].Members) != 5 {
		t.Fatalf("burst stacks = %+v, want one of 5 led by %s", bursts, burst[0])
	}
	edited := stacksOfKind(stacks, PhotoStackEdited)
	if len(edited) != 1 || edited[0].Primary != orig || !slices.Equal(edited[0].Members, []MediaID{orig, edit}) {
		t.Fatalf("edited stacks = %+v, want %s under %s", edited, edit, orig)
	}

	hidden, err := st.PhotoStacks(ctx, "library-local", LibraryFilter{AllowedIDs: []LibraryID{"library-other"}}, PhotoStackOptions{})
	if err != nil || len(hidden) != 0 {
		t.Fatalf("PhotoStacks for an invisible Library = %+v (err %v), want none", hidden, err)
	}
}

// photoFingerprint is a distinct, well-formed content fingerprint per path.
func photoFingerprint(path string) string {
	sum := sha256.Sum256([]byte(path))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func countLiveMedia(t *testing.T, st *Store) int {
	t.Helper()
	var n int
	if err := st.catalogR.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM media WHERE trashed_at_ms IS NULL`).Scan(&n); err != nil {
		t.Fatalf("count media: %v", err)
	}
	return n
}

// TestLibraryBrowsePhotoStacksCollapse: a timeline browse asked for stacks
// shows each stack as one card, its primary, with the stack's photo count;
// a duplicate stack and an edited-copy stack sharing a photo are one card,
// and the total and date histogram count cards (CORE-0308).
func TestLibraryBrowsePhotoStacksCollapse(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	all := LibraryFilter{AllowedIDs: []LibraryID{"library-local"}}
	t0 := time.Date(2026, 7, 4, 12, 0, 0, 0, time.UTC)
	orig := seedPhoto(t, st, "/photos/IMG_0001.JPG", "a5a5f0f012345678", t0, 4032)
	reenc := seedPhoto(t, st, "/photos/copy/IMG_0001-80.jpg", "a5a5f0f012345679", time.Time{}, 1024)
	edit := seedPhoto(t, st, "/photos/IMG_E0001.JPG", "", t0, 4032)
	distinct := seedPhoto(t, st, "/photos/dog.jpg", "5a5a0f0fedcba987", time.Time{}, 4032)
	var burst []MediaID
	for i := range 5 {
		burst = append(burst, seedPhoto(t, st, fmt.Sprintf("/photos/burst/IMG_%04d.JPG", 100+i), "", t0.Add(time.Hour+time.Duration(i)*250*time.Millisecond), 4032))
	}
	query := LibraryBrowseQuery{
		LibraryID: "library-local", Sort: LibraryBrowseSortFieldDate, SortField: "capture-date",
		Descending: true, Limit: 200,
	}
	flat, err := st.LibraryBrowse(ctx, all, query)
	if err != nil {
		t.Fatalf("LibraryBrowse: %v", err)
	}
	query.PhotoStacks = true
	stacked, err := st.LibraryBrowse(ctx, all, query)
	if err != nil {
		t.Fatalf("LibraryBrowse with stacks: %v", err)
	}
	if want := flat.Total - 6; stacked.Total != want || len(stacked.Items) != want {
		t.Fatalf("stacked Total = %d with %d items, want %d (flat %d less 6 folded photos)", stacked.Total, len(stacked.Items), want, flat.Total)
	}
	counts := map[MediaID]int{}
	for _, item := range stacked.Items {
		counts[item.ID] = item.StackCount
	}
	for id, want := range map[MediaID]int{orig: 3, burst[0]: 5, distinct: 0} {
		if got, ok := counts[id]; !ok || got != want {
			t.Errorf("card %s StackCount = %d (shown %v), want %d", id, got, ok, want)
		}
	}
	for _, id := range append([]MediaID{reenc, edit}, burst[1:]...) {
		if _, ok := counts[id]; ok {
			t.Errorf("stacked photo %s is its own card", id)
		}
	}
	if len(stacked.Dates) != 1 || stacked.Dates[0].Key != "2026-07" || stacked.Dates[0].Count != 2 {
		t.Errorf("stacked Dates = %+v, want one 2026-07 bucket of 2 cards", stacked.Dates)
	}
	for _, item := range flat.Items {
		if item.StackCount != 0 {
			t.Fatalf("a browse without stacks set StackCount on %s", item.ID)
		}
	}
}
