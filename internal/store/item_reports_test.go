package store

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestItemReportValidation(t *testing.T) {
	t.Parallel()
	st := openConformanceSeed(t)
	ctx := context.Background()
	all := LibraryFilter{Revealed: true, AllLibraries: true}
	if _, err := st.CreateItemReport(ctx, "profile-default", "media-alpha", "buffering", "", all); !errors.Is(err, ErrItemReportCategory) {
		t.Fatalf("unknown category error = %v", err)
	}
	if _, err := st.CreateItemReport(ctx, "profile-default", "media-alpha", ItemReportVideo, strings.Repeat("x", ItemReportTextLimit+1), all); !errors.Is(err, ErrItemReportTextTooLong) {
		t.Fatalf("long comment error = %v", err)
	}
	if _, err := st.CreateItemReport(ctx, "profile-default", "media-missing", ItemReportVideo, "", all); err == nil {
		t.Fatal("report on an unknown item succeeded")
	}
	if _, err := st.ItemReports(ctx, ItemReportQuery{Status: "closed"}, all); !errors.Is(err, ErrItemReportStatus) {
		t.Fatalf("unknown status error = %v", err)
	}
	report, err := st.CreateItemReport(ctx, "profile-default", "media-alpha", ItemReportVideo, "", all)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := st.AddItemReportComment(ctx, report.ID, "profile-default", "   ", all); !errors.Is(err, ErrItemReportCommentBody) {
		t.Fatalf("empty comment error = %v", err)
	}
	if _, _, _, err := st.SetItemReportStatus(ctx, report.ID, "closed", all); !errors.Is(err, ErrItemReportStatus) {
		t.Fatalf("unknown status change error = %v", err)
	}
}

func TestItemReportLifecycle(t *testing.T) {
	t.Parallel()
	st := openConformanceSeed(t)
	ctx := context.Background()
	all := LibraryFilter{Revealed: true, AllLibraries: true}
	report, err := st.CreateItemReport(ctx, "profile-default", "media-alpha", ItemReportSubtitles, "  out of sync  ", all)
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != ItemReportOpen || report.Category != ItemReportSubtitles || report.Comment != "out of sync" ||
		report.LibraryID != "library-local" || report.MediaTitle == "" || report.ReporterProfileID != "profile-default" {
		t.Fatalf("created report = %+v", report)
	}
	updated, comment, ok, err := st.AddItemReportComment(ctx, report.ID, "profile-default", "Looking into it", all)
	if err != nil || !ok {
		t.Fatalf("comment ok=%v err=%v", ok, err)
	}
	if len(updated.Comments) != 1 || updated.Comments[0].ID != comment.ID || updated.Comments[0].Body != "Looking into it" {
		t.Fatalf("comments = %+v", updated.Comments)
	}
	resolved, changed, ok, err := st.SetItemReportStatus(ctx, report.ID, ItemReportResolved, all)
	if err != nil || !ok || !changed || resolved.Status != ItemReportResolved || resolved.ResolvedAt.IsZero() {
		t.Fatalf("resolve = %+v changed=%v ok=%v err=%v", resolved, changed, ok, err)
	}
	if _, changed, _, err := st.SetItemReportStatus(ctx, report.ID, ItemReportResolved, all); err != nil || changed {
		t.Fatalf("repeat resolve changed=%v err=%v", changed, err)
	}
	reopened, changed, ok, err := st.SetItemReportStatus(ctx, report.ID, ItemReportOpen, all)
	if err != nil || !ok || !changed || reopened.Status != ItemReportOpen || !reopened.ResolvedAt.IsZero() {
		t.Fatalf("reopen = %+v changed=%v ok=%v err=%v", reopened, changed, ok, err)
	}
	open, err := st.ItemReports(ctx, ItemReportQuery{Status: ItemReportOpen}, all)
	if err != nil || len(open) != 1 || open[0].ID != report.ID || len(open[0].Comments) != 1 {
		t.Fatalf("open list = %+v err=%v", open, err)
	}
	resolvedList, err := st.ItemReports(ctx, ItemReportQuery{Status: ItemReportResolved}, all)
	if err != nil || len(resolvedList) != 0 {
		t.Fatalf("resolved list = %+v err=%v", resolvedList, err)
	}
}

// TestItemReportRevealContract is the reveal-filtering conformance test for
// report reads, mirroring TestNotificationRevealContract: a report on an item
// in a restricted Library is absent for an unrevealed caller from the list, the
// single read and every admin write.
func TestItemReportRevealContract(t *testing.T) {
	t.Parallel()
	st := openConformanceSeed(t)
	ctx := context.Background()
	revealed := LibraryFilter{Revealed: true, AllLibraries: true}
	unrevealed := LibraryFilter{Revealed: false, AllLibraries: true}

	if _, err := st.CreateItemReport(ctx, "profile-default", "media-archive", ItemReportVideo, "", unrevealed); err == nil {
		t.Fatal("an unrevealed caller reported a restricted item")
	}
	restricted, err := st.CreateItemReport(ctx, "profile-default", "media-archive", ItemReportVideo, "", revealed)
	if err != nil {
		t.Fatal(err)
	}
	public, err := st.CreateItemReport(ctx, "profile-default", "media-alpha", ItemReportAudio, "", revealed)
	if err != nil {
		t.Fatal(err)
	}

	list, err := st.ItemReports(ctx, ItemReportQuery{Limit: 1}, unrevealed)
	if err != nil || len(list) != 1 || list[0].ID != public.ID {
		t.Fatalf("unrevealed list = %+v err=%v (filter must apply before the limit)", list, err)
	}
	if _, ok, err := st.ItemReportByID(ctx, restricted.ID, "", unrevealed); ok || err != nil {
		t.Fatalf("unrevealed single read ok=%v err=%v", ok, err)
	}
	if _, _, ok, err := st.AddItemReportComment(ctx, restricted.ID, "profile-default", "hidden", unrevealed); ok || err != nil {
		t.Fatalf("unrevealed comment ok=%v err=%v", ok, err)
	}
	if _, _, ok, err := st.SetItemReportStatus(ctx, restricted.ID, ItemReportResolved, unrevealed); ok || err != nil {
		t.Fatalf("unrevealed resolve ok=%v err=%v", ok, err)
	}
	got, ok, err := st.ItemReportByID(ctx, restricted.ID, "", revealed)
	if err != nil || !ok || got.Status != ItemReportOpen || len(got.Comments) != 0 {
		t.Fatalf("restricted report changed by an unrevealed caller: %+v ok=%v err=%v", got, ok, err)
	}
	revealedList, err := st.ItemReports(ctx, ItemReportQuery{}, revealed)
	if err != nil || len(revealedList) != 2 {
		t.Fatalf("revealed list = %+v err=%v", revealedList, err)
	}
	none, err := st.ItemReports(ctx, ItemReportQuery{}, LibraryFilter{})
	if err != nil || len(none) != 0 {
		t.Fatalf("zero-grant list = %+v err=%v", none, err)
	}
}

func TestItemReportRecipientGating(t *testing.T) {
	t.Parallel()
	st := openConformanceSeed(t)
	ctx := context.Background()
	all := LibraryFilter{Revealed: true, AllLibraries: true}
	report, err := st.CreateItemReport(ctx, "profile-default", "media-alpha", ItemReportMetadata, "", all)
	if err != nil {
		t.Fatal(err)
	}
	mine, err := st.ItemReports(ctx, ItemReportQuery{Reporter: "profile-default"}, all)
	if err != nil || len(mine) != 1 || mine[0].ID != report.ID {
		t.Fatalf("own list = %+v err=%v", mine, err)
	}
	theirs, err := st.ItemReports(ctx, ItemReportQuery{Reporter: "profile-managed"}, all)
	if err != nil || len(theirs) != 0 {
		t.Fatalf("other Profile's list = %+v err=%v", theirs, err)
	}
	if _, ok, err := st.ItemReportByID(ctx, report.ID, "profile-managed", all); ok || err != nil {
		t.Fatalf("other Profile's single read ok=%v err=%v", ok, err)
	}
}

func TestItemReportRefusesEncryptedLibraryItem(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	libraryID := LibraryID("library-local")
	if err := st.SetLibraryBacking(ctx, libraryID, false, true); err != nil {
		t.Fatalf("SetLibraryBacking: %v", err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, libraryID, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatalf("UnsealEncryptedLibraryDB: %v", err)
	}
	media, _, err := st.ImportMediaFile(ctx, encryptedImport(libraryID, "sha256:item-report-encrypted", "/enc/report.mkv"))
	if err != nil {
		t.Fatalf("ImportMediaFile: %v", err)
	}
	filter := LibraryFilter{AllowedIDs: []LibraryID{libraryID}}
	if _, err := st.CreateItemReport(ctx, "profile-default", media.ID, ItemReportVideo, "", filter); !errors.Is(err, ErrItemReportUnavailable) {
		t.Fatalf("encrypted item report error = %v, want %v", err, ErrItemReportUnavailable)
	}
}

func TestItemReportFollowsTrashedItem(t *testing.T) {
	t.Parallel()
	st := openConformanceSeed(t)
	ctx := context.Background()
	all := LibraryFilter{Revealed: true, AllLibraries: true}
	report, err := st.CreateItemReport(ctx, "profile-default", "media-alpha", ItemReportOther, "", all)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE media SET trashed_at_ms = 1 WHERE id = 'media-alpha'`); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.ItemReportByID(ctx, report.ID, "", all); ok || err != nil {
		t.Fatalf("report on a trashed item ok=%v err=%v", ok, err)
	}
}
