package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/beamfall/core/internal/tagwrite"
)

// MediaDiskTagEntry compares one catalog metadata field against the on-disk
// embedded or sidecar tag value (ADR-0258).
type MediaDiskTagEntry struct {
	Field        string `json:"field"`
	CatalogValue string `json:"catalogValue"`
	DiskValue    string `json:"diskValue"`
	Source       string `json:"source,omitempty"`
	Drifted      bool   `json:"drifted"`
	Writable     bool   `json:"writable,omitempty"`
	Locked       bool   `json:"locked,omitempty"`
}

// ParsedFilenameField describes one field extracted from a filename mask.
type ParsedFilenameField struct {
	Field         string `json:"field"`
	Value         string `json:"value"`
	ExistingValue string `json:"existingValue,omitempty"`
	Locked        bool   `json:"locked,omitempty"`
}

// ParsedFilenameRow describes the reverse-mask match result for one Media item.
type ParsedFilenameRow struct {
	MediaID   MediaID               `json:"mediaID"`
	FileName  string                `json:"fileName"`
	FilePath  string                `json:"filePath"`
	Matched   bool                  `json:"matched"`
	Ambiguous bool                  `json:"ambiguous"`
	Reason    string                `json:"reason,omitempty"`
	Fields    []ParsedFilenameField `json:"fields"`
}

// ParseFilenamesPreviewResult is the dry-run result of ParseFilenamesPreview.
type ParseFilenamesPreviewResult struct {
	LibraryID      LibraryID           `json:"libraryID"`
	Mask           string              `json:"mask"`
	MatchedCount   int                 `json:"matchedCount"`
	UnmatchedCount int                 `json:"unmatchedCount"`
	AmbiguousCount int                 `json:"ambiguousCount"`
	Rows           []ParsedFilenameRow `json:"rows"`
}

// ParseFilenamesApplyResult summarizes an applied ParseFilenamesApply batch.
type ParseFilenamesApplyResult struct {
	BatchID      string `json:"batchID"`
	UpdatedCount int    `json:"updatedCount"`
	LockedCount  int    `json:"lockedCount"`
}

func mediaCatalogTagMapSQL(ctx context.Context, q rowsQueryer, mediaID MediaID) (map[string][]string, error) {
	tags := map[string][]string{}
	mRows, err := q.QueryContext(ctx, `SELECT COALESCE(title, ''), COALESCE(year, 0), COALESCE(summary, '') FROM media WHERE id = ?`, mediaID)
	if err != nil {
		return nil, err
	}
	var title, summary string
	var year int
	if mRows.Next() {
		if sErr := mRows.Scan(&title, &year, &summary); sErr != nil {
			_ = mRows.Close()
			return nil, sErr
		}
	}
	_ = mRows.Close()
	if err := mRows.Err(); err != nil {
		return nil, err
	}
	if title != "" {
		tags["title"] = []string{title}
	}
	if year > 0 {
		tags["year"] = []string{strconv.Itoa(year)}
	}
	if summary != "" {
		tags["summary"] = []string{summary}
	}

	rows, err := q.QueryContext(ctx, `SELECT field, value FROM media_field_text WHERE media_id = ? ORDER BY field`, mediaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var f, v string
		if err := rows.Scan(&f, &v); err != nil {
			return nil, err
		}
		if f != "" && v != "" {
			tags[f] = []string{v}
		}
	}
	return tags, rows.Err()
}

func hashCatalogTagMap(tags map[string][]string) string {
	raw, _ := json.Marshal(tags)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (s *Store) previewWriteTagDiffsSQL(ctx context.Context, q rowsQueryer, mediaID MediaID, filePath string) []FilePlanTagDiff {
	catalogTags, err := mediaCatalogTagMapSQL(ctx, q, mediaID)
	if err != nil || len(catalogTags) == 0 {
		return nil
	}
	diskTags := readDiskTagsForPath(filePath)
	if diskTags == nil {
		diskTags = map[string][]string{}
	}
	keys := make([]string, 0, len(catalogTags))
	for k := range catalogTags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var diffs []FilePlanTagDiff
	for _, k := range keys {
		newVal := strings.Join(catalogTags[k], "; ")
		oldVal := strings.Join(diskTags[k], "; ")
		if newVal != oldVal {
			diffs = append(diffs, FilePlanTagDiff{
				Field:    k,
				OldValue: oldVal,
				NewValue: newVal,
				Source:   "catalog",
			})
		}
	}
	return diffs
}

func readDiskTagsForPath(filePath string) map[string][]string {
	if strings.TrimSpace(filePath) == "" {
		return nil
	}
	root, err := openManagedDir(filepath.Dir(filePath))
	if err != nil {
		return nil
	}
	defer root.Close()
	tags, _, err := tagwrite.ReadTags(root, filepath.Base(filePath))
	if err != nil {
		return nil
	}
	norm := make(map[string][]string, len(tags))
	for k, v := range tags {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk != "" {
			norm[lk] = v
		}
	}
	return norm
}

// MediaDiskTags compares a Media item's catalog metadata against its on-disk
// embedded or sidecar tags (ADR-0258).
func (s *Store) MediaDiskTags(
	ctx context.Context,
	libraryID LibraryID,
	mediaID MediaID,
	filePath string,
	lockedFields []string,
	filter LibraryFilter,
) ([]MediaDiskTagEntry, error) {
	if libraryID == "" || mediaID == "" {
		return nil, ValidationError("libraryID and mediaID are required")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	visible, err := s.libraryVisibleLocked(ctx, libraryID, filter)
	if err != nil {
		return nil, err
	}
	if !visible {
		return nil, ValidationError("unknown library")
	}
	catalogTags, err := mediaCatalogTagMapSQL(ctx, s.catalogR, mediaID)
	if err != nil {
		return nil, err
	}
	diskTags := readDiskTagsForPath(filePath)
	if diskTags == nil {
		diskTags = map[string][]string{}
	}

	lockedSet := make(map[string]bool, len(lockedFields))
	for _, lf := range lockedFields {
		lockedSet[lf] = true
	}

	fieldSet := map[string]struct{}{}
	for k := range catalogTags {
		fieldSet[k] = struct{}{}
	}
	for k := range diskTags {
		fieldSet[k] = struct{}{}
	}
	fields := make([]string, 0, len(fieldSet))
	for k := range fieldSet {
		fields = append(fields, k)
	}
	sort.Strings(fields)

	entries := make([]MediaDiskTagEntry, 0, len(fields))
	for _, f := range fields {
		catVal := strings.Join(catalogTags[f], "; ")
		diskVal := strings.Join(diskTags[f], "; ")
		entries = append(entries, MediaDiskTagEntry{
			Field:        f,
			CatalogValue: catVal,
			DiskValue:    diskVal,
			Source:       "disk",
			Drifted:      catVal != diskVal,
			Writable:     true,
			Locked:       lockedSet[f],
		})
	}
	return entries, nil
}

type compiledFilenameMask struct {
	re         *regexp.Regexp
	tokens     []string
	usesFolder bool
}

var filenameMaskTokenRE = regexp.MustCompile(`\{([a-zA-Z0-9_.-]+)(?::[^}]*)?\}`)

func compileFilenameMask(mask string) (*compiledFilenameMask, error) {
	trimmed := strings.TrimSpace(mask)
	if trimmed == "" {
		return nil, ValidationError("mask is required")
	}
	matches := filenameMaskTokenRE.FindAllStringSubmatchIndex(trimmed, -1)
	if len(matches) == 0 {
		return nil, ValidationError("mask must contain at least one {token} placeholder")
	}

	var pattern strings.Builder
	pattern.WriteString("^")
	tokens := make([]string, 0, len(matches))
	seen := map[string]bool{}
	last := 0
	for _, loc := range matches {
		if loc[0] > last {
			pattern.WriteString(regexp.QuoteMeta(trimmed[last:loc[0]]))
		}
		tok := trimmed[loc[2]:loc[3]]
		if seen[tok] {
			return nil, ValidationError("duplicate token in mask: " + tok)
		}
		seen[tok] = true
		tokens = append(tokens, tok)
		switch strings.ToLower(tok) {
		case "year":
			pattern.WriteString(`(\d{4})`)
		case "track", "disc", "season", "episode", "sequence", "index":
			pattern.WriteString(`(\d+)`)
		default:
			if strings.Contains(trimmed, "/") {
				pattern.WriteString(`([^/]+?)`)
			} else {
				pattern.WriteString(`(.+?)`)
			}
		}
		last = loc[1]
	}
	if last < len(trimmed) {
		pattern.WriteString(regexp.QuoteMeta(trimmed[last:]))
	}
	pattern.WriteString("$")

	re, err := regexp.Compile(pattern.String())
	if err != nil {
		return nil, ValidationError("invalid filename mask: " + err.Error())
	}
	return &compiledFilenameMask{
		re:         re,
		tokens:     tokens,
		usesFolder: strings.Contains(trimmed, "/"),
	}, nil
}

func (m *compiledFilenameMask) matchPath(filePath string, roots []string) (map[string]string, bool) {
	var candidate string
	if m.usesFolder {
		candidate = filepath.ToSlash(filePath)
		for _, r := range roots {
			cleanRoot := filepath.ToSlash(filepath.Clean(r))
			if strings.HasPrefix(candidate, cleanRoot+"/") {
				candidate = strings.TrimPrefix(candidate, cleanRoot+"/")
				break
			}
		}
		ext := filepath.Ext(candidate)
		candidate = strings.TrimSuffix(candidate, ext)
	} else {
		base := filepath.Base(filePath)
		candidate = strings.TrimSuffix(base, filepath.Ext(base))
	}
	sub := m.re.FindStringSubmatch(candidate)
	if sub == nil {
		return nil, false
	}
	out := make(map[string]string, len(m.tokens))
	for i, tok := range m.tokens {
		out[tok] = strings.TrimSpace(sub[i+1])
	}
	return out, true
}

func filenameTokenToMediaField(tok string) string {
	switch strings.ToLower(tok) {
	case "title":
		return "title"
	case "sorttitle", "sort_title":
		return "sortTitle"
	case "year":
		return "year"
	case "summary":
		return "summary"
	case "track", "episode", "index":
		return "index"
	case "disc", "season", "sequence":
		return "sequence"
	default:
		return tok
	}
}

// ParseFilenamesPreview runs a dry-run reverse mask parse over the given
// Media items in libraryID without mutating catalog state (ADR-0258).
func (s *Store) ParseFilenamesPreview(
	ctx context.Context,
	libraryID LibraryID,
	mediaIDs []MediaID,
	mask string,
	filter LibraryFilter,
) (ParseFilenamesPreviewResult, error) {
	if libraryID == "" {
		return ParseFilenamesPreviewResult{}, ValidationError("library id is required")
	}
	compiled, err := compileFilenameMask(mask)
	if err != nil {
		return ParseFilenamesPreviewResult{}, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ParseFilenamesPreviewResult{}, err
	}
	visible, err := s.libraryVisibleLocked(ctx, libraryID, filter)
	if err != nil {
		return ParseFilenamesPreviewResult{}, err
	}
	if !visible {
		return ParseFilenamesPreviewResult{}, ValidationError("unknown library")
	}
	if err := s.rejectEncryptedFileManagementTx(ctx, s.catalogR, libraryID); err != nil {
		return ParseFilenamesPreviewResult{}, err
	}
	roots, err := s.visibleLibraryRootsLocked(ctx, libraryID, filter)
	if err != nil {
		return ParseFilenamesPreviewResult{}, err
	}

	res := ParseFilenamesPreviewResult{
		LibraryID: libraryID,
		Mask:      mask,
		Rows:      []ParsedFilenameRow{},
	}

	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT m.id, f.path
		FROM media m
		JOIN media_file f ON f.media_id = m.id AND f.missing_at_ms IS NULL
		WHERE m.library_id = ? AND m.trashed_at_ms IS NULL
		ORDER BY m.id, f.path
	`, libraryID)
	if err != nil {
		return ParseFilenamesPreviewResult{}, err
	}
	defer rows.Close()

	idSet := map[MediaID]bool{}
	for _, id := range mediaIDs {
		idSet[id] = true
	}
	seenMedia := map[MediaID]bool{}

	for rows.Next() {
		var id MediaID
		var filePath string
		if err := rows.Scan(&id, &filePath); err != nil {
			return ParseFilenamesPreviewResult{}, err
		}
		if len(idSet) > 0 && !idSet[id] {
			continue
		}
		if seenMedia[id] {
			continue
		}
		seenMedia[id] = true

		extracted, ok := compiled.matchPath(filePath, roots)
		row := ParsedFilenameRow{
			MediaID:  id,
			FileName: filepath.Base(filePath),
			FilePath: filePath,
			Matched:  ok,
			Fields:   []ParsedFilenameField{},
		}
		if !ok {
			row.Reason = "filename does not match mask"
			res.UnmatchedCount++
			res.Rows = append(res.Rows, row)
			continue
		}
		existingTags, _ := mediaCatalogTagMapSQL(ctx, s.catalogR, id)
		lockedSet := map[string]bool{}
		lRows, lErr := s.catalogR.QueryContext(ctx, `SELECT field FROM media_field_provenance WHERE media_id = ? AND source = ?`, id, MutationSourceOperator)
		if lErr == nil {
			for lRows.Next() {
				var lf string
				if lRows.Scan(&lf) == nil {
					lockedSet[lf] = true
				}
			}
			_ = lRows.Close()
		}

		for _, tok := range compiled.tokens {
			field := filenameTokenToMediaField(tok)
			row.Fields = append(row.Fields, ParsedFilenameField{
				Field:         field,
				Value:         extracted[tok],
				ExistingValue: strings.Join(existingTags[field], "; "),
				Locked:        lockedSet[field],
			})
		}
		res.MatchedCount++
		res.Rows = append(res.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return ParseFilenamesPreviewResult{}, err
	}
	return res, nil
}

// ParseFilenamesApply extracts metadata from filenames using mask and writes
// the parsed fields to the catalog as a single undoable bulk-edit batch.
func (s *Store) ParseFilenamesApply(
	ctx context.Context,
	libraryID LibraryID,
	mediaIDs []MediaID,
	mask string,
	lockOnApply bool,
	filter LibraryFilter,
	now time.Time,
) (ParseFilenamesApplyResult, error) {
	preview, err := s.ParseFilenamesPreview(ctx, libraryID, mediaIDs, mask, filter)
	if err != nil {
		return ParseFilenamesApplyResult{}, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ParseFilenamesApplyResult{}, err
	}
	tx, live, release, err := s.beginManagedLibraryWrite(ctx, libraryID, filter)
	if err != nil {
		return ParseFilenamesApplyResult{}, err
	}
	defer release()

	if err := s.rejectEncryptedFileManagementTx(ctx, tx, libraryID); err != nil {
		return ParseFilenamesApplyResult{}, err
	}

	var matchedRows []ParsedFilenameRow
	fieldNamesSet := map[string]struct{}{}
	editIDs := make([]MediaID, 0, len(preview.Rows))
	for _, r := range preview.Rows {
		if !r.Matched || len(r.Fields) == 0 {
			continue
		}
		matchedRows = append(matchedRows, r)
		editIDs = append(editIDs, r.MediaID)
		for _, f := range r.Fields {
			fieldNamesSet[f.Field] = struct{}{}
		}
	}
	if len(matchedRows) == 0 {
		return ParseFilenamesApplyResult{}, nil
	}

	editedNames := make([]string, 0, len(fieldNamesSet))
	for name := range fieldNamesSet {
		editedNames = append(editedNames, name)
	}
	sort.Strings(editedNames)

	batchID, err := newBatchID()
	if err != nil {
		return ParseFilenamesApplyResult{}, err
	}
	if err := insertBatchTx(ctx, tx, batchID, opKindBulkEdit, now); err != nil {
		return ParseFilenamesApplyResult{}, err
	}

	prior, err := mediaFieldsBatchByNamesTx(ctx, tx, editIDs, editedNames)
	if err != nil {
		return ParseFilenamesApplyResult{}, err
	}
	items := make([]batchItemInsert, len(matchedRows))
	lockedCount := 0
	for i, r := range matchedRows {
		state, mErr := json.Marshal(bulkEditItemState{Edited: editedNames, Fields: prior[r.MediaID]})
		if mErr != nil {
			return ParseFilenamesApplyResult{}, mErr
		}
		items[i] = batchItemInsert{Seq: i, MediaID: r.MediaID, PriorState: state}

		fields := make([]MediaField, 0, len(r.Fields))
		for _, f := range r.Fields {
			if f.Locked && !lockOnApply {
				continue
			}
			mf := MediaField{
				Name: f.Field,
				Type: EntityFieldText,
				Text: f.Value,
			}
			if f.Field == "year" || f.Field == "index" || f.Field == "sequence" {
				if n, pErr := strconv.Atoi(f.Value); pErr == nil {
					mf.Type = EntityFieldNumber
					mf.Number = float64(n)
					mf.Text = ""
				}
			}
			fields = append(fields, mf)
			if lockOnApply {
				if _, lErr := tx.ExecContext(ctx, `
					INSERT OR REPLACE INTO media_field_provenance(media_id, field, source)
					VALUES (?, ?, ?)
				`, r.MediaID, f.Field, MutationSourceOperator); lErr != nil {
					return ParseFilenamesApplyResult{}, lErr
				}
				lockedCount++
			}
		}
		if len(fields) > 0 {
			if uErr := upsertMediaFieldsBatchTx(ctx, tx, []MediaID{r.MediaID}, fields); uErr != nil {
				return ParseFilenamesApplyResult{}, uErr
			}
		}
	}
	if err := appendBatchItemsTx(ctx, tx, batchID, items); err != nil {
		return ParseFilenamesApplyResult{}, err
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		return ParseFilenamesApplyResult{}, err
	}
	if eventErr := s.appendMediaEventsLocked(ctx, MediaEventUpdated, editIDs, nil, now); eventErr != nil {
		slog.Warn("media outbox events append failed", "kind", MediaEventUpdated, "count", len(editIDs), "error", eventErr)
	}
	return ParseFilenamesApplyResult{
		BatchID:      batchID,
		UpdatedCount: len(matchedRows),
		LockedCount:  lockedCount,
	}, nil
}
