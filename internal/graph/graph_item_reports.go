package graph

import (
	"context"
	"crypto/rand"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// Item problem reports (CORE-4256). A Profile reports a problem with a Media
// item it can see; admins list, comment on, resolve and reopen reports in the
// Console. Every read and write goes through the caller's LibraryFilter, so a
// report on an item the caller cannot see is absent, exactly like an inbox
// notification. myItemReports is also recipient-gated to the caller's own
// Profile. An admin comment and a resolve each drop an item-report
// notification in the reporter's inbox, anchored on the item's Library.

// ItemReportInfo is the wire shape of one problem report. Category and Status
// are closed-vocabulary codes the client maps to localized labels. Times are
// RFC3339; ResolvedAt is empty while the report is open.
type ItemReportInfo struct {
	ID                string                  `json:"id"`
	MediaID           string                  `json:"mediaID"`
	MediaTitle        string                  `json:"mediaTitle"`
	LibraryID         string                  `json:"libraryID"`
	Category          string                  `json:"category"`
	Comment           string                  `json:"comment"`
	Status            string                  `json:"status"`
	ReporterProfileID string                  `json:"reporterProfileID"`
	ReporterName      string                  `json:"reporterName"`
	CreatedAt         string                  `json:"createdAt"`
	UpdatedAt         string                  `json:"updatedAt"`
	ResolvedAt        string                  `json:"resolvedAt"`
	Comments          []ItemReportCommentInfo `json:"comments"`
}

// ItemReportCommentInfo is one admin comment on a report, oldest first.
type ItemReportCommentInfo struct {
	ID         string `json:"id"`
	AuthorName string `json:"authorName"`
	Body       string `json:"body"`
	CreatedAt  string `json:"createdAt"`
}

var errItemReportNotFound = clientError("item report not found")

// reportItemProblem files an open report on a visible item for the caller's
// Profile. A hidden or unknown item fails as not found.
func (h *Handler) reportItemProblem(ctx context.Context, scope auth.Scope, req request) (ItemReportInfo, error) {
	if h.store == nil {
		return ItemReportInfo{}, clientError("item reports unavailable")
	}
	if scope.ProfileID == "" {
		return ItemReportInfo{}, clientError("a session in a profile is required to report a problem")
	}
	mediaID := trimmedVariable(req, "mediaID")
	if mediaID == "" {
		return ItemReportInfo{}, clientError("mediaID is required")
	}
	category := store.ItemReportCategory(trimmedVariable(req, "category"))
	report, err := h.store.CreateItemReport(ctx, scope.ProfileID, store.MediaID(mediaID), category, stringVar(req, "comment"), scope.LibraryFilter())
	if err != nil {
		return ItemReportInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityItemReportCreate, "media", string(report.MediaID), report.LibraryID); err != nil {
		return ItemReportInfo{}, err
	}
	return h.itemReportInfo(ctx, report, nil)
}

// myItemReports lists the caller's own reports, newest first.
func (h *Handler) myItemReports(ctx context.Context, scope auth.Scope, req request) ([]ItemReportInfo, error) {
	if h.store == nil || scope.ProfileID == "" {
		return []ItemReportInfo{}, nil
	}
	reports, err := h.store.ItemReports(ctx, store.ItemReportQuery{
		Reporter: scope.ProfileID,
		Limit:    boundedIntVar(req, "limit", 50, 200),
	}, scope.LibraryFilter())
	if err != nil {
		return nil, err
	}
	return h.itemReportInfos(ctx, reports)
}

// itemReports is the Admin Session list of every Profile's reports, optionally
// narrowed to one status.
func (h *Handler) itemReports(ctx context.Context, scope auth.Scope, req request) ([]ItemReportInfo, error) {
	if h.store == nil {
		return []ItemReportInfo{}, nil
	}
	reports, err := h.store.ItemReports(ctx, store.ItemReportQuery{
		Status: store.ItemReportStatus(trimmedVariable(req, "status")),
		Limit:  boundedIntVar(req, "limit", 50, 200),
	}, scope.LibraryFilter())
	if err != nil {
		return nil, err
	}
	return h.itemReportInfos(ctx, reports)
}

// commentItemReport adds an admin comment and tells the reporter.
func (h *Handler) commentItemReport(ctx context.Context, scope auth.Scope, req request) (ItemReportInfo, error) {
	if h.store == nil {
		return ItemReportInfo{}, clientError("item reports unavailable")
	}
	id := trimmedVariable(req, "id")
	if id == "" {
		return ItemReportInfo{}, clientError("id is required")
	}
	report, comment, ok, err := h.store.AddItemReportComment(ctx, id, scope.ProfileID, stringVar(req, "body"), scope.LibraryFilter())
	if err != nil {
		return ItemReportInfo{}, err
	}
	if !ok {
		return ItemReportInfo{}, errItemReportNotFound
	}
	if err := h.logActivity(ctx, scope, store.ActivityItemReportComment, "item_report", report.ID, report.LibraryID); err != nil {
		return ItemReportInfo{}, err
	}
	if err := h.notifyItemReporter(ctx, report, comment.Body); err != nil {
		return ItemReportInfo{}, err
	}
	return h.itemReportInfo(ctx, report, nil)
}

// setItemReportStatus resolves or reopens a report. Only a change to resolved
// tells the reporter; a repeat of the current status changes nothing.
func (h *Handler) setItemReportStatus(ctx context.Context, scope auth.Scope, req request) (ItemReportInfo, error) {
	if h.store == nil {
		return ItemReportInfo{}, clientError("item reports unavailable")
	}
	id := trimmedVariable(req, "id")
	if id == "" {
		return ItemReportInfo{}, clientError("id is required")
	}
	status := store.ItemReportStatus(trimmedVariable(req, "status"))
	report, changed, ok, err := h.store.SetItemReportStatus(ctx, id, status, scope.LibraryFilter())
	if err != nil {
		return ItemReportInfo{}, err
	}
	if !ok {
		return ItemReportInfo{}, errItemReportNotFound
	}
	if changed {
		if err := h.logActivity(ctx, scope, store.ActivityItemReportStatus, "item_report", report.ID, report.LibraryID); err != nil {
			return ItemReportInfo{}, err
		}
		if status == store.ItemReportResolved {
			// An empty body renders as the localized "marked as resolved" text.
			if err := h.notifyItemReporter(ctx, report, ""); err != nil {
				return ItemReportInfo{}, err
			}
		}
	}
	return h.itemReportInfo(ctx, report, nil)
}

// notifyItemReporter drops an item-report notification in the reporter's
// inbox. The report's Library is the reveal anchor, so the notice hides with
// the item.
func (h *Handler) notifyItemReporter(ctx context.Context, report store.ItemReport, body string) error {
	return h.store.CreateNotification(ctx, store.Notification{
		ID:                 rand.Text(),
		RecipientProfileID: report.ReporterProfileID,
		Kind:               store.NotificationItemReport,
		Title:              storedNotificationTitle(store.NotificationItemReport),
		Body:               body,
		LibraryID:          report.LibraryID,
		Ref:                report.ID,
	})
}

func (h *Handler) itemReportInfos(ctx context.Context, reports []store.ItemReport) ([]ItemReportInfo, error) {
	out := make([]ItemReportInfo, 0, len(reports))
	if len(reports) == 0 {
		return out, nil
	}
	names, err := h.profileNames(ctx)
	if err != nil {
		return nil, err
	}
	for _, report := range reports {
		info, err := h.itemReportInfo(ctx, report, names)
		if err != nil {
			return nil, err
		}
		out = append(out, info)
	}
	return out, nil
}

// itemReportInfo renders one report; names is loaded when nil.
func (h *Handler) itemReportInfo(ctx context.Context, report store.ItemReport, names map[store.ProfileID]string) (ItemReportInfo, error) {
	if names == nil {
		var err error
		if names, err = h.profileNames(ctx); err != nil {
			return ItemReportInfo{}, err
		}
	}
	info := ItemReportInfo{
		ID:                report.ID,
		MediaID:           string(report.MediaID),
		MediaTitle:        report.MediaTitle,
		LibraryID:         string(report.LibraryID),
		Category:          string(report.Category),
		Comment:           report.Comment,
		Status:            string(report.Status),
		ReporterProfileID: string(report.ReporterProfileID),
		ReporterName:      names[report.ReporterProfileID],
		CreatedAt:         report.CreatedAt.Format(time.RFC3339),
		UpdatedAt:         report.UpdatedAt.Format(time.RFC3339),
		Comments:          make([]ItemReportCommentInfo, 0, len(report.Comments)),
	}
	if !report.ResolvedAt.IsZero() {
		info.ResolvedAt = report.ResolvedAt.Format(time.RFC3339)
	}
	for _, c := range report.Comments {
		info.Comments = append(info.Comments, ItemReportCommentInfo{
			ID: c.ID, AuthorName: names[c.AuthorProfileID], Body: c.Body, CreatedAt: c.CreatedAt.Format(time.RFC3339),
		})
	}
	return info, nil
}
