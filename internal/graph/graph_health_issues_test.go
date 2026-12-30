package graph

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestLibraryHealthIssuesAdminPagination(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := context.Background()
	lib, err := st.CreateLibrary(ctx, "Health issues", false, "issue-plugin", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"Story Part 1", "Story Part 2"} {
		if _, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: lib.ID, Path: "/story/" + title + ".m4b", Title: title,
			Container: "m4b", Codec: "aac", ContentFingerprint: "sha256:" + title,
		}); err != nil {
			t.Fatal(err)
		}
	}
	h := newTestHandlerWithStore(st)
	query := `query Issues($pluginID:String!,$kind:String!,$limit:Int,$offset:Int) {
		libraryHealthIssues(pluginID:$pluginID,kind:$kind,limit:$limit,offset:$offset) {
			items { id libraryID title credit coverURL reason }
			counts
		}
	}`
	vars := map[string]any{"pluginID": "issue-plugin", "kind": "suspected-split", "limit": 1, "offset": 0}
	if res := postGraphJSON(t, h, authorizeManager, query, vars); len(res.Errors) == 0 || !strings.Contains(res.Errors[0].Message, "admin session required") {
		t.Fatalf("query without Admin Session: %+v", res)
	}
	openManagerAdminSession(t, st)
	if res := postGraphJSON(t, h, authorizeViewer, query, vars); len(res.Errors) == 0 {
		t.Fatalf("query as viewer succeeded: %+v", res)
	}
	for i, want := range []string{"Story Part 1", "Story Part 2"} {
		vars["offset"] = i
		var page LibraryHealthIssuePageInfo
		execGraph(t, h, authorizeManager, query, vars, "libraryHealthIssues", &page)
		if len(page.Items) != 1 || page.Items[0].Title != want || page.Items[0].LibraryID != string(lib.ID) {
			t.Fatalf("page %d: %+v, want %s", i, page, want)
		}
		if page.Counts[store.IssueMissingCover] != 2 || page.Counts[store.IssueUnmatched] != 2 ||
			page.Counts[store.IssueSuspectedSplit] != 2 || len(page.Counts) != 4 {
			t.Fatalf("page %d counts: %v", i, page.Counts)
		}
	}
	vars["kind"] = "unknown"
	if res := postGraphJSON(t, h, authorizeManager, query, vars); len(res.Errors) != 1 || res.Errors[0].Extensions.Code != ErrorCodeInvalid {
		t.Fatalf("query with unknown kind: %+v", res)
	}
}

func TestLibraryHealthIssuesRefusalLookup(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := context.Background()
	target, err := st.QueueUnmatchedRecord(ctx, store.UnmatchedRecord{
		Origin: store.UnmatchedOriginScan, LibraryID: "library-local", SourceHandle: "/records/target",
		CandidateTitle: "Target", FailureReason: "ambiguous",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.QueueUnmatchedRecord(ctx, store.UnmatchedRecord{
		Origin: store.UnmatchedOriginScan, LibraryID: "library-local", SourceHandle: "/records/other",
	}); err != nil {
		t.Fatal(err)
	}
	h := newTestHandlerWithStore(st)
	query := `query Pending($recordID:String) { unmatchedRecords(recordID:$recordID) { id candidateTitle failureReason } }`
	vars := map[string]any{"recordID": target}
	var out []UnmatchedRecordInfo
	execGraph(t, h, authorizeManager, query, vars, "unmatchedRecords", &out)
	if len(out) != 1 || out[0].ID != target || out[0].CandidateTitle != "Target" || out[0].FailureReason != "ambiguous" {
		t.Fatalf("targeted record: %+v", out)
	}
	if _, err := st.ResolveUnmatchedRecord(ctx, target, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	execGraph(t, h, authorizeManager, query, vars, "unmatchedRecords", &out)
	if len(out) != 0 {
		t.Fatalf("resolved record reappeared: %+v", out)
	}
}
