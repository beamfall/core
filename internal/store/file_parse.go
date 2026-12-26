package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/beamfall/core/internal/tagwrite"
	sdk "github.com/beamfall/plugin-sdk"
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
	// Changed is the Media whose fields this wrote.
	Changed []MediaID `json:"-"`
}

func mediaCatalogTagMapSQL(ctx context.Context, q rowsQueryer, mediaID MediaID) (map[string][]string, error) {
	tags := map[string][]string{}
	mRows, err := q.QueryContext(ctx, `SELECT COALESCE(title, ''),
		COALESCE((SELECT sort_title FROM media_sort_title WHERE media_id = media.id), ''),
		COALESCE(year, 0), COALESCE(summary, '') FROM media WHERE id = ?`, mediaID)
	if err != nil {
		return nil, err
	}
	var title, sortTitle, summary string
	var year int
	if mRows.Next() {
		if sErr := mRows.Scan(&title, &sortTitle, &year, &summary); sErr != nil {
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
	if sortTitle != "" {
		tags["sortTitle"] = []string{sortTitle}
	}
	if year > 0 {
		tags["year"] = []string{strconv.Itoa(year)}
	}
	if summary != "" {
		tags["summary"] = []string{summary}
	}

	fields, err := mediaFieldsTx(ctx, q, mediaID)
	if err != nil {
		return nil, err
	}
	for _, field := range fields {
		if value := fieldDisplayValue(field); value != "" {
			tags[field.Name] = []string{value}
		}
	}

	// Use the same relation and attribute tokens as templates. A credit can
	// carry several comma-separated roles; never mix them or replace an
	// explicitly edited field with inferred values.
	rows, err := q.QueryContext(ctx, `SELECT er.relation, e.title, COALESCE(er.attributes,'')
		FROM entity_relation er JOIN entity e ON e.id=er.from_entity_id
		JOIN media m ON m.id=er.to_media_id AND m.library_id=e.library_id
		WHERE er.to_media_id=? ORDER BY COALESCE(er.sort_order,0), e.id, er.relation`, mediaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	roles := map[string][]string{}
	for rows.Next() {
		var relation, title, attrs string
		if err := rows.Scan(&relation, &title, &attrs); err != nil {
			return nil, err
		}
		values := parseRelationAttrsMap(attrs)
		prefix := "rel." + relation
		if _, found := tags[prefix+".title"]; !found {
			for k, v := range values {
				tags[prefix+"@attr."+k] = []string{v}
			}
		}
		// Every related title, so a repeated mapping does not drop credits.
		if !slices.Contains(tags[prefix+".title"], title) {
			tags[prefix+".title"] = append(tags[prefix+".title"], title)
		}
		for _, role := range strings.Split(values["role"], ",") {
			role = strings.TrimSpace(role)
			if role != "" && title != "" && !slices.Contains(roles[role], title) {
				roles[role] = append(roles[role], title)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for role, names := range roles {
		if len(tags[role]) == 0 {
			tags[role] = names
		}
	}
	// Related items' fields and their parents (the second relation hop),
	// under the same tokens templates use.
	rels, err := loadMediaTemplateRelationsSQL(ctx, q, mediaID, true)
	if err != nil {
		return nil, err
	}
	add := func(token, value string) {
		if len(tags[token]) == 0 && value != "" {
			tags[token] = []string{value}
		}
	}
	for name, rel := range rels {
		for field, value := range rel.Fields {
			add("rel."+name+"."+field, value)
		}
		for parent, value := range rel.Relations {
			add("rel."+name+"."+parent+".title", value.Title)
			for field, v := range value.Fields {
				add("rel."+name+"."+parent+"."+field, v)
			}
		}
	}
	if len(tags["tags"]) == 0 {
		tagRows, err := q.QueryContext(ctx, `SELECT t.name FROM media_tag mt JOIN tag t ON t.id=mt.tag_id
			WHERE mt.media_id=? AND t.trashed_at_ms IS NULL ORDER BY lower(t.name), t.id`, mediaID)
		if err != nil {
			return nil, err
		}
		defer tagRows.Close()
		for tagRows.Next() {
			var name string
			if err := tagRows.Scan(&name); err != nil {
				return nil, err
			}
			tags["tags"] = append(tags["tags"], name)
		}
		return tags, tagRows.Err()
	}
	return tags, nil
}

func hashCatalogTagMap(tags map[string][]string) string {
	raw, _ := json.Marshal(tags)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func tagwriteFormatFamily(ext string) string {
	switch strings.ToLower(strings.TrimPrefix(ext, ".")) {
	case "mp3", "wav", "aiff", "aif":
		return "id3v2"
	case "flac":
		return "vorbis"
	case "mp4", "m4a", "m4b", "m4v", "mov":
		return "mp4"
	case "mkv", "mka", "mks", "webm":
		return "mkv"
	case "jpg", "jpeg", "png", "webp":
		return "xmp-embedded"
	case "xmp", "cr2", "cr3", "nef", "arw", "raf", "orf", "rw2", "pef", "srw":
		return "xmp-sidecar"
	case "nfo":
		return "nfo-sidecar"
	case "lrc":
		return "lrc-sidecar"
	case "json", "abs-json":
		return "json-sidecar"
	case "opf":
		return "opf-sidecar"
	default:
		return strings.ToLower(strings.TrimPrefix(ext, "."))
	}
}

// mapCatalogTagsForWriteback returns the tags to write to filePath by their key
// there. Fields whose catalog text is damaged are never written, so the file
// keeps what it has. They are returned apart.
func mapCatalogTagsForWriteback(catalogTags map[string][]string, filePath string, spec *sdk.FileManagementSpec, onlyFields []string) (writable, damaged map[string][]string) {
	filtered := catalogTags
	if len(onlyFields) > 0 {
		allow := make(map[string]bool, len(onlyFields))
		for _, f := range onlyFields {
			trimF := strings.TrimSpace(f)
			if trimF != "" {
				allow[trimF] = true
				allow[strings.TrimPrefix(trimF, "media.")] = true
			}
		}
		filtered = make(map[string][]string, len(allow))
		for k, v := range catalogTags {
			if allow[k] || allow[strings.TrimPrefix(k, "media.")] {
				filtered[k] = v
			}
		}
	}
	family := tagwriteFormatFamily(filepath.Ext(filePath))
	if spec == nil || !spec.StorageBacked || spec.TagWriteback == nil ||
		!slices.Contains(spec.TagWriteback.Formats, family) {
		return nil, nil
	}
	writable, damaged = make(map[string][]string, len(filtered)), map[string][]string{}
	for _, fm := range spec.TagWriteback.FieldMappings {
		if !fm.Writable {
			continue
		}
		targetKey := strings.TrimSpace(fm.FormatKeys[family])
		if targetKey == "" {
			continue
		}
		src := fm.Source
		vals := filtered[src]
		if len(vals) == 0 && strings.HasPrefix(src, "media.") {
			vals = filtered[strings.TrimPrefix(src, "media.")]
		}
		if len(vals) > 0 {
			switch fm.MultiValue {
			case "first":
				vals = vals[:1]
			case "join-slash":
				vals = []string{strings.Join(vals, "/")}
			case "join-semicolon":
				if family != "json-sidecar" && family != "opf-sidecar" {
					vals = []string{strings.Join(vals, "; ")}
				}
			}
			// The last mapping of a key counts, damaged or not.
			delete(writable, targetKey)
			delete(damaged, targetKey)
			into := writable
			if tagwrite.DamagedText(vals) {
				into = damaged
			}
			into[targetKey] = append([]string(nil), vals...)
		}
	}
	return writable, damaged
}

// withID3v23Date adds the TDRC date that ID3v2.3 holds as a year and a DDMM
// frame.
func withID3v23Date(tags map[string][]string) map[string][]string {
	year := tags["TYER"]
	if len(tags["TDRC"]) > 0 || len(year) == 0 {
		return tags
	}
	date := year[0]
	if dm := tags["TDAT"]; len(dm) > 0 && len(dm[0]) == 4 {
		date += "-" + dm[0][2:] + "-" + dm[0][:2]
	}
	out := maps.Clone(tags)
	out["TDRC"] = []string{date}
	return out
}

func reverseMapDiskTags(diskTags map[string][]string, filePath string, spec *sdk.FileManagementSpec) map[string][]string {
	if len(diskTags) == 0 || spec == nil || spec.TagWriteback == nil || len(spec.TagWriteback.FieldMappings) == 0 {
		return diskTags
	}
	diskTags = withID3v23Date(diskTags)
	family := tagwriteFormatFamily(filepath.Ext(filePath))
	out := make(map[string][]string, len(diskTags))
	for k, v := range diskTags {
		out[k] = v
	}
	for _, fm := range spec.TagWriteback.FieldMappings {
		fmtKey := fm.FormatKeys[family]
		if fmtKey == "" {
			continue
		}
		vals := diskTags[fmtKey]
		if len(vals) == 0 {
			vals = diskTags[strings.ToLower(fmtKey)]
		}
		if len(vals) > 0 {
			src := strings.TrimPrefix(fm.Source, "media.")
			out[src] = append([]string(nil), vals...)
			if fm.Source != src {
				out[fm.Source] = append([]string(nil), vals...)
			}
		}
	}
	return out
}

// importableDiskTags keeps the disk values a tag readback may store: the core
// fields and the media fields the plugin maps. Relations, tags and unmapped
// keys are never turned into media fields, and damaged text is not imported.
func importableDiskTags(diskTags map[string][]string, filePath string, spec *sdk.FileManagementSpec) map[string][]string {
	mapped := reverseMapDiskTags(diskTags, filePath, spec)
	names := []string{"title", "year", "summary"}
	if spec != nil && spec.TagWriteback != nil {
		for _, fm := range spec.TagWriteback.FieldMappings {
			if !strings.HasPrefix(fm.Source, "rel.") && fm.Source != "tags" {
				names = append(names, strings.TrimPrefix(fm.Source, "media."))
			}
		}
	}
	out := make(map[string][]string, len(names))
	for _, name := range names {
		if vals := mapped[name]; len(vals) > 0 && !tagwrite.DamagedText(vals) {
			out[name] = vals
		}
	}
	return out
}

// previewWriteTagDiffsSQL returns what a tag write would change in filePath,
// and the fields it would change if their catalog text were not damaged.
func (s *Store) previewWriteTagDiffsSQL(ctx context.Context, q rowsQueryer, library LibraryID, mediaID MediaID, filePath string, spec *sdk.FileManagementSpec, onlyFields []string) (diffs []FilePlanTagDiff, damaged []string, err error) {
	catalogTags, err := mediaCatalogTagMapSQL(ctx, q, mediaID)
	if err != nil {
		return nil, nil, err
	}
	writeTags, damagedTags := mapCatalogTagsForWriteback(catalogTags, filePath, spec, onlyFields)
	if len(writeTags) == 0 && len(damagedTags) == 0 {
		return nil, nil, nil
	}
	root, err := openTagParent(ctx, q, library, filePath)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	raw, _, err := tagwrite.ReadTags(root, filepath.Base(filePath))
	// Matroska metadata is probed by the external remux adapter at write time.
	if err != nil && tagwriteFormatFamily(filepath.Ext(filePath)) != "mkv" {
		return nil, nil, err
	}
	diskTags := reverseMapDiskTags(raw, filePath, spec)
	if diskTags == nil {
		diskTags = map[string][]string{}
	}
	diskTags = tagwrite.JSONSeriesFor(filepath.Base(filePath), diskTags, writeTags)
	onDisk := func(k string) string {
		if val := strings.Join(diskTags[k], "; "); val != "" {
			return val
		}
		return strings.Join(diskTags[strings.ToLower(k)], "; ")
	}
	for _, k := range slices.Sorted(maps.Keys(damagedTags)) {
		if strings.Join(damagedTags[k], "; ") != onDisk(k) {
			damaged = append(damaged, k)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(writeTags)) {
		newVal, oldVal := strings.Join(writeTags[k], "; "), onDisk(k)
		if newVal != oldVal {
			diffs = append(diffs, FilePlanTagDiff{
				Field:    k,
				OldValue: oldVal,
				NewValue: newVal,
				Source:   "catalog",
			})
		}
	}
	return diffs, damaged, nil
}

// folderSidecarBelongsTo reports whether a companion may take one item's tags.
// A folder-fixed .nfo conventionally describes a container; other folder-fixed
// sidecars qualify only while the folder holds no other item.
func folderSidecarBelongsTo(ctx context.Context, q rowsQueryer, library LibraryID, id MediaID, c FileUnitCompanion) bool {
	if c.MatchMode != "folder-fixed" {
		return true
	}
	if strings.EqualFold(filepath.Ext(c.Path), ".nfo") {
		return false
	}
	prefix := filepath.Dir(c.Path) + string(filepath.Separator)
	rows, err := q.QueryContext(ctx, `SELECT 1 FROM media m JOIN media_file f ON f.media_id=m.id
		WHERE m.library_id=? AND m.id<>? AND f.missing_at_ms IS NULL AND substr(f.path,1,length(?))=? LIMIT 1`,
		library, id, prefix, prefix)
	if err != nil {
		return false
	}
	defer rows.Close()
	return !rows.Next() && rows.Err() == nil
}

// multiBlockNFO reports an .nfo holding several documents (a multi-episode
// file). An unreadable one counts, so it is never rewritten.
func multiBlockNFO(ctx context.Context, q rowsQueryer, library LibraryID, filePath string) bool {
	if !strings.EqualFold(filepath.Ext(filePath), ".nfo") {
		return false
	}
	root, err := openTagParent(ctx, q, library, filePath)
	if err != nil {
		return true
	}
	defer root.Close()
	data, err := root.ReadFile(filepath.Base(filePath))
	if err != nil {
		return true
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return false
	}
	blocks, err := tagwrite.ReadNFO(data)
	return err != nil || len(blocks) > 1
}

func readDiskTagsForPath(ctx context.Context, q rowsQueryer, library LibraryID, filePath string) map[string][]string {
	if strings.TrimSpace(filePath) == "" {
		return nil
	}
	root, err := openTagParent(ctx, q, library, filePath)
	if err != nil {
		return nil
	}
	defer root.Close()
	tags, _, err := tagwrite.ReadTags(root, filepath.Base(filePath))
	if err != nil {
		return nil
	}
	norm := make(map[string][]string, len(tags)*2)
	for k, v := range tags {
		trimK := strings.TrimSpace(k)
		if trimK != "" {
			norm[trimK] = v
			norm[strings.ToLower(trimK)] = v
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
	if err := s.rejectEncryptedFileManagementTx(ctx, s.catalogR, libraryID); err != nil {
		return nil, err
	}
	catalogTags, err := mediaCatalogTagMapSQL(ctx, s.catalogR, mediaID)
	if err != nil {
		return nil, err
	}
	spec, _, err := s.resolveLibraryFileSpecLocked(ctx, s.catalogR, libraryID, nil, nil)
	if err != nil {
		return nil, err
	}
	diskTags := reverseMapDiskTags(readDiskTagsForPath(ctx, s.catalogR, libraryID, filePath), filePath, spec)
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

var filenameMaskTokenRE = regexp.MustCompile(`\{([a-zA-Z0-9_.-]+)(?::([^}]*))?\}`)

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
		fmtSpec := ""
		if loc[4] >= 0 && loc[5] >= loc[4] {
			fmtSpec = trimmed[loc[4]:loc[5]]
		}
		if seen[tok] {
			return nil, ValidationError("duplicate token in mask: " + tok)
		}
		seen[tok] = true
		tokens = append(tokens, tok)
		lowerTok := strings.ToLower(strings.TrimPrefix(tok, "media."))
		switch {
		case lowerTok == "year":
			pattern.WriteString(`(\d{4})`)
		case lowerTok == "sequence" || lowerTok == "index" || (fmtSpec != "" && strings.ContainsAny(fmtSpec, "0123456789")):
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
	trimmed := strings.TrimPrefix(tok, "media.")
	switch strings.ToLower(trimmed) {
	case "title":
		return "title"
	case "sorttitle", "sort_title":
		return "sortTitle"
	case "year":
		return "year"
	case "summary":
		return "summary"
	case "index":
		return "index"
	case "sequence":
		return "sequence"
	default:
		return trimmed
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
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return ParseFilenamesPreviewResult{}, err
	}
	return s.parseFilenamesLocked(ctx, libraryID, mediaIDs, mask, filter)
}

// parseFilenamesLocked parses the names the catalog holds as last committed. A
// caller that holds the catalog writer gets rows nobody can change before it
// commits.
func (s *Store) parseFilenamesLocked(ctx context.Context, libraryID LibraryID, mediaIDs []MediaID, mask string, filter LibraryFilter) (ParseFilenamesPreviewResult, error) {
	compiled, err := compileFilenameMask(mask)
	if err != nil {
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

	places, err := s.newLibraryPlaces(ctx, s.catalogR)
	if err != nil {
		return ParseFilenamesPreviewResult{}, err
	}
	hidden, err := s.hiddenLibraryMedia(ctx, s.catalogR, places, libraryID, filter)
	if err != nil {
		return ParseFilenamesPreviewResult{}, err
	}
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
		if hidden.ids[id] || len(idSet) > 0 && !idSet[id] {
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
		if err := eachRow(ctx, s.catalogR, func(rows *sql.Rows) error {
			var field string
			err := rows.Scan(&field)
			lockedSet[field] = true
			return err
		}, `SELECT field FROM media_field_provenance WHERE media_id = ? AND source IN (?, ?, ?)`,
			id, MutationSourceManual, MutationSourceLocal, MutationSourceOperator); err != nil {
			return ParseFilenamesPreviewResult{}, err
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

// importedField types a value read from a tag or a filename as the plugin
// declared the field. It reports false for a value that type cannot hold.
func importedField(name, value string, types map[string]EntityFieldType) (MediaField, bool) {
	typ, declared := types[name]
	if !declared {
		typ = EntityFieldText
		if name == "index" || name == "sequence" {
			if field, ok := importedField(name, value, map[string]EntityFieldType{name: EntityFieldNumber}); ok {
				return field, true
			}
		}
	}
	if typ == EntityFieldNumber {
		value, _, _ = strings.Cut(value, "/") // "3/12" is the third of twelve
	}
	field, err := coerceBatchValue(name, typ, value)
	if err == nil {
		err = validateMediaFields([]MediaField{field})
	}
	return field, err == nil
}

// ParseFilenamesApply extracts metadata from filenames using mask and writes
// the parsed fields to the catalog as a single undoable bulk-edit batch. types
// are the declared types of the Library's Media fields.
func (s *Store) ParseFilenamesApply(
	ctx context.Context,
	libraryID LibraryID,
	mediaIDs []MediaID,
	mask string,
	lockOnApply bool,
	types map[string]EntityFieldType,
	filter LibraryFilter,
	now time.Time,
) (ParseFilenamesApplyResult, error) {
	if libraryID == "" {
		return ParseFilenamesApplyResult{}, ValidationError("library id is required")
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

	// Read under the writer, so a lock, an edit or a rename that came first counts.
	preview, err := s.parseFilenamesLocked(ctx, libraryID, mediaIDs, mask, filter)
	if err != nil {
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
	// The rows were read under the request alone, not under the live policy.
	visible, err := visibleLibraryWriteMedia(ctx, mediaReaders{catalog: tx}, editIDs, filter, live)
	if err != nil {
		return ParseFilenamesApplyResult{}, err
	}
	for _, id := range editIDs {
		if media, ok := visible[id]; !ok || media.LibraryID != libraryID {
			return ParseFilenamesApplyResult{}, errPlaneMediaNotFound
		}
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
	owners, err := fieldMarksTx(ctx, tx, editIDs, editedNames)
	if err != nil {
		return ParseFilenamesApplyResult{}, err
	}
	left := MutationSourceScan
	if lockOnApply {
		left = MutationSourceManual
	}
	items := make([]batchItemInsert, len(matchedRows))
	lockedCount := 0
	pathSeq := 0
	var changed []MediaID
	for i, r := range matchedRows {
		core, err := coreMetadataTx(ctx, tx, r.MediaID)
		if err != nil {
			return ParseFilenamesApplyResult{}, err
		}

		fields := make([]MediaField, 0, len(r.Fields))
		var written []string
		coreUpdated := false
		for _, f := range r.Fields {
			if f.Locked {
				continue
			}
			switch f.Field {
			case "title":
				if _, uErr := tx.ExecContext(ctx, `UPDATE media SET title = ? WHERE id = ?`, f.Value, r.MediaID); uErr != nil {
					return ParseFilenamesApplyResult{}, uErr
				}
				coreUpdated = true
			case "year":
				y, pErr := strconv.Atoi(f.Value)
				if pErr != nil {
					continue
				}
				if _, uErr := tx.ExecContext(ctx, `UPDATE media SET year = ? WHERE id = ?`, y, r.MediaID); uErr != nil {
					return ParseFilenamesApplyResult{}, uErr
				}
				coreUpdated = true
			case "summary":
				if _, uErr := tx.ExecContext(ctx, `UPDATE media SET summary = ? WHERE id = ?`, f.Value, r.MediaID); uErr != nil {
					return ParseFilenamesApplyResult{}, uErr
				}
				coreUpdated = true
			default:
				mf, ok := importedField(f.Field, f.Value, types)
				if !ok {
					continue
				}
				fields = append(fields, mf)
			}
			written = append(written, f.Field)
			if lockOnApply {
				if _, lErr := tx.ExecContext(ctx, `
					INSERT OR REPLACE INTO media_field_provenance(media_id, field, source)
					VALUES (?, ?, ?)
				`, r.MediaID, f.Field, MutationSourceManual); lErr != nil {
					return ParseFilenamesApplyResult{}, lErr
				}
				if mirror, _ := lockMirror(f.Field); mirror != "" {
					if _, lErr := tx.ExecContext(ctx, mirror, boolInt(true), r.MediaID); lErr != nil {
						return ParseFilenamesApplyResult{}, lErr
					}
				}
				lockedCount++
			}
		}
		if coreUpdated {
			after, err := coreMetadataTx(ctx, tx, r.MediaID)
			if err != nil {
				return ParseFilenamesApplyResult{}, err
			}
			core.LibraryID, core.Changed = libraryID, after.changedFrom(core)
			coreWritten := slices.DeleteFunc(slices.Clone(written), func(name string) bool { return name != "title" && name != "year" && name != "summary" })
			core.Marks = journalMarks(owners[r.MediaID], coreWritten, left, after.valueMark)
			corePrior, _ := json.Marshal(core)
			if err := appendBatchPathItemTx(ctx, tx, batchID, pathSeq, "media-core", string(r.MediaID), "", corePrior); err != nil {
				return ParseFilenamesApplyResult{}, err
			}
			pathSeq++
		}
		fieldNames := make([]string, len(fields))
		for j, ff := range fields {
			fieldNames[j] = ff.Name
		}
		// Only what this item had written: the others lock different fields.
		wrote := fieldValueMarks(fields)
		state, err := json.Marshal(bulkEditItemState{Edited: fieldNames,
			Marks:  journalMarks(owners[r.MediaID], fieldNames, left, func(name string) string { return wrote[name] }),
			Fields: slices.DeleteFunc(slices.Clone(prior[r.MediaID]), func(f MediaField) bool { return !slices.Contains(fieldNames, f.Name) })})
		if err != nil {
			return ParseFilenamesApplyResult{}, err
		}
		items[i] = batchItemInsert{Seq: i, MediaID: r.MediaID, PriorState: state}
		if len(written) > 0 {
			changed = append(changed, r.MediaID)
		}
		if len(fields) > 0 {
			if err := clearMediaFieldsBatchTx(ctx, tx, []MediaID{r.MediaID}, fieldNames); err != nil {
				return ParseFilenamesApplyResult{}, err
			}
			if err := insertMediaFieldsBatchTx(ctx, tx, []MediaID{r.MediaID}, fields); err != nil {
				return ParseFilenamesApplyResult{}, err
			}
		}
		if !lockOnApply {
			if err := recordFieldProvenanceBatchTx(ctx, tx, []MediaID{r.MediaID}, written, MutationSourceScan); err != nil {
				return ParseFilenamesApplyResult{}, err
			}
		}
	}
	if err := appendBatchItemsTx(ctx, tx, batchID, items); err != nil {
		return ParseFilenamesApplyResult{}, err
	}
	if err := s.commitLibraryWrite(tx, live); err != nil {
		return ParseFilenamesApplyResult{}, err
	}
	if eventErr := s.appendMediaEventsLocked(ctx, MediaEventUpdated, changed, nil, now); eventErr != nil {
		slog.Warn("media outbox events append failed", "kind", MediaEventUpdated, "count", len(changed), "error", eventErr)
	}
	if err := appendActivitySQL(ctx, s.eventsW, ActivityEntry{
		OccurredAt: now.UTC(),
		Action:     ActivityFilePlanApply,
		LibraryID:  libraryID,
		TargetType: "op_batch",
		TargetID:   batchID,
	}); err != nil {
		return ParseFilenamesApplyResult{}, err
	}
	return ParseFilenamesApplyResult{
		BatchID:      batchID,
		UpdatedCount: len(matchedRows),
		LockedCount:  lockedCount,
		Changed:      changed,
	}, nil
}
