package graph

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

const (
	itemReportFields      = `id mediaID mediaTitle libraryID category comment status reporterProfileID reporterName createdAt updatedAt resolvedAt comments { id authorName body createdAt }`
	reportItemMutation    = `{"query":"mutation R($m: String!, $c: String!, $t: String) { reportItemProblem(mediaID: $m, category: $c, comment: $t) { ` + itemReportFields + ` } }","variables":%s}`
	myItemReportsQuery    = `{"query":"query { myItemReports { ` + itemReportFields + ` } }"}`
	itemReportsQuery      = `{"query":"query Q($s: String) { itemReports(status: $s) { ` + itemReportFields + ` } }","variables":%s}`
	commentItemMutation   = `{"query":"mutation C($id: String!, $b: String!) { commentItemReport(id: $id, body: $b) { ` + itemReportFields + ` } }","variables":%s}`
	setItemStatusMutation = `{"query":"mutation S($id: String!, $s: String!) { setItemReportStatus(id: $id, status: $s) { ` + itemReportFields + ` } }","variables":%s}`
	itemReportInboxQuery  = `{"query":"query { notifications { id kind title body ref } }"}`
)

func decodeItemReportField[T any](t *testing.T, data map[string]json.RawMessage, field string) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(data[field], &out); err != nil {
		t.Fatalf("decode %s: %v (%s)", field, err, data[field])
	}
	return out
}

func reportItem(t *testing.T, handler *Handler, authorize func(*http.Request), mediaID, category, comment string) (ItemReportInfo, []graphError) {
	t.Helper()
	vars, _ := json.Marshal(map[string]string{"m": mediaID, "c": category, "t": comment})
	data, errs := post(t, handler, fmt.Sprintf(reportItemMutation, vars), authorize)
	if len(errs) != 0 {
		return ItemReportInfo{}, errs
	}
	return decodeItemReportField[ItemReportInfo](t, data, "reportItemProblem"), nil
}

func itemReportInbox(t *testing.T, handler *Handler, authorize func(*http.Request)) []NotificationInfo {
	t.Helper()
	data, errs := post(t, handler, itemReportInboxQuery, authorize)
	if len(errs) != 0 {
		t.Fatalf("notifications errors = %#v", errs)
	}
	var out []NotificationInfo
	for _, n := range decodeItemReportField[[]NotificationInfo](t, data, "notifications") {
		if n.Kind == string(store.NotificationItemReport) {
			out = append(out, n)
		}
	}
	return out
}

// A Profile reports a problem; an admin lists, comments, resolves and reopens
// it. The reporter is told about the comment and the resolve only.
// feature:item-problem-reports
func TestItemReportLifecycleNotifiesReporter(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	openManagerAdminSession(t, st)

	report, errs := reportItem(t, handler, authorizeManaged, "media-alpha", "subtitles", "  Out of sync after the intro  ")
	if len(errs) != 0 {
		t.Fatalf("reportItemProblem errors = %#v", errs)
	}
	if report.Status != "open" || report.Category != "subtitles" || report.Comment != "Out of sync after the intro" ||
		report.MediaID != "media-alpha" || report.ReporterProfileID != "profile-managed" || report.ResolvedAt != "" {
		t.Fatalf("report = %+v", report)
	}

	data, errs := post(t, handler, fmt.Sprintf(itemReportsQuery, `{"s":"open"}`), authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("itemReports errors = %#v", errs)
	}
	listed := decodeItemReportField[[]ItemReportInfo](t, data, "itemReports")
	if len(listed) != 1 || listed[0].ID != report.ID || listed[0].ReporterName == "" {
		t.Fatalf("admin list = %+v", listed)
	}

	vars, _ := json.Marshal(map[string]string{"id": report.ID, "b": "Replaced the subtitle file."})
	data, errs = post(t, handler, fmt.Sprintf(commentItemMutation, vars), authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("commentItemReport errors = %#v", errs)
	}
	commented := decodeItemReportField[ItemReportInfo](t, data, "commentItemReport")
	if len(commented.Comments) != 1 || commented.Comments[0].Body != "Replaced the subtitle file." {
		t.Fatalf("commented report = %+v", commented)
	}
	inbox := itemReportInbox(t, handler, authorizeManaged)
	if len(inbox) != 1 || inbox[0].Ref != report.ID || inbox[0].Body != "Replaced the subtitle file." || inbox[0].Title == "" {
		t.Fatalf("inbox after comment = %+v", inbox)
	}

	for _, status := range []string{"resolved", "resolved", "open"} {
		vars, _ := json.Marshal(map[string]string{"id": report.ID, "s": status})
		data, errs := post(t, handler, fmt.Sprintf(setItemStatusMutation, vars), authorizeManager)
		if len(errs) != 0 {
			t.Fatalf("setItemReportStatus(%s) errors = %#v", status, errs)
		}
		if got := decodeItemReportField[ItemReportInfo](t, data, "setItemReportStatus"); got.Status != status {
			t.Fatalf("status = %q, want %q", got.Status, status)
		}
	}
	inbox = itemReportInbox(t, handler, authorizeManaged)
	if len(inbox) != 2 {
		t.Fatalf("want one comment and one resolve notice, got %+v", inbox)
	}
	if inbox[0].Body == "" {
		t.Fatalf("a resolve notice must render its localized body, got %+v", inbox[0])
	}
	if got := itemReportInbox(t, handler, authorizeViewer); len(got) != 0 {
		t.Fatalf("another Profile must not see the reporter's notices, got %+v", got)
	}
}

// myItemReports is recipient-gated and reveal-filtered; the admin list is
// reveal-filtered too.
// feature:item-problem-reports
func TestItemReportReadsAreRecipientGatedAndRevealFiltered(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	openManagerAdminSession(t, st)

	if _, errs := reportItem(t, handler, authorizeRevealed, "media-archive", "video", ""); len(errs) != 0 {
		t.Fatalf("revealed report errors = %#v", errs)
	}
	if _, errs := reportItem(t, handler, authorizeViewer, "media-alpha", "audio", ""); len(errs) != 0 {
		t.Fatalf("viewer report errors = %#v", errs)
	}

	mine := func(authorize func(*http.Request)) []ItemReportInfo {
		data, errs := post(t, handler, myItemReportsQuery, authorize)
		if len(errs) != 0 {
			t.Fatalf("myItemReports errors = %#v", errs)
		}
		return decodeItemReportField[[]ItemReportInfo](t, data, "myItemReports")
	}
	if got := mine(authorizeRevealed); len(got) != 2 {
		t.Fatalf("revealed session sees %d of its Profile's reports, want 2", len(got))
	}
	if got := mine(authorizeViewer); len(got) != 1 || got[0].MediaID != "media-alpha" {
		t.Fatalf("unrevealed session must not see the restricted item's report, got %+v", got)
	}
	if got := mine(authorizeManaged); len(got) != 0 {
		t.Fatalf("another Profile's reports leaked: %+v", got)
	}

	data, errs := post(t, handler, fmt.Sprintf(itemReportsQuery, `{}`), authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("itemReports errors = %#v", errs)
	}
	if got := decodeItemReportField[[]ItemReportInfo](t, data, "itemReports"); len(got) != 1 || got[0].MediaID != "media-alpha" {
		t.Fatalf("unrevealed admin list = %+v", got)
	}
}

// feature:item-problem-reports
func TestItemReportRefusals(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)

	if _, errs := reportItem(t, handler, authorizeViewer, "media-archive", "video", ""); len(errs) == 0 || errs[0].Extensions.Code != ErrorCodeNotFound {
		t.Fatalf("hidden item: errors = %#v, want NOT_FOUND", errs)
	}
	if _, errs := reportItem(t, handler, authorizeViewer, "media-alpha", "buffering", ""); len(errs) == 0 || errs[0].Extensions.Code != ErrorCodeInvalid {
		t.Fatalf("unknown category: errors = %#v, want INVALID", errs)
	}
	report, errs := reportItem(t, handler, authorizeViewer, "media-alpha", "metadata", "")
	if len(errs) != 0 {
		t.Fatal(errs)
	}

	// Admin fields need an Admin Session: without one they are refused.
	for _, body := range []string{
		fmt.Sprintf(itemReportsQuery, `{}`),
		fmt.Sprintf(commentItemMutation, fmt.Sprintf(`{"id":%q,"b":"hi"}`, report.ID)),
		fmt.Sprintf(setItemStatusMutation, fmt.Sprintf(`{"id":%q,"s":"resolved"}`, report.ID)),
	} {
		if _, errs := post(t, handler, body, authorizeManager); len(errs) == 0 {
			t.Fatalf("admin field ran without an Admin Session: %s", body)
		}
	}
	openManagerAdminSession(t, st)
	if _, errs := post(t, handler, fmt.Sprintf(setItemStatusMutation, `{"id":"missing","s":"resolved"}`), authorizeManager); len(errs) == 0 || errs[0].Extensions.Code != ErrorCodeNotFound {
		t.Fatalf("unknown report: errors = %#v, want NOT_FOUND", errs)
	}
	if _, errs := post(t, handler, fmt.Sprintf(setItemStatusMutation, fmt.Sprintf(`{"id":%q,"s":"closed"}`, report.ID)), authorizeManager); len(errs) == 0 || errs[0].Extensions.Code != ErrorCodeInvalid {
		t.Fatalf("unknown status: errors = %#v, want INVALID", errs)
	}
	if got := itemReportInbox(t, handler, authorizeViewer); len(got) != 0 {
		t.Fatalf("refused writes must not notify, got %+v", got)
	}
}
