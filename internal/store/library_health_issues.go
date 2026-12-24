package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
)

type LibraryIssueKind string

const (
	IssueMissingCover   LibraryIssueKind = "missing-cover"
	IssueUnmatched      LibraryIssueKind = "unmatched"
	IssueScanRefusal    LibraryIssueKind = "scan-refusal"
	IssueSuspectedSplit LibraryIssueKind = "suspected-split"
)

func (k LibraryIssueKind) Valid() bool {
	switch k {
	case IssueMissingCover, IssueUnmatched, IssueScanRefusal, IssueSuspectedSplit:
		return true
	default:
		return false
	}
}

type LibraryIssue struct {
	ID        string
	LibraryID LibraryID
	Title     string
	Credit    string
	Reason    string
}

type LibraryIssuePage struct {
	Items  []LibraryIssue
	Counts map[LibraryIssueKind]int
}

// All Media reads start at the library index. Refusals use the unresolved
// scan-origin subset of the existing inbox and need no Media row.
const issueLiveMedia = `m.library_id IN (SELECT value FROM json_each(?))
	AND m.trashed_at_ms IS NULL AND m.extra = 0`

const issueRefusals = `FROM unmatched_record
	WHERE library_id IN (SELECT value FROM json_each(?))
	AND resolved_at_ms IS NULL AND media_id IS NULL AND origin = 'scan'
	AND NOT EXISTS (
		SELECT 1 FROM unmatched_suppression s
		WHERE s.scope = '` + SuppressionScopeSourceRecord + `' AND s.scope_key = unmatched_record.id
	)`

// Only an explicit trailing " Part N" is evidence of a split. Require one
// recorded file (including missing history) across every Version, and require
// that file to be available and at ordinal zero. Group in SQL by Library,
// exact directory and case-insensitive stem. Reject gaps and repeated numbers.
func issueSplit(certClause string) string {
	return `WITH numbered AS (
	SELECT m.id, m.library_id, m.title, replace(f.path, ?, '/') AS path,
		rtrim(trim(m.title), '0123456789') AS prefix
	FROM media m
	JOIN media_file f ON f.media_id = m.id
	WHERE ` + issueLiveMedia + certClause + `
	AND lower(trim(m.title)) GLOB '* part *[0-9]'
	AND f.missing_at_ms IS NULL AND f.part_ordinal = 0
	AND NOT EXISTS (SELECT 1 FROM media_file other WHERE other.media_id = m.id AND other.id <> f.id)
), candidates AS MATERIALIZED (
	SELECT id, library_id, title,
		substr(path, 1, length(path) - length(json_extract(
			'[' || replace(json_quote(path), '/', '","') || ']', '$[#-1]'
		))) AS folder,
		lower(trim(substr(prefix, 1, length(prefix) - 6), ' -')) AS stem,
		CAST(substr(trim(title), length(prefix) + 1) AS INTEGER) AS ordinal
	FROM numbered
	WHERE lower(substr(prefix, -6)) = ' part '
), sequences AS (
	SELECT library_id, folder, stem
	FROM candidates
	WHERE stem <> '' AND folder <> ''
	GROUP BY library_id, folder, stem
	HAVING count(*) > 1 AND min(ordinal) = 1
		AND max(ordinal) = count(*) AND count(DISTINCT ordinal) = count(*)
)
SELECT c.id, c.library_id, c.title
FROM sequences s JOIN candidates c USING (library_id, folder, stem)`
}

// LibraryHealthIssues reads the current catalog snapshot. Encrypted Libraries
// are deliberately excluded because the remediation tools differ on that plane.
func (s *Store) LibraryHealthIssues(ctx context.Context, filter LibraryFilter, pluginID, creditRelation, creditRole string, kind LibraryIssueKind, limit, offset int) (LibraryIssuePage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	page := LibraryIssuePage{
		Items: []LibraryIssue{},
		Counts: map[LibraryIssueKind]int{
			IssueMissingCover: 0, IssueUnmatched: 0, IssueScanRefusal: 0, IssueSuspectedSplit: 0,
		},
	}
	if err := s.guardLocked(); err != nil {
		return page, err
	}
	tx, err := s.catalogR.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return page, err
	}
	defer tx.Rollback()

	libraries, err := loadLibraries(ctx, tx)
	if err != nil {
		return page, err
	}
	var ids []LibraryID
	var profile LibraryHealthProfile
	for _, lib := range libraries {
		if lib.PluginID == nil || *lib.PluginID != pluginID || lib.Encrypted || !libraryVisible(lib, filter) {
			continue
		}
		if len(ids) == 0 {
			profile = s.healthProfileLocked(lib)
		}
		ids = append(ids, lib.ID)
	}
	if len(ids) == 0 {
		return page, nil
	}
	// The JSON array is one bound argument regardless of the number of Libraries.
	encodedIDs, err := json.Marshal(ids)
	if err != nil {
		return page, err
	}
	scope := string(encodedIDs)
	if healthDimensionApplies(profile, HealthMissingArtwork) {
		if err := s.readMissingCovers(ctx, tx, scope, profile, kind == IssueMissingCover, limit, offset, filter, &page); err != nil {
			return page, err
		}
	}

	certClause, certArgs := certificationFilterSQL(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	unmatched, args := dimensionPredicate(profile, HealthUnmatched)
	for _, query := range []struct {
		kind LibraryIssueKind
		sql  string
		args []any
	}{
		{IssueUnmatched, `SELECT m.id, m.library_id, m.title FROM media m WHERE ` + issueLiveMedia + certClause + ` AND (` + unmatched + `)`, append(append([]any{scope}, certArgs...), args...)},
		{IssueScanRefusal, `SELECT id, library_id, candidate_title, source_handle, failure_reason ` + issueRefusals, []any{scope}},
		{IssueSuspectedSplit, issueSplit(certClause), append([]any{string(filepath.Separator), scope}, certArgs...)},
	} {
		if query.kind == IssueUnmatched && !profile.Searchable {
			continue
		}
		total, err := countLibraryIssues(ctx, tx, query.sql, query.args)
		if err != nil {
			return page, err
		}
		page.Counts[query.kind] = total
		if query.kind == kind && offset < total {
			page.Items, err = readLibraryIssues(ctx, tx, query.sql, query.args, kind, limit, offset)
			if err != nil {
				return page, err
			}
		}
	}
	if creditRelation != "" && creditRole != "" && kind != IssueScanRefusal && len(page.Items) > 0 {
		if err := readLibraryIssueCredits(ctx, tx, page.Items, creditRelation, creditRole); err != nil {
			return page, err
		}
	}
	return page, nil
}

// readMissingCovers judges a cover the way the Library Health missing-artwork
// dimension does: a Media is missing one when none of the slots its plugin
// supplies for its archetype has an applied candidate or stored artwork the
// probe accepts (sidecar and embedded covers need no candidate row). Only the
// requested page is retained in Go.
func (s *Store) readMissingCovers(ctx context.Context, tx *sql.Tx, scope string, profile LibraryHealthProfile, selected bool, limit, offset int, filter LibraryFilter, page *LibraryIssuePage) error {
	archetype := `m.media_class`
	args := []any{}
	if profile.ClassField != "" {
		archetype = `COALESCE((
			SELECT t.value FROM media_field_text t WHERE t.media_id = m.id AND t.field = ?
		), m.media_class)`
		args = append(args, profile.ClassField)
	}
	certClause, certArgs := certificationFilterSQL(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	//nolint:gosec // G202: the clauses are closed SQL; every value is bound as an argument.
	rows, err := tx.QueryContext(ctx, `SELECT m.id, m.library_id, m.title, `+archetype+`, (
			SELECT group_concat(a.slot, ',') FROM artwork_candidate a
			WHERE a.media_id = m.id AND a.applied = 1
		)
		FROM media m
		WHERE `+issueLiveMedia+certClause+`
		ORDER BY m.library_id, m.title COLLATE NOCASE, m.id`, append(append(args, scope), certArgs...)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var item LibraryIssue
		var class string
		var applied sql.NullString
		if err := rows.Scan(&item.ID, &item.LibraryID, &item.Title, &class, &applied); err != nil {
			return err
		}
		if s.hasHealthArtwork(MediaID(item.ID), profile.artworkSlotsFor(class), applied.String) {
			continue
		}
		if selected && count >= offset && len(page.Items) < limit {
			page.Items = append(page.Items, item)
		}
		count++
	}
	page.Counts[IssueMissingCover] = count
	return rows.Err()
}

func countLibraryIssues(ctx context.Context, tx *sql.Tx, query string, args []any) (int, error) {
	var total int
	// #nosec G202 -- query is an internal SQL literal with only bound arguments.
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM (`+query+`)`, args...).Scan(&total)
	return total, err
}

func readLibraryIssues(ctx context.Context, tx *sql.Tx, query string, args []any, kind LibraryIssueKind, limit, offset int) ([]LibraryIssue, error) {
	order := ` ORDER BY 2, 3 COLLATE NOCASE, 1 LIMIT ? OFFSET ?`
	if kind == IssueScanRefusal {
		order = ` ORDER BY 1 LIMIT ? OFFSET ?`
	}
	// #nosec G202 -- query and order are internal SQL literals with only bound arguments.
	rows, err := tx.QueryContext(ctx, query+order, append(args, limit, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]LibraryIssue, 0, limit)
	for rows.Next() {
		var item LibraryIssue
		columns := []any{&item.ID, &item.LibraryID, &item.Title}
		var source string
		if kind == IssueScanRefusal {
			columns = append(columns, &source, &item.Reason)
		}
		if err := rows.Scan(columns...); err != nil {
			return nil, err
		}
		if item.Title == "" && source != "" {
			item.Title = filepath.Base(source)
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func readLibraryIssueCredits(ctx context.Context, tx *sql.Tx, items []LibraryIssue, relation, role string) error {
	args := make([]any, 0, len(items)+2)
	args = append(args, relation, role)
	positions := make(map[string]int, len(items))
	for i, item := range items {
		args = append(args, item.ID)
		positions[item.ID] = i
	}
	// A plugin may leave the role unset on a relation whose mapping identifies
	// the credit by relation alone.
	// #nosec G202 -- sqlPlaceholders emits only placeholders.
	rows, err := tx.QueryContext(ctx, `
		SELECT to_media_id, group_concat(title, ', ')
		FROM (
			SELECT DISTINCT r.to_media_id, e.title
			FROM entity_relation r
			JOIN entity e ON e.id = r.from_entity_id AND e.trashed_at_ms IS NULL
			JOIN media m ON m.id = r.to_media_id AND e.library_id = m.library_id
			WHERE r.relation = ?
			  AND COALESCE(instr(
			    ',' || replace(NULLIF(json_extract(r.attributes, '$.role'), ''), ', ', ',') || ',',
			    ',' || ? || ','
			  ), 1) > 0
			  AND r.to_media_id IN (`+sqlPlaceholders(len(items))+`)
			ORDER BY e.title, r.to_media_id
		)
		GROUP BY to_media_id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, credit string
		if err := rows.Scan(&id, &credit); err != nil {
			return err
		}
		items[positions[id]].Credit = credit
	}
	return rows.Err()
}
