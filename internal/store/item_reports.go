package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// Item problem reports (CORE-4256). A Profile reports a problem with one Media
// item under a closed category; admins comment, resolve and reopen. Every read
// is reveal-filtered through the caller's LibraryFilter exactly like the
// notification inbox: a report on an item the caller cannot see is absent,
// before the limit applies. The reporter's own read is also recipient-gated.

// NotificationItemReport tells a reporter that an admin commented on or
// resolved its problem report. Ref is the report ID; LibraryID is the reported
// item's Library, so the notice hides with the item.
const NotificationItemReport NotificationKind = "item-report"

// ItemReportCategory is the closed problem vocabulary.
type ItemReportCategory string

const (
	ItemReportVideo     ItemReportCategory = "video"
	ItemReportAudio     ItemReportCategory = "audio"
	ItemReportSubtitles ItemReportCategory = "subtitles"
	ItemReportMetadata  ItemReportCategory = "metadata"
	ItemReportOther     ItemReportCategory = "other"
)

// ItemReportCategories lists every category in display order.
var ItemReportCategories = []ItemReportCategory{
	ItemReportVideo, ItemReportAudio, ItemReportSubtitles, ItemReportMetadata, ItemReportOther,
}

// ItemReportStatus is open or resolved.
type ItemReportStatus string

const (
	ItemReportOpen     ItemReportStatus = "open"
	ItemReportResolved ItemReportStatus = "resolved"
)

// ItemReportTextLimit bounds a report comment and an admin comment, in runes.
const ItemReportTextLimit = 2000

const (
	ErrItemReportCategory    = ValidationError("invalid item report category")
	ErrItemReportStatus      = ValidationError("invalid item report status")
	ErrItemReportTextTooLong = ValidationError("item report text is too long")
	ErrItemReportCommentBody = ValidationError("item report comment is required")
	ErrItemReportUnavailable = ValidationError("item reports are not available for this library")
)

// ItemReport is one problem report with its admin comments, oldest first.
type ItemReport struct {
	ID                string
	MediaID           MediaID
	MediaTitle        string
	LibraryID         LibraryID
	ReporterProfileID ProfileID
	Category          ItemReportCategory
	Comment           string
	Status            ItemReportStatus
	CreatedAt         time.Time
	UpdatedAt         time.Time
	ResolvedAt        time.Time
	Comments          []ItemReportComment
}

// ItemReportComment is one admin comment on a report.
type ItemReportComment struct {
	ID              string
	AuthorProfileID ProfileID
	Body            string
	CreatedAt       time.Time
}

// ItemReportQuery selects reports. Reporter "" means every Profile (the admin
// list); Status "" means both states.
type ItemReportQuery struct {
	Reporter ProfileID
	Status   ItemReportStatus
	Limit    int
}

func validItemReportCategory(c ItemReportCategory) bool {
	for _, known := range ItemReportCategories {
		if c == known {
			return true
		}
	}
	return false
}

func validItemReportText(text string) error {
	if utf8.RuneCountInString(text) > ItemReportTextLimit {
		return ErrItemReportTextTooLong
	}
	return nil
}

// CreateItemReport files an open report by reporter on a Media item the
// caller's filter can see. A hidden or unknown item fails as "media not found";
// an item outside the shared catalog (an encrypted Library) is refused.
func (s *Store) CreateItemReport(ctx context.Context, reporter ProfileID, mediaID MediaID, category ItemReportCategory, comment string, filter LibraryFilter) (ItemReport, error) {
	if reporter == "" {
		return ItemReport{}, ValidationError("reporter profile ID is required")
	}
	if !validItemReportCategory(category) {
		return ItemReport{}, ErrItemReportCategory
	}
	comment = strings.TrimSpace(comment)
	if err := validItemReportText(comment); err != nil {
		return ItemReport{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ItemReport{}, err
	}
	media, err := s.visibleMediaSQL(ctx, mediaID, filter)
	if err != nil {
		return ItemReport{}, err
	}
	now := time.Now().UTC().UnixMilli()
	id := rand.Text()
	result, err := s.catalogW.ExecContext(ctx, `
		INSERT INTO item_report
			(id, media_id, library_id, reporter_profile_id, category, comment, status, created_at_ms, updated_at_ms)
		SELECT ?, ?, ?, ?, ?, ?, 'open', ?, ?
		WHERE EXISTS (SELECT 1 FROM media WHERE id = ? AND library_id = ?)`,
		id, string(media.ID), string(media.LibraryID), string(reporter), string(category), comment, now, now,
		string(media.ID), string(media.LibraryID))
	if err != nil {
		return ItemReport{}, err
	}
	if count, err := result.RowsAffected(); err != nil || count == 0 {
		if err != nil {
			return ItemReport{}, err
		}
		return ItemReport{}, ErrItemReportUnavailable
	}
	report, ok, err := s.itemReportLocked(ctx, id, "", filter)
	if err != nil {
		return ItemReport{}, err
	}
	if !ok {
		return ItemReport{}, ValidationError("media not found")
	}
	return report, nil
}

// ItemReports lists reports newest first, reveal-filtered through filter and,
// when q.Reporter is set, gated to that Profile's reports.
func (s *Store) ItemReports(ctx context.Context, q ItemReportQuery, filter LibraryFilter) ([]ItemReport, error) {
	if q.Status != "" && q.Status != ItemReportOpen && q.Status != ItemReportResolved {
		return nil, ErrItemReportStatus
	}
	if q.Limit <= 0 {
		q.Limit = 50
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	where, args, err := s.itemReportVisibilityClause(ctx, q.Reporter, filter)
	if err != nil {
		return nil, err
	}
	if q.Status != "" {
		where += " AND r.status = ?"
		args = append(args, string(q.Status))
	}
	args = append(args, q.Limit)
	rows, err := s.catalogR.QueryContext(ctx, itemReportSelect+where+`
		ORDER BY r.created_at_ms DESC, r.id DESC
		LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	out := []ItemReport{}
	for rows.Next() {
		report, err := scanItemReport(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, report)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Comments, err = s.itemReportCommentsLocked(ctx, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ItemReportByID returns one visible report. Unknown, hidden and (with a
// reporter set) other-Profile reports all return ok=false, so the ID is no
// existence oracle.
func (s *Store) ItemReportByID(ctx context.Context, id string, reporter ProfileID, filter LibraryFilter) (ItemReport, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ItemReport{}, false, err
	}
	return s.itemReportLocked(ctx, id, reporter, filter)
}

// AddItemReportComment appends an admin comment to a visible report and
// returns the updated report; ok=false when the report is not visible.
func (s *Store) AddItemReportComment(ctx context.Context, id string, author ProfileID, body string, filter LibraryFilter) (ItemReport, ItemReportComment, bool, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return ItemReport{}, ItemReportComment{}, false, ErrItemReportCommentBody
	}
	if err := validItemReportText(body); err != nil {
		return ItemReport{}, ItemReportComment{}, false, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ItemReport{}, ItemReportComment{}, false, err
	}
	if _, ok, err := s.itemReportLocked(ctx, id, "", filter); !ok || err != nil {
		return ItemReport{}, ItemReportComment{}, false, err
	}
	comment := ItemReportComment{ID: rand.Text(), AuthorProfileID: author, Body: body, CreatedAt: time.Now().UTC()}
	ms := comment.CreatedAt.UnixMilli()
	comment.CreatedAt = time.UnixMilli(ms).UTC()
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return ItemReport{}, ItemReportComment{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO item_report_comment (id, report_id, author_profile_id, body, created_at_ms)
		VALUES (?, ?, ?, ?, ?)`, comment.ID, id, string(author), body, ms); err != nil {
		return ItemReport{}, ItemReportComment{}, false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE item_report SET updated_at_ms = ? WHERE id = ?`, ms, id); err != nil {
		return ItemReport{}, ItemReportComment{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return ItemReport{}, ItemReportComment{}, false, err
	}
	report, ok, err := s.itemReportLocked(ctx, id, "", filter)
	return report, comment, ok, err
}

// SetItemReportStatus resolves or reopens a visible report. changed is false
// when the report already had that status; ok is false when it is not visible.
func (s *Store) SetItemReportStatus(ctx context.Context, id string, status ItemReportStatus, filter LibraryFilter) (report ItemReport, changed, ok bool, err error) {
	if status != ItemReportOpen && status != ItemReportResolved {
		return ItemReport{}, false, false, ErrItemReportStatus
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ItemReport{}, false, false, err
	}
	if _, ok, err := s.itemReportLocked(ctx, id, "", filter); !ok || err != nil {
		return ItemReport{}, false, false, err
	}
	now := time.Now().UTC().UnixMilli()
	var resolved any
	if status == ItemReportResolved {
		resolved = now
	}
	result, err := s.catalogW.ExecContext(ctx, `
		UPDATE item_report SET status = ?, resolved_at_ms = ?, updated_at_ms = ?
		WHERE id = ? AND status <> ?`, string(status), resolved, now, id, string(status))
	if err != nil {
		return ItemReport{}, false, false, err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return ItemReport{}, false, false, err
	}
	report, ok, err = s.itemReportLocked(ctx, id, "", filter)
	return report, count != 0, ok, err
}

const itemReportSelect = `
	SELECT r.id, r.media_id, m.title, r.library_id, r.reporter_profile_id, r.category, r.comment,
		r.status, r.created_at_ms, r.updated_at_ms, r.resolved_at_ms
	FROM item_report r
	JOIN media m ON m.id = r.media_id AND m.library_id = r.library_id
	WHERE `

// itemReportVisibilityClause scopes a report read to the Libraries filter can
// see, then to Media the filter's certification gate passes and that are not
// in the trash, the same gate the item's detail read applies. A reporter
// narrows the read to that Profile's reports.
func (s *Store) itemReportVisibilityClause(ctx context.Context, reporter ProfileID, filter LibraryFilter) (string, []any, error) {
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return "", nil, err
	}
	visible := []string{}
	args := []any{}
	for _, library := range libraries {
		if libraryVisible(library, filter) {
			visible = append(visible, "?")
			args = append(args, library.ID)
		}
	}
	if len(visible) == 0 {
		return "0", nil, nil
	}
	where := "r.library_id IN (" + strings.Join(visible, ", ") + ") AND m.trashed_at_ms IS NULL"
	certification, certArgs := certificationFilterSQL(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	where += certification
	args = append(args, certArgs...)
	if reporter != "" {
		where += " AND r.reporter_profile_id = ?"
		args = append(args, string(reporter))
	}
	return where, args, nil
}

func (s *Store) itemReportLocked(ctx context.Context, id string, reporter ProfileID, filter LibraryFilter) (ItemReport, bool, error) {
	if strings.TrimSpace(id) == "" {
		return ItemReport{}, false, ValidationError("item report ID is required")
	}
	where, args, err := s.itemReportVisibilityClause(ctx, reporter, filter)
	if err != nil {
		return ItemReport{}, false, err
	}
	args = append(args, id)
	report, err := scanItemReport(s.catalogR.QueryRowContext(ctx, itemReportSelect+where+" AND r.id = ?", args...))
	if errors.Is(err, sql.ErrNoRows) {
		return ItemReport{}, false, nil
	}
	if err != nil {
		return ItemReport{}, false, err
	}
	if report.Comments, err = s.itemReportCommentsLocked(ctx, id); err != nil {
		return ItemReport{}, false, err
	}
	return report, true, nil
}

func (s *Store) itemReportCommentsLocked(ctx context.Context, reportID string) ([]ItemReportComment, error) {
	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT id, author_profile_id, body, created_at_ms
		FROM item_report_comment
		WHERE report_id = ?
		ORDER BY created_at_ms, id`, reportID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ItemReportComment{}
	for rows.Next() {
		var c ItemReportComment
		var author string
		var createdMS int64
		if err := rows.Scan(&c.ID, &author, &c.Body, &createdMS); err != nil {
			return nil, err
		}
		c.AuthorProfileID = ProfileID(author)
		c.CreatedAt = time.UnixMilli(createdMS).UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

func scanItemReport(row rowScanner) (ItemReport, error) {
	var r ItemReport
	var mediaID, libraryID, reporter, category, status string
	var createdMS, updatedMS int64
	var resolvedMS sql.NullInt64
	if err := row.Scan(&r.ID, &mediaID, &r.MediaTitle, &libraryID, &reporter, &category, &r.Comment,
		&status, &createdMS, &updatedMS, &resolvedMS); err != nil {
		return ItemReport{}, err
	}
	r.MediaID = MediaID(mediaID)
	r.LibraryID = LibraryID(libraryID)
	r.ReporterProfileID = ProfileID(reporter)
	r.Category = ItemReportCategory(category)
	r.Status = ItemReportStatus(status)
	r.CreatedAt = time.UnixMilli(createdMS).UTC()
	r.UpdatedAt = time.UnixMilli(updatedMS).UTC()
	if resolvedMS.Valid {
		r.ResolvedAt = time.UnixMilli(resolvedMS.Int64).UTC()
	}
	return r, nil
}
