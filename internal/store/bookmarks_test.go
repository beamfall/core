package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

var bookmarkFilter = LibraryFilter{Revealed: true, AllLibraries: true}

func TestBookmarkCRUD(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	t0 := time.UnixMilli(1_800_000_000_000)

	late, err := st.CreateBookmark(ctx, "profile-default", "media-alpha", 90.5, "the chorus", bookmarkFilter, t0)
	if err != nil {
		t.Fatal(err)
	}
	early, err := st.CreateBookmark(ctx, "profile-default", "media-alpha", 12, "", bookmarkFilter, t0.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if late.ID == "" || late.ID == early.ID || late.ProfileID != "profile-default" || late.Note != "the chorus" {
		t.Fatalf("created %+v / %+v", late, early)
	}

	perMedia, total, err := st.Bookmarks(ctx, "profile-default", "media-alpha", bookmarkFilter, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(perMedia) != 2 || perMedia[0].ID != early.ID || perMedia[1].ID != late.ID {
		t.Fatalf("per-Media list is not in position order: total %d %+v", total, perMedia)
	}
	all, total, err := st.Bookmarks(ctx, "profile-default", "", bookmarkFilter, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(all) != 1 || all[0].ID != early.ID {
		t.Fatalf("all-bookmarks page is not newest first: total %d %+v", total, all)
	}
	next, _, err := st.Bookmarks(ctx, "profile-default", "", bookmarkFilter, 1, 1)
	if err != nil || len(next) != 1 || next[0].ID != late.ID {
		t.Fatalf("second page = %+v, %v", next, err)
	}

	note := "verse two"
	position := 30.0
	updated, err := st.UpdateBookmark(ctx, "profile-default", early.ID, BookmarkPatch{Note: &note, PositionSeconds: &position}, bookmarkFilter, t0.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if updated.Note != note || updated.PositionSeconds != position || !updated.UpdatedAt.Equal(t0.Add(time.Minute)) || !updated.CreatedAt.Equal(early.CreatedAt) {
		t.Fatalf("updated = %+v", updated)
	}

	if err := st.DeleteBookmark(ctx, "profile-default", early.ID, bookmarkFilter); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteBookmark(ctx, "profile-default", early.ID, bookmarkFilter); !errors.Is(err, ErrBookmarkNotFound) {
		t.Fatalf("second delete = %v, want ErrBookmarkNotFound", err)
	}
	left, total, err := st.Bookmarks(ctx, "profile-default", "", bookmarkFilter, 50, 0)
	if err != nil || total != 1 || left[0].ID != late.ID {
		t.Fatalf("after delete = %+v (%d), %v", left, total, err)
	}

	if _, err := st.CreateBookmark(ctx, "profile-default", "media-missing", 1, "", bookmarkFilter, t0); err == nil {
		t.Fatal("bookmark on unknown Media accepted")
	}
}

// TestBookmarksAreProfileScoped proves one Profile can neither read nor change
// another's bookmark, and that a foreign id reads exactly like an unknown one.
func TestBookmarksAreProfileScoped(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	other, err := st.CreateProfile(ctx, "Other", ProfileAdult, bookmarkFilter)
	if err != nil {
		t.Fatal(err)
	}
	mine, err := st.CreateBookmark(ctx, "profile-default", "media-alpha", 5, "private note", bookmarkFilter, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	for _, mediaID := range []MediaID{"", "media-alpha"} {
		rows, total, err := st.Bookmarks(ctx, other.ID, mediaID, bookmarkFilter, 50, 0)
		if err != nil {
			t.Fatal(err)
		}
		if total != 0 || len(rows) != 0 {
			t.Fatalf("Profile %s read another Profile's bookmarks (mediaID %q): %+v", other.ID, mediaID, rows)
		}
	}
	note := "overwritten"
	if _, err := st.UpdateBookmark(ctx, other.ID, mine.ID, BookmarkPatch{Note: &note}, bookmarkFilter, time.Now()); !errors.Is(err, ErrBookmarkNotFound) {
		t.Fatalf("foreign update = %v, want ErrBookmarkNotFound", err)
	}
	if err := st.DeleteBookmark(ctx, other.ID, mine.ID, bookmarkFilter); !errors.Is(err, ErrBookmarkNotFound) {
		t.Fatalf("foreign delete = %v, want ErrBookmarkNotFound", err)
	}
	if err := st.DeleteBookmark(ctx, other.ID, "bookmark-unknown", bookmarkFilter); !errors.Is(err, ErrBookmarkNotFound) {
		t.Fatalf("unknown delete = %v, want ErrBookmarkNotFound", err)
	}

	rows, total, err := st.Bookmarks(ctx, "profile-default", "", bookmarkFilter, 50, 0)
	if err != nil || total != 1 || rows[0].Note != "private note" {
		t.Fatalf("owner's bookmark changed by another Profile: %+v (%d), %v", rows, total, err)
	}
}

func TestBookmarksFollowTheParentalCeiling(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	_, ids := seedCertifiedLibrary(t, st, "filmtv", false, "low", "high")
	ceiling := LibraryFilter{Revealed: true, AllLibraries: true, Certification: []CertificationConstraint{{PluginID: "filmtv", Allowed: []string{"low"}}}}

	if _, err := st.CreateBookmark(ctx, "profile-default", ids["high"], 1, "", ceiling, time.Now()); err == nil {
		t.Fatal("bookmark accepted on Media above the ceiling")
	}
	if _, err := st.CreateBookmark(ctx, "profile-default", ids["low"], 1, "", ceiling, time.Now()); err != nil {
		t.Fatalf("bookmark refused below the ceiling: %v", err)
	}
	// A bookmark made before a ceiling was set stays hidden under it.
	above, err := st.CreateBookmark(ctx, "profile-default", ids["high"], 2, "", bookmarkFilter, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	rows, total, err := st.Bookmarks(ctx, "profile-default", "", ceiling, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || rows[0].MediaID != ids["low"] {
		t.Fatalf("ceiling leaked a bookmark: %+v (%d)", rows, total)
	}
	if rows, _, _ := st.Bookmarks(ctx, "profile-default", ids["high"], ceiling, 50, 0); len(rows) != 0 {
		t.Fatalf("per-Media list leaked above the ceiling: %+v", rows)
	}
	note := "x"
	if _, err := st.UpdateBookmark(ctx, "profile-default", above.ID, BookmarkPatch{Note: &note}, ceiling, time.Now()); !errors.Is(err, ErrBookmarkNotFound) {
		t.Fatalf("update above ceiling = %v, want ErrBookmarkNotFound", err)
	}
	if err := st.DeleteBookmark(ctx, "profile-default", above.ID, ceiling); !errors.Is(err, ErrBookmarkNotFound) {
		t.Fatalf("delete above ceiling = %v, want ErrBookmarkNotFound", err)
	}
}

func TestBookmarkCaps(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	var invalid ValidationError

	if _, err := st.CreateBookmark(ctx, "profile-default", "media-alpha", 1, strings.Repeat("é", MaxBookmarkNoteBytes/2), bookmarkFilter, time.Now()); err != nil {
		t.Fatalf("note at the byte cap refused: %v", err)
	}
	if _, err := st.CreateBookmark(ctx, "profile-default", "media-alpha", 1, strings.Repeat("a", MaxBookmarkNoteBytes+1), bookmarkFilter, time.Now()); !errors.As(err, &invalid) {
		t.Fatalf("oversized note = %v, want ValidationError", err)
	}
	for _, position := range []float64{-1, math.NaN(), math.Inf(1)} {
		if _, err := st.CreateBookmark(ctx, "profile-default", "media-alpha", position, "", bookmarkFilter, time.Now()); !errors.As(err, &invalid) {
			t.Fatalf("position %v = %v, want ValidationError", position, err)
		}
	}
	player, err := st.CreateProfile(ctx, "Player", ProfilePlayer, bookmarkFilter)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateBookmark(ctx, player.ID, "media-alpha", 1, "", bookmarkFilter, time.Now()); !errors.As(err, &invalid) {
		t.Fatalf("player Profile bookmark = %v, want ValidationError", err)
	}

	// Fill to one under the cap directly, then the last fits and the next
	// is refused with the limit in the message.
	tx, err := st.eventsW.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < MaxBookmarksPerProfile-1; i++ {
		if _, err := tx.ExecContext(ctx, `INSERT INTO bookmark(id, profile_id, media_id, position_seconds, note, created_at_ms, updated_at_ms)
			VALUES (?, 'profile-default', 'media-alpha', ?, '', 1, 1)`, fmt.Sprintf("bookmark-fill-%d", i), i); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateBookmark(ctx, "profile-default", "media-alpha", 1, "", bookmarkFilter, time.Now()); err != nil {
		t.Fatalf("bookmark at the cap refused: %v", err)
	}
	_, err = st.CreateBookmark(ctx, "profile-default", "media-alpha", 1, "", bookmarkFilter, time.Now())
	if !errors.As(err, &invalid) || !strings.Contains(err.Error(), fmt.Sprint(MaxBookmarksPerProfile)) {
		t.Fatalf("bookmark over the cap = %v, want a ValidationError naming the limit", err)
	}
	other, err := st.CreateProfile(ctx, "Other", ProfileAdult, bookmarkFilter)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateBookmark(ctx, other.ID, "media-alpha", 1, "", bookmarkFilter, time.Now()); err != nil {
		t.Fatalf("one Profile's cap blocked another: %v", err)
	}
}

func TestBookmarksExportAndDeleteWithMyData(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	other, err := st.CreateProfile(ctx, "Other", ProfileAdult, bookmarkFilter)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateBookmark(ctx, "profile-default", "media-alpha", 3, "keep", bookmarkFilter, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateBookmark(ctx, other.ID, "media-alpha", 4, "", bookmarkFilter, time.Now()); err != nil {
		t.Fatal(err)
	}
	export, err := st.ExportMyEngagement(ctx, "profile-default", bookmarkFilter)
	if err != nil {
		t.Fatal(err)
	}
	if len(export.Bookmarks) != 1 || export.Bookmarks[0].Note != "keep" {
		t.Fatalf("My Data export bookmarks = %+v", export.Bookmarks)
	}
	countFor := func(profileID ProfileID) int {
		t.Helper()
		var count int
		if err := st.eventsR.QueryRowContext(ctx, `SELECT COUNT(*) FROM bookmark WHERE profile_id = ?`, profileID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	deleteEntry := func(op string, profileID ProfileID, scope MyDataDeleteScope) ActivityEntry {
		return ActivityEntry{OperationID: op, OccurredAt: time.Unix(200, 0).UTC(), Action: ActivityMyDataDelete, ProfileID: profileID, TargetType: string(scope)}
	}
	if _, err := st.DeleteMyEngagementAudited(ctx, other.ID, MyDataDeleteAll, "", bookmarkFilter, deleteEntry("op-all", other.ID, MyDataDeleteAll), nil); err != nil {
		t.Fatal(err)
	}
	if n := countFor(other.ID); n != 0 {
		t.Fatalf("My Data delete-all left %d bookmarks", n)
	}
	if _, err := st.DeleteMyEngagementAudited(ctx, "profile-default", MyDataDeleteMedia, "media-alpha", bookmarkFilter, deleteEntry("op-media", "profile-default", MyDataDeleteMedia), nil); err != nil {
		t.Fatal(err)
	}
	if n := countFor("profile-default"); n != 0 {
		t.Fatalf("per-Media history delete left %d bookmarks", n)
	}
}

func TestPruneOrphanedEngagementRowsDropsOrphanBookmarks(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	if _, err := st.CreateBookmark(ctx, "profile-default", "media-alpha", 1, "", bookmarkFilter, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.eventsW.ExecContext(ctx, `INSERT INTO bookmark(id, profile_id, media_id, position_seconds, note, created_at_ms, updated_at_ms)
		VALUES ('bookmark-orphan', 'profile-default', 'media-missing', 1, '', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PruneOrphanedEngagementRows(ctx); err != nil {
		t.Fatal(err)
	}
	if got := countEventRows(t, st, "bookmark", "media-missing"); got != 0 {
		t.Fatalf("orphaned bookmark rows = %d, want 0", got)
	}
	if got := countEventRows(t, st, "bookmark", "media-alpha"); got != 1 {
		t.Fatalf("live bookmark rows = %d, want 1", got)
	}
}
