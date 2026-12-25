package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"math"
	"slices"
	"sort"
	"strings"
)

// libraryBrowseEntityFacetCap bounds the Entity filter choices one read offers.
const libraryBrowseEntityFacetCap = 200

// Library browse sort keys. "added" orders by catalog insertion (the same
// m.rowid order the recently-added Source uses); "random" is the seeded
// permutation the random Source uses, so a shuffled set pages stably.
const (
	LibraryBrowseSortTitle       = "title"
	LibraryBrowseSortYear        = "year"
	LibraryBrowseSortAdded       = "added"
	LibraryBrowseSortDuration    = "duration"
	LibraryBrowseSortLastWatched = "last-watched"
	LibraryBrowseSortRandom      = "random"
	// LibraryBrowseSortRating orders by the requesting Profile's own rating.
	LibraryBrowseSortRating = "rating"
	// LibraryBrowseSortReleaseDate orders by the core-conventional
	// release-date field, else 1 January of the Media's year (CORE-2443).
	LibraryBrowseSortReleaseDate = "release-date"
	// LibraryBrowseSortAudienceScore orders by the 0-10 audience score.
	LibraryBrowseSortAudienceScore = "audience-score"
	// LibraryBrowseSortPlays orders by the requesting Profile's play count.
	LibraryBrowseSortPlays = "plays"
	// LibraryBrowseSortField orders by the text Media field SortField names,
	// then by title; items without a value sort last (CORE-3362).
	LibraryBrowseSortField = "field"
	// LibraryBrowseSortFields orders by each text Media field SortFields
	// names in turn, then by title; an item without a value trails the items
	// that have one at that key (a plugin's named Media sort, CORE-3812).
	LibraryBrowseSortFields = "fields"

	// LibraryBrowseSortFieldDate orders by the date Media field SortField
	// names, then by title; items without a date sort last. Its result carries
	// a date histogram instead of letters (CORE-2984).
	LibraryBrowseSortFieldDate = "field-date"
)

// releaseDateField is the core-conventional Media date field a client renders
// as the release date; the values are plugin data.
const releaseDateField = "release-date"

// Library browse watch-state predicates, evaluated against the requesting
// Profile's playback progress.
const (
	LibraryBrowseWatchUnwatched  = "unwatched"
	LibraryBrowseWatchInProgress = "in-progress"
	LibraryBrowseWatchWatched    = "watched"
)

// LibraryBrowseQuery selects, filters, sorts and pages every Media of one
// Library the caller may see.
type LibraryBrowseQuery struct {
	LibraryID LibraryID
	ProfileID ProfileID
	Sort      string
	// SortField is the text Media field a "field" sort orders and
	// letter-indexes by. The caller checks the Library's plugin declares it
	// Sortable; the store reads it as stored.
	SortField string
	// SortFields are the text Media fields a "fields" sort orders by, in key
	// order. The caller resolves them from the Library plugin's declared
	// Media sort; the store reads them as stored.
	SortFields []string
	Descending bool
	// DateBucket is the calendar unit a "field-date" sort's histogram groups
	// by, one of the LibraryBrowseDate* units; "" is month.
	DateBucket string
	// Seek, for a "field-date" sort, is a year, month or day key the page
	// opens at instead of Offset (see libraryBrowseSeek).
	Seek string
	// Seed keys the "random" sort; the same seed always yields the same order.
	Seed string
	// Watch is "", or one of the LibraryBrowseWatch* predicates.
	Watch string
	// EntityFilters keeps only Media related to every named Entity.
	EntityFilters []EntityFilter
	// YearFrom / YearTo bound the release year inclusively; 0 leaves a side open.
	YearFrom int
	YearTo   int
	// Quality is "" or one QualityTier* resolution bucket.
	Quality string
	// Qualities and YearRanges are the multi-select forms of Quality and
	// YearFrom/YearTo (CORE-1219): an item stays when it matches any listed
	// tier or any listed range, and each list composes by AND with the other
	// filters. Each holds at most LibraryBrowseMaxMulti values.
	Qualities  []string
	YearRanges []LibraryBrowseYearRange
	// MinRating keeps only Media the requesting Profile rated at least this
	// high (1..ItemRatingMax); 0 applies no rating filter.
	MinRating int
	// Text keeps only items whose title or sort title holds every word of
	// it, ignoring case, accents and punctuation (CORE-2568); "" keeps all.
	Text string
	// TextFields names text Media fields Text also matches: an item matches
	// when every word is in its title, or in its title and these fields'
	// values together (CORE-3362). The caller passes only Searchable fields.
	TextFields []string
	// FacetEntityKinds names the Entity Kinds whose titles are reported as
	// facet values, in this order. Empty reports none.
	FacetEntityKinds []string
	// FacetMembers retains membership only for category browse-unit counts.
	FacetMembers bool
	// FieldFilters AND-composes exact text Media field values: an item stays
	// when, for every named field, one of its values equals the given one
	// (CORE-3369). The caller passes only Filterable text fields.
	FieldFilters map[string]string
	// FacetFields names text Media fields whose values are reported as facet
	// values, in this order, counted over the Library before any filter.
	FacetFields []string
	// PhotoStacks collapses each duplicate, burst or edited-copy stack of
	// photos into one card, its primary, carrying a StackCount (CORE-0308).
	// Totals, dates and paging count cards.
	PhotoStacks bool
	Limit       int
	Offset      int
}

// LibraryBrowseMaxMulti bounds each multi-value browse filter list.
const LibraryBrowseMaxMulti = 16

// LibraryBrowseYearRange is one inclusive release-year range (a decade is
// 2010..2019); 0 leaves a side open.
type LibraryBrowseYearRange struct {
	From int
	To   int
}

// validLibraryBrowseMulti rejects multi-value lists over the bound or naming
// an unknown tier or an inverted range.
func validLibraryBrowseMulti(query LibraryBrowseQuery) error {
	if len(query.Qualities) > LibraryBrowseMaxMulti || len(query.YearRanges) > LibraryBrowseMaxMulti {
		return ValidationError("too many browse filter values")
	}
	for _, quality := range query.Qualities {
		if quality == "" || !ValidLibraryBrowseQuality(quality) {
			return ValidationError("unknown quality tier")
		}
	}
	for _, r := range query.YearRanges {
		if r.From < 0 || r.To < 0 || (r.To > 0 && r.From > r.To) {
			return ValidationError("invalid year range")
		}
	}
	return nil
}

// LibraryBrowseFacets are the filter values present in the Library's visible
// set, before any filter is applied, so a client offers only choices that exist.
type LibraryBrowseFacets struct {
	Entities  []LibraryBrowseEntityFacet
	Fields    []LibraryBrowseFieldFacet
	Decades   []int
	Qualities []string
}

// LibraryBrowseFieldFacet is one text Media field's values in the Library,
// most items first then by value, with the item count of each.
type LibraryBrowseFieldFacet struct {
	Field  string
	Values []string
	Counts []int
}

// LibraryBrowseEntityFacet is the titles of one Entity Kind that the visible
// set actually reaches, in title order. Counts is parallel to Titles: how many
// distinct visible Media reach each title.
type LibraryBrowseEntityFacet struct {
	Kind   string
	Titles []string
	Counts []int
	// Members retains visible membership for browse-unit counting at the graph boundary.
	Members [][]MediaID
}

// LibraryBrowseResult is one page of a Library browse plus the size of the
// whole filtered set.
type LibraryBrowseResult struct {
	Total  int
	Items  []SourceItem
	Facets LibraryBrowseFacets
	// Letters is where each title initial starts in the filtered set, for a
	// title sort, or each field-value initial for a field sort; any other
	// order leaves it empty.
	Letters []LibraryBrowseLetter
	// Dates is the date histogram of a "field-date" sort, in browse order;
	// any other order leaves it empty.
	Dates []LibraryBrowseDate
	// Offset is the offset the page opens at: the query's, or where its Seek
	// landed.
	Offset int
}

type libraryBrowseCandidate struct {
	item        SourceItem
	rowID       int64
	year        int
	duration    int
	width       int
	height      int
	watched     bool
	inProgress  bool
	lastWatched int64
	rating      int
	// release is the release date as a YYYYMMDD number (a year alone is its
	// 1 January), audience the audience score in hundredths plus one, and
	// plays the Profile's play count plus one; 0 means the key is unknown.
	release  int64
	audience int64
	plays    int64
	// sortTitle is the admin- or provider-set sort title, "" when none is set.
	sortTitle string
	// field is the SortField value, "" when the item has none; fieldText the
	// TextFields values Text also matches.
	field     string
	fieldText []string
	// fields are the SortFields values in key order, "" where the item has
	// none; nil for any other sort.
	fields []string
	// fieldMS is the date SortField value in Unix milliseconds when
	// fieldDated is set.
	fieldMS    int64
	fieldDated bool
}

// firstSortKey is the first key of a "fields" sort, "" when the candidate
// has none.
func (c libraryBrowseCandidate) firstSortKey() string {
	if len(c.fields) == 0 {
		return ""
	}
	return c.fields[0]
}

// titleKey is the title a candidate sorts and letter-indexes by: its sort
// title when it has one, else its title (COALESCE(sort title, title)).
func (c libraryBrowseCandidate) titleKey() string {
	if c.sortTitle != "" {
		return c.sortTitle
	}
	return c.item.Title
}

// Merged library pages need the same title tie-breaker as the issuing store.
func (q LibraryBrowseQuery) needsBrowseTitleKey() bool {
	switch q.Sort {
	case "", LibraryBrowseSortTitle, LibraryBrowseSortYear, LibraryBrowseSortDuration, LibraryBrowseSortAudienceScore, LibraryBrowseSortField:
		return true
	}
	return false
}

// ValidLibraryBrowseSort reports whether sortKey is a known sort ("" is title).
func ValidLibraryBrowseSort(sortKey string) bool {
	switch sortKey {
	case "", LibraryBrowseSortTitle, LibraryBrowseSortYear, LibraryBrowseSortAdded,
		LibraryBrowseSortDuration, LibraryBrowseSortLastWatched, LibraryBrowseSortRandom,
		LibraryBrowseSortRating, LibraryBrowseSortReleaseDate, LibraryBrowseSortAudienceScore,
		LibraryBrowseSortPlays, LibraryBrowseSortField, LibraryBrowseSortFields, LibraryBrowseSortFieldDate:
		return true
	}
	return false
}

// ValidLibraryBrowseWatch reports whether watch is a known predicate ("" is none).
func ValidLibraryBrowseWatch(watch string) bool {
	switch watch {
	case "", LibraryBrowseWatchUnwatched, LibraryBrowseWatchInProgress, LibraryBrowseWatchWatched:
		return true
	}
	return false
}

// ValidLibraryBrowseQuality reports whether quality is a known tier ("" is none).
func ValidLibraryBrowseQuality(quality string) bool {
	return quality == "" || qualityTiers[quality]
}

// LibraryBrowse returns one page of a Library's visible Media with the total
// size of the filtered set. Visibility (reveal, allow-list, certification,
// trash, extras, per-Profile Mute) is the all-items Source's, so a browse never
// returns or counts an item a rail would hide. Watch state lives in a separate
// database from the catalog, so the candidate set is merged, filtered and
// sorted here rather than in one SQL statement. A plain date-field browse,
// the photo timeline, is answered in SQL instead (libraryBrowseDatesSQLLocked).
func (s *Store) LibraryBrowse(ctx context.Context, filter LibraryFilter, query LibraryBrowseQuery) (LibraryBrowseResult, error) {
	return s.libraryBrowse(ctx, filter, query, true)
}

// libraryBrowse is LibraryBrowse; dateSQL false keeps every browse on the Go
// path, so a test can compare the two.
func (s *Store) libraryBrowse(ctx context.Context, filter LibraryFilter, query LibraryBrowseQuery, dateSQL bool) (LibraryBrowseResult, error) {
	empty := LibraryBrowseResult{Items: []SourceItem{}, Letters: []LibraryBrowseLetter{}, Dates: []LibraryBrowseDate{}}
	if err := validLibraryBrowseMulti(query); err != nil {
		return empty, err
	}
	filter, ok := narrowLibraryFilter(filter, query.LibraryID)
	if !ok {
		return empty, nil
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return empty, err
	}
	limit := query.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := max(query.Offset, 0)
	watch, err := s.effectiveBrowseWatchLocked(ctx, query)
	if err != nil {
		return empty, err
	}
	query.Watch = watch
	if dateSQL {
		result, ok, err := s.libraryBrowseDatesSQLLocked(ctx, filter, query, limit, offset)
		if err != nil {
			return empty, err
		}
		if ok {
			return result, nil
		}
		result, ok, err = s.libraryBrowseSQLLocked(ctx, filter, query, limit, offset)
		if err != nil {
			return empty, err
		}
		if ok {
			return result, nil
		}
	}

	set, err := s.libraryVisibleSetLocked(ctx, filter, "")
	if err != nil || len(set.visible) == 0 {
		return empty, err
	}
	reader, visible, certify := set.reader, set.visible, set.certify
	candidates := set.candidates
	// Edition folding (CORE-2475): facets describe the folded cards; filters
	// and search run on every cut, then the survivors fold. Mute applies
	// after each fold.
	outrankers, err := editionOutrankers(ctx, reader, visible, certify)
	if err != nil {
		return empty, err
	}
	muted := map[MediaID]bool{}
	if query.ProfileID != "" {
		unmuted, err := s.libraryBrowseUnmutedLocked(ctx, reader, query.ProfileID, filter, slices.Clone(candidates))
		if err != nil {
			return empty, err
		}
		for _, c := range candidates {
			muted[c.item.ID] = true
		}
		for _, c := range unmuted {
			delete(muted, c.item.ID)
		}
	}
	cards := foldEditionCandidates(candidates, outrankers, muted)
	result := LibraryBrowseResult{Items: []SourceItem{}, Letters: []LibraryBrowseLetter{}, Dates: []LibraryBrowseDate{}}
	result.Facets = libraryBrowseFacets(cards)
	for _, kind := range query.FacetEntityKinds {
		facet, err := libraryBrowseEntityTitles(ctx, reader, kind, visible, cards, query.FacetMembers)
		if err != nil {
			return empty, err
		}
		result.Facets.Entities = append(result.Facets.Entities, facet)
	}
	facetQuery, filterQuery := query, query
	facetQuery.FieldFilters, filterQuery.FacetFields = nil, nil
	if _, result.Facets.Fields, err = libraryBrowseFieldFacets(ctx, reader, visible, facetQuery, cards); err != nil {
		return empty, err
	}
	if candidates, _, err = libraryBrowseFieldFacets(ctx, reader, visible, filterQuery, candidates); err != nil {
		return empty, err
	}

	if err := libraryBrowseTextFields(ctx, reader, visible, query, candidates); err != nil {
		return empty, err
	}
	if err := libraryBrowseDateField(ctx, reader, visible, query, candidates); err != nil {
		return empty, err
	}
	candidates = filterLibraryBrowseText(candidates, query.Text)
	for i := range query.EntityFilters {
		related, err := libraryBrowseCandidates(ctx, reader, certify, visible, &query.EntityFilters[i], nil)
		if err != nil {
			return empty, err
		}
		keep := make(map[MediaID]bool, len(related))
		for _, c := range related {
			keep[c.item.ID] = true
		}
		candidates = slices.DeleteFunc(candidates, func(c libraryBrowseCandidate) bool { return !keep[c.item.ID] })
	}
	if err := s.libraryBrowseKeysLocked(ctx, reader, visible, query, candidates); err != nil {
		return empty, err
	}
	candidates = slices.DeleteFunc(candidates, func(c libraryBrowseCandidate) bool {
		return !libraryBrowseMatches(c, query)
	})
	candidates = foldEditionCandidates(candidates, outrankers, muted)
	if query.PhotoStacks {
		primaries, err := photoStackPrimaries(ctx, reader, query.LibraryID)
		if err != nil {
			return empty, err
		}
		candidates = collapsePhotoStacks(candidates, primaries)
	}
	sortLibraryBrowse(candidates, query)
	switch query.Sort {
	case "", LibraryBrowseSortTitle:
		result.Letters = libraryBrowseLetters(candidates, libraryBrowseCandidate.titleKey)
	case LibraryBrowseSortField:
		// Items without a value trail the order and open no bucket.
		valued := candidates[:len(candidates)-countBlankField(candidates)]
		result.Letters = libraryBrowseLetters(valued, func(c libraryBrowseCandidate) string { return c.field })
	case LibraryBrowseSortFields:
		if len(query.SortFields) == 0 {
			break
		}
		// Letters index the first key; items without one trail the order
		// and open no bucket.
		blank := 0
		for _, c := range candidates {
			if c.firstSortKey() == "" {
				blank++
			}
		}
		valued := candidates[:len(candidates)-blank]
		result.Letters = libraryBrowseLetters(valued, libraryBrowseCandidate.firstSortKey)
	case LibraryBrowseSortFieldDate:
		result.Dates = libraryBrowseDates(candidates, query.DateBucket)
		if query.Seek != "" {
			if at, ok := libraryBrowseSeek(result.Dates, query.Seek, query.Descending); ok {
				offset = at
			}
		}
	}
	result.Offset = offset

	result.Total = len(candidates)
	if offset < len(candidates) {
		page := candidates[offset:min(offset+limit, len(candidates))]
		result.Items = make([]SourceItem, len(page))
		for i, c := range page {
			result.Items[i] = c.item
			if key := browseSortKey(c.titleKey()); query.needsBrowseTitleKey() && key != strings.ToLower(c.item.Title) {
				result.Items[i].BrowseTitleKey = key
			}
		}
	}
	if err := s.annotateLibraryItemsLocked(ctx, reader, filter, query.ProfileID, result.Items); err != nil {
		return empty, err
	}
	return result, nil
}

// annotateLibraryItemsLocked badges one page of a Library view's items:
// restricted, muted and locked. The Mute badge is read from the browsed
// Library's own plane, the same one the Mute filter read, so an Encrypted
// Library's items are badged too. The caller holds s.mu.
func (s *Store) annotateLibraryItemsLocked(ctx context.Context, reader *sql.DB, filter LibraryFilter, profileID ProfileID, items []SourceItem) error {
	if err := s.annotateRestrictedLocked(ctx, nil, items); err != nil {
		return err
	}
	if profileID != "" {
		if err := s.annotateMutedLocked(ctx, reader, profileID, items); err != nil {
			return err
		}
	}
	if !filter.PlaybackGate {
		if err := s.annotateLockedLocked(ctx, filter.Certification, items, filter.GrantedMediaIDs); err != nil {
			return err
		}
	}
	return nil
}

func libraryBrowseCandidates(ctx context.Context, reader *sql.DB, certify func() (string, []any), visible []LibraryID, entityFilter *EntityFilter, only []MediaID) ([]libraryBrowseCandidate, error) {
	// only, when set, narrows the read to those Media. The library term is
	// then written +m.library_id so the planner reads those rows by primary
	// key rather than scanning the Library.
	libraryColumn := "m.library_id"
	if len(only) > 0 {
		libraryColumn = "+m.library_id"
	}
	where, args := libraryVisibleMediaClause(libraryColumn, visible, certify)
	entityClause, entityArgs := entityRelationFilterSQL(entityFilter, visible, true)
	args = append(args, entityArgs...)
	onlyClause := ""
	if len(only) > 0 {
		onlyClause = " AND m.id IN (" + sqlPlaceholders(len(only)) + ")"
		for _, id := range only {
			args = append(args, string(id))
		}
	}
	// #nosec G202 -- interpolated fragments are internally generated placeholders and closed filter SQL.
	rows, err := reader.QueryContext(ctx, `
		SELECT m.id, m.title, m.library_id, m.duration_seconds, COALESCE(m.year, 0), m.video_width, m.video_height, m.rowid
		FROM media m
		WHERE `+where+entityClause+onlyClause+`
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	candidates := []libraryBrowseCandidate{}
	for rows.Next() {
		var c libraryBrowseCandidate
		if err := rows.Scan(&c.item.ID, &c.item.Title, &c.item.LibraryID, &c.duration, &c.year, &c.width, &c.height, &c.rowID); err != nil {
			return nil, err
		}
		c.item.Kind = "media"
		c.item.Summary = mediaDurationSummary(c.duration)
		candidates = append(candidates, c)
	}
	return candidates, rows.Err()
}

// libraryVisibleMediaClause is the WHERE body every Library view reads its
// Media through: the visible Libraries (by libraryColumn, m.library_id or
// +m.library_id), not trashed, not an extra, not wholly missing on disk, and
// the plane's certification clause.
func libraryVisibleMediaClause(libraryColumn string, visible []LibraryID, certify func() (string, []any)) (string, []any) {
	args := make([]any, 0, len(visible))
	for _, id := range visible {
		args = append(args, id)
	}
	certClause, certArgs := certify()
	args = append(args, certArgs...)
	return libraryColumn + ` IN (` + sqlPlaceholders(len(visible)) + `)
		  AND m.trashed_at_ms IS NULL` + mediaExcludeExtrasClause + mediaPresentClause + certClause, args
}

// libraryBrowseUnmutedLocked applies the per-Profile Mute predicate to the
// whole candidate set, before counting, so the total never counts a hidden item.
// relations is the plane the candidates were read from: an Encrypted Library
// keeps its relations in its own catalog.
func (s *Store) libraryBrowseUnmutedLocked(ctx context.Context, relations *sql.DB, profileID ProfileID, filter LibraryFilter, candidates []libraryBrowseCandidate) ([]libraryBrowseCandidate, error) {
	items := make([]SourceItem, len(candidates))
	for i, c := range candidates {
		items[i] = c.item
	}
	kept, err := s.applyMuteFilterLocked(ctx, relations, profileID, filter, items)
	if err != nil {
		return nil, err
	}
	if len(kept) == len(items) {
		return candidates, nil
	}
	keep := make(map[MediaID]bool, len(kept))
	for _, item := range kept {
		keep[item.ID] = true
	}
	return slices.DeleteFunc(candidates, func(c libraryBrowseCandidate) bool { return !keep[c.item.ID] }), nil
}

type browseProgress struct {
	watched     bool
	inProgress  bool
	lastWatched int64
	lastPlayed  int64
	plays       int64
}

func (s *Store) browseProgressLocked(ctx context.Context, profileID ProfileID) (map[MediaID]browseProgress, error) {
	rows, err := s.eventsR.QueryContext(ctx, `
		SELECT media_id, watched, position_seconds, channel_context,
		       last_played_at_ms, updated_at_ms, play_count
		FROM playback_progress
		WHERE profile_id = ?
	`, profileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byMedia := map[MediaID]browseProgress{}
	for rows.Next() {
		var id MediaID
		var watched, position, channelContext int
		var played sql.NullInt64
		var updated, plays int64
		if err := rows.Scan(&id, &watched, &position, &channelContext, &played, &updated, &plays); err != nil {
			return nil, err
		}
		// A real play time always counts. Without one the row's update time
		// stands in, unless nothing is watched on it: that is a cleared mark.
		var last int64
		switch {
		case played.Valid:
			last = played.Int64
		case watched != 0 || position != 0:
			last = updated
		}
		byMedia[id] = browseProgress{
			watched:     watched != 0,
			inProgress:  watched == 0 && position >= resumeFloorSeconds && channelContext == 0,
			lastWatched: last,
			lastPlayed:  played.Int64,
			plays:       max(plays, 0),
		}
	}
	return byMedia, rows.Err()
}

func (s *Store) libraryBrowseProgressLocked(ctx context.Context, profileID ProfileID, candidates []libraryBrowseCandidate) error {
	byMedia, err := s.browseProgressLocked(ctx, profileID)
	if err != nil {
		return err
	}
	for i := range candidates {
		p := byMedia[candidates[i].item.ID]
		candidates[i].watched = p.watched
		candidates[i].inProgress = p.inProgress
		candidates[i].lastWatched = p.lastWatched
		// An unplayed item has a known count of 0.
		candidates[i].plays = p.plays + 1
	}
	return nil
}

// libraryBrowseKeysLocked attaches the browse keys the query's filters and
// sort read beyond the catalog row: the Profile's progress, play counts and
// ratings, and the release date and audience score fields. visible names the
// Libraries the candidates were read from. The caller holds s.mu.
func (s *Store) libraryBrowseKeysLocked(ctx context.Context, reader *sql.DB, visible []LibraryID, query LibraryBrowseQuery, candidates []libraryBrowseCandidate) error {
	if query.ProfileID != "" && (query.Watch != "" || query.Sort == LibraryBrowseSortLastWatched || query.Sort == LibraryBrowseSortPlays) {
		if err := s.libraryBrowseProgressLocked(ctx, query.ProfileID, candidates); err != nil {
			return err
		}
	}
	if query.ProfileID != "" && (query.MinRating > 0 || query.Sort == LibraryBrowseSortRating) {
		if err := s.libraryBrowseRatingsLocked(ctx, query.ProfileID, candidates); err != nil {
			return err
		}
	}
	switch query.Sort {
	case LibraryBrowseSortReleaseDate:
		return libraryBrowseReleaseDates(ctx, reader, visible, candidates)
	case LibraryBrowseSortAudienceScore:
		return libraryBrowseAudienceScores(ctx, reader, visible, candidates)
	}
	return nil
}

// libraryBrowseFieldRows reads one Media field's values, from the given side
// table and value column, for the Media of the visible Libraries.
func libraryBrowseFieldRows(ctx context.Context, reader *sql.DB, table, column, field string, visible []LibraryID, scan func(*sql.Rows) error) error {
	args := make([]any, 0, len(visible)+1)
	args = append(args, field)
	for _, id := range visible {
		args = append(args, id)
	}
	// #nosec G202 -- table and column are closed internal names; only generated placeholders are interpolated.
	rows, err := reader.QueryContext(ctx, `
		SELECT f.media_id, f.`+column+`
		FROM `+table+` f JOIN media m ON m.id = f.media_id
		WHERE f.field = ? AND m.library_id IN (`+sqlPlaceholders(len(visible))+`)
	`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// libraryBrowseReleaseDates attaches each candidate's release date: its
// release-date field, else 1 January of its year.
func libraryBrowseReleaseDates(ctx context.Context, reader *sql.DB, visible []LibraryID, candidates []libraryBrowseCandidate) error {
	byMedia := map[MediaID]int64{}
	err := libraryBrowseFieldRows(ctx, reader, "media_field_date", "value_ms", releaseDateField, visible, func(rows *sql.Rows) error {
		var id MediaID
		var ms int64
		if err := rows.Scan(&id, &ms); err != nil {
			return err
		}
		if day := millisToDate(ms); day.Year() > 0 {
			byMedia[id] = int64(day.Year())*10000 + int64(day.Month())*100 + int64(day.Day())
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i := range candidates {
		c := &candidates[i]
		if release, ok := byMedia[c.item.ID]; ok {
			c.release = release
		} else if c.year > 0 {
			c.release = int64(c.year)*10000 + 101
		}
	}
	return nil
}

// libraryBrowseAudienceScores attaches each candidate's 0-10 audience score
// by the rule cards use: a value off that scale, a zero, or a score
// with a stored zero vote count is no score (CORE-2524).
func libraryBrowseAudienceScores(ctx context.Context, reader *sql.DB, visible []LibraryID, candidates []libraryBrowseCandidate) error {
	votes := map[MediaID]sql.NullFloat64{}
	err := libraryBrowseFieldRows(ctx, reader, "media_field_real", "value", audienceScoreVotesField, visible, func(rows *sql.Rows) error {
		var id MediaID
		var raw sql.NullFloat64
		if err := rows.Scan(&id, &raw); err != nil {
			return err
		}
		votes[id] = raw
		return nil
	})
	if err != nil {
		return err
	}
	byMedia := map[MediaID]int64{}
	err = libraryBrowseFieldRows(ctx, reader, "media_field_real", "value", audienceScoreField, visible, func(rows *sql.Rows) error {
		var id MediaID
		var raw sql.NullFloat64
		if err := rows.Scan(&id, &raw); err != nil {
			return err
		}
		if score := votedAudienceScore(raw, votes[id]); score != nil {
			byMedia[id] = int64(math.Round(*score*100)) + 1
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i := range candidates {
		candidates[i].audience = byMedia[candidates[i].item.ID]
	}
	return nil
}

// libraryBrowseRatingsLocked attaches the Profile's own Media ratings.
func (s *Store) libraryBrowseRatingsLocked(ctx context.Context, profileID ProfileID, candidates []libraryBrowseCandidate) error {
	byMedia, err := s.browseRatingsLocked(ctx, profileID, ItemTargetMedia)
	if err != nil {
		return err
	}
	for i := range candidates {
		candidates[i].rating = byMedia[candidates[i].item.ID]
	}
	return nil
}

func (s *Store) browseRatingsLocked(ctx context.Context, profileID ProfileID, kind string) (map[MediaID]int, error) {
	rows, err := s.eventsR.QueryContext(ctx, `
		SELECT target_id, rating
		FROM item_rating
		WHERE profile_id = ? AND target_kind = ?
	`, profileID, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ratings := map[MediaID]int{}
	for rows.Next() {
		var id MediaID
		var rating int
		if err := rows.Scan(&id, &rating); err != nil {
			return nil, err
		}
		ratings[id] = rating
	}
	return ratings, rows.Err()
}

// libraryBrowseEntityTitles lists the Entities of one kind that at least one
// visible candidate belongs to, each with how many distinct visible candidates
// reach it. It is built from the candidates, never from the Library's whole
// Entity table, so a title reachable only through Media the caller cannot see
// (certification, Mute) is not offered as a filter and never counted. Past the
// cap it keeps the most used titles (ties by title), then answers in title
// order.
func libraryBrowseEntityTitles(ctx context.Context, reader *sql.DB, kind string, visible []LibraryID, candidates []libraryBrowseCandidate, includeMembers bool) (LibraryBrowseEntityFacet, error) {
	facet := LibraryBrowseEntityFacet{Kind: kind, Titles: []string{}, Counts: []int{}}
	if len(candidates) == 0 {
		return facet, nil
	}
	libraries, libraryArgs := libraryIDPlaceholders(visible)
	shown := make(map[MediaID]bool, len(candidates))
	for _, candidate := range candidates {
		shown[candidate.item.ID] = true
	}

	from := "entity e JOIN entity_relation r ON r.from_entity_id = e.id"
	args := []any{kind}
	// Drive a narrow browse from the candidate Media's reverse links. A
	// large browse still scans the chosen kind's links once.
	const maxCandidateDrivenFacet = 512
	if len(shown) <= maxCandidateDrivenFacet {
		ids := make([]MediaID, 0, len(shown))
		for id := range shown {
			ids = append(ids, id)
		}
		encoded, err := json.Marshal(ids)
		if err != nil {
			return facet, err
		}
		from = `json_each(?) c
			CROSS JOIN entity_relation r ON r.to_media_id = c.value
			CROSS JOIN entity e ON e.id = r.from_entity_id`
		args = []any{string(encoded), kind}
	}
	args = append(args, libraryArgs...)
	// #nosec G202 -- fixed joins, generated placeholders and bound scope.
	rows, err := reader.QueryContext(ctx, `
		SELECT e.title, r.to_media_id
		FROM `+from+`
		WHERE e.kind = ? AND e.library_id IN (`+libraries+`)
		  AND e.trashed_at_ms IS NULL AND r.to_media_id IS NOT NULL
	`, args...)
	if err != nil {
		return facet, err
	}
	defer rows.Close()
	return collectLibraryBrowseEntityFacet(facet, rows, shown, includeMembers)
}

// collectLibraryBrowseEntityFacet counts the (title, Media) rows of one
// Entity Kind's facet into its top titles. shown, when non-nil, keeps only
// the rows of those Media.
func collectLibraryBrowseEntityFacet(facet LibraryBrowseEntityFacet, rows *sql.Rows, shown map[MediaID]bool, includeMembers bool) (LibraryBrowseEntityFacet, error) {
	// Two Entities may share a title; a Media reaching both counts once.
	reached := map[string]map[MediaID]bool{}
	for rows.Next() {
		var title string
		var mediaID MediaID
		if err := rows.Scan(&title, &mediaID); err != nil {
			return facet, err
		}
		if shown != nil && !shown[mediaID] {
			continue
		}
		if reached[title] == nil {
			reached[title] = map[MediaID]bool{}
		}
		reached[title][mediaID] = true
	}
	if err := rows.Err(); err != nil {
		return facet, err
	}
	counts := make(map[string]int, len(reached))
	for title, media := range reached {
		counts[title] = len(media)
	}
	facet.Titles = topEntityTitles(counts, libraryBrowseEntityFacetCap)
	facet.Counts = make([]int, len(facet.Titles))
	if includeMembers {
		facet.Members = make([][]MediaID, len(facet.Titles))
	}
	for i, title := range facet.Titles {
		facet.Counts[i] = counts[title]
		if includeMembers {
			for id := range reached[title] {
				facet.Members[i] = append(facet.Members[i], id)
			}
		}
	}
	return facet, nil
}

// topEntityTitles keeps at most limit titles, the ones with the highest counts
// (ties by title), and answers them in title order: case-insensitive, then
// exact.
func topEntityTitles(counts map[string]int, limit int) []string {
	byTitle := func(a, b string) int {
		if c := strings.Compare(strings.ToLower(a), strings.ToLower(b)); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	}
	titles := make([]string, 0, len(counts))
	for title := range counts {
		titles = append(titles, title)
	}
	if len(titles) > limit {
		slices.SortFunc(titles, func(a, b string) int {
			if c := counts[b] - counts[a]; c != 0 {
				return c
			}
			return byTitle(a, b)
		})
		titles = titles[:limit]
	}
	slices.SortFunc(titles, byTitle)
	return titles
}

func libraryBrowseFacets(candidates []libraryBrowseCandidate) LibraryBrowseFacets {
	decades := map[int]bool{}
	tiers := map[string]bool{}
	for _, c := range candidates {
		if c.year > 0 {
			decades[c.year/10*10] = true
		}
		if c.height > 0 {
			tiers[QualityTierForHeight(c.height)] = true
		}
	}
	return libraryBrowseFacetsOf(decades, tiers)
}

// libraryBrowseFacetsOf lists the decade and quality facets present, newest
// decade and best tier first.
func libraryBrowseFacetsOf(decades map[int]bool, tiers map[string]bool) LibraryBrowseFacets {
	facets := LibraryBrowseFacets{Entities: []LibraryBrowseEntityFacet{}, Decades: make([]int, 0, len(decades)), Qualities: []string{}}
	for decade := range decades {
		facets.Decades = append(facets.Decades, decade)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(facets.Decades)))
	for _, tier := range []string{QualityTierUHD, QualityTierHD1080, QualityTierHD720, QualityTierSD} {
		if tiers[tier] {
			facets.Qualities = append(facets.Qualities, tier)
		}
	}
	return facets
}

// filterLibraryBrowseText drops the candidates whose title and sort title do
// not each hold every word of text, folded as keyword search folds them. It
// runs on the candidates themselves, so an Entity listing matches the
// Entity's own title, not the titles of the Media it reaches.
func filterLibraryBrowseText(candidates []libraryBrowseCandidate, text string) []libraryBrowseCandidate {
	words := strings.Fields(foldSearchText(text))
	if len(words) == 0 {
		return candidates
	}
	holdsAll := func(title string) bool {
		folded := foldSearchText(title)
		for _, word := range words {
			if !strings.Contains(folded, word) {
				return false
			}
		}
		return true
	}
	return slices.DeleteFunc(candidates, func(c libraryBrowseCandidate) bool {
		if holdsAll(c.item.Title) || (c.sortTitle != "" && holdsAll(c.sortTitle)) {
			return false
		}
		return len(c.fieldText) == 0 || !holdsAll(c.item.Title+" "+strings.Join(c.fieldText, " "))
	})
}

func libraryBrowseMatches(c libraryBrowseCandidate, query LibraryBrowseQuery) bool {
	switch query.Watch {
	case LibraryBrowseWatchUnwatched:
		if c.watched {
			return false
		}
	case LibraryBrowseWatchInProgress:
		if !c.inProgress {
			return false
		}
	case LibraryBrowseWatchWatched:
		if !c.watched {
			return false
		}
	}
	if query.YearFrom > 0 && c.year < query.YearFrom {
		return false
	}
	if query.YearTo > 0 && (c.year == 0 || c.year > query.YearTo) {
		return false
	}
	// An un-probed item (height 0) has no known tier, so it matches no quality.
	if query.Quality != "" && (c.height <= 0 || QualityTierForHeight(c.height) != query.Quality) {
		return false
	}
	if len(query.Qualities) > 0 && (c.height <= 0 || !slices.Contains(query.Qualities, QualityTierForHeight(c.height))) {
		return false
	}
	if len(query.YearRanges) > 0 && !slices.ContainsFunc(query.YearRanges, func(r LibraryBrowseYearRange) bool {
		return c.year > 0 && c.year >= r.From && (r.To == 0 || c.year <= r.To)
	}) {
		return false
	}
	// An unrated item (rating 0) matches no minimum.
	if query.MinRating > 0 && c.rating < query.MinRating {
		return false
	}
	return true
}

// sortLibraryBrowse orders candidates by the query's key. Items missing the key
// (no year, no duration, never watched, unrated) sort last in BOTH directions so a
// descending sort does not open on a wall of blanks; every order is made total
// by a title-then-id tie-break.
func sortLibraryBrowse(candidates []libraryBrowseCandidate, query LibraryBrowseQuery) {
	if query.Sort == LibraryBrowseSortRandom {
		keys := make(map[MediaID][sha256.Size]byte, len(candidates))
		for _, c := range candidates {
			keys[c.item.ID] = sha256.Sum256([]byte(query.Seed + "\x00" + string(c.item.ID)))
		}
		sort.Slice(candidates, func(i, j int) bool {
			a, b := keys[candidates[i].item.ID], keys[candidates[j].item.ID]
			if cmp := bytes.Compare(a[:], b[:]); cmp != 0 {
				return cmp < 0
			}
			return candidates[i].item.ID < candidates[j].item.ID
		})
		return
	}
	byTitle := libraryBrowseByTitle(candidates)
	var key func(libraryBrowseCandidate) int64
	switch query.Sort {
	case LibraryBrowseSortYear:
		key = func(c libraryBrowseCandidate) int64 { return int64(c.year) }
	case LibraryBrowseSortAdded:
		key = func(c libraryBrowseCandidate) int64 { return c.rowID }
	case LibraryBrowseSortDuration:
		key = func(c libraryBrowseCandidate) int64 { return int64(c.duration) }
	case LibraryBrowseSortLastWatched:
		key = func(c libraryBrowseCandidate) int64 { return c.lastWatched }
	case LibraryBrowseSortRating:
		key = func(c libraryBrowseCandidate) int64 { return int64(c.rating) }
	case LibraryBrowseSortReleaseDate:
		key = func(c libraryBrowseCandidate) int64 { return c.release }
	case LibraryBrowseSortAudienceScore:
		key = func(c libraryBrowseCandidate) int64 { return c.audience }
	case LibraryBrowseSortPlays:
		key = func(c libraryBrowseCandidate) int64 { return c.plays }
	case LibraryBrowseSortField:
		sortLibraryBrowseField(candidates, query.Descending, byTitle)
		return
	case LibraryBrowseSortFields:
		sortLibraryBrowseFields(candidates, query.Descending, byTitle)
		return
	case LibraryBrowseSortFieldDate:
		sortLibraryBrowseFieldDate(candidates, query.Descending, byTitle)
		return
	}
	slices.SortFunc(candidates, func(a, b libraryBrowseCandidate) int {
		if key == nil {
			if query.Descending {
				return byTitle(b, a)
			}
			return byTitle(a, b)
		}
		ka, kb := key(a), key(b)
		switch {
		case ka == kb:
			return byTitle(a, b)
		case ka <= 0:
			return 1
		case kb <= 0:
			return -1
		case (ka < kb) != query.Descending:
			return -1
		}
		return 1
	})
}

// browseSortKey folds the case of A to Z only, as SQLite's NOCASE does. The SQL
// path sorts with NOCASE to stay on the title index, and a filter that needs
// this path must not reorder the page it narrows.
func browseSortKey(value string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, value)
}

// libraryBrowseByTitle is the title-then-id order every browse sort falls
// back to: the lower-cased title key, then the Media ID.
func libraryBrowseByTitle(candidates []libraryBrowseCandidate) func(a, b libraryBrowseCandidate) int {
	titles := make(map[MediaID]string, len(candidates))
	for _, c := range candidates {
		titles[c.item.ID] = browseSortKey(c.titleKey())
	}
	return func(a, b libraryBrowseCandidate) int {
		if cmp := strings.Compare(titles[a.item.ID], titles[b.item.ID]); cmp != 0 {
			return cmp
		}
		return strings.Compare(string(a.item.ID), string(b.item.ID))
	}
}

// narrowLibraryFilter narrows a caller's Library filter to the one browsed
// Library, reporting false when the caller may not see it at all.
func narrowLibraryFilter(filter LibraryFilter, libraryID LibraryID) (LibraryFilter, bool) {
	if libraryID == "" {
		return filter, false
	}
	if len(filter.AllowedIDs) == 0 && !filter.AllLibraries {
		return filter, false
	}
	if len(filter.AllowedIDs) > 0 && !slices.Contains(filter.AllowedIDs, libraryID) {
		return filter, false
	}
	filter.AllowedIDs = []LibraryID{libraryID}
	return filter, true
}

// libraryVisibleSet is every Media of one browsed Library the caller may see,
// with the catalog plane it was read from. visible is empty when the Library is
// hidden from the caller or is a sealed Encrypted Library.
type libraryVisibleSet struct {
	reader     *sql.DB
	visible    []LibraryID
	certify    func() (string, []any)
	candidates []libraryBrowseCandidate
}

// libraryVisibleScopeLocked selects the Libraries a narrowed filter shows,
// with the plane to read them from and its certification clause, without
// reading any Media. The caller holds s.mu.
func (s *Store) libraryVisibleScopeLocked(ctx context.Context, filter LibraryFilter) (libraryVisibleSet, error) {
	set := libraryVisibleSet{reader: s.catalogR}
	libraries, err := loadLibraries(ctx, s.catalogR)
	if err != nil {
		return libraryVisibleSet{}, err
	}
	// AllowedIDs is the one browsed Library, so at most one is visible and its
	// catalog plane holds every row this read needs.
	// certify renders the certification clause for the plane being read: an
	// Encrypted Library's own catalog has no library table to join.
	set.certify = func() (string, []any) {
		return certificationFilterSQL(filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
	}
	for _, library := range libraries {
		if !libraryVisible(library, filter) {
			continue
		}
		if library.Encrypted {
			// A sealed Encrypted Library has no readable plane: it browses empty.
			db := s.encryptedDBs[library.ID]
			if db == nil || db.state != "unsealed-registered" || db.reader == nil {
				continue
			}
			set.reader = db.reader
			pluginID := ""
			if library.PluginID != nil {
				pluginID = *library.PluginID
			}
			set.certify = func() (string, []any) {
				return planeCertificationFilterSQL(pluginID, filter.Certification, filter.PlaybackGate, filter.GrantedMediaIDs)
			}
		}
		set.visible = append(set.visible, library.ID)
	}
	return set, nil
}

// libraryVisibleSetLocked reads the visible, unmuted Media of the one Library
// a narrowed filter allows. Visibility (reveal, allow-list, certification,
// trash, extras, per-Profile Mute) is the all-items Source's, so every Library
// view built on it hides exactly what a rail would hide. The caller holds s.mu.
func (s *Store) libraryVisibleSetLocked(ctx context.Context, filter LibraryFilter, profileID ProfileID) (libraryVisibleSet, error) {
	set, err := s.libraryVisibleScopeLocked(ctx, filter)
	if err != nil || len(set.visible) == 0 {
		return set, err
	}

	candidates, err := libraryBrowseCandidates(ctx, set.reader, set.certify, set.visible, nil, nil)
	if err != nil {
		return libraryVisibleSet{}, err
	}
	// Sort titles live on the catalog plane only; an Encrypted Library's items
	// sort by their titles.
	if set.reader == s.catalogR {
		sortTitles := map[MediaID]string{}
		for _, libraryID := range set.visible {
			if err := librarySortTitles(ctx, set.reader, libraryID, sortTitles); err != nil {
				return libraryVisibleSet{}, err
			}
		}
		for i := range candidates {
			candidates[i].sortTitle = sortTitles[candidates[i].item.ID]
		}
	}
	if profileID != "" {
		candidates, err = s.libraryBrowseUnmutedLocked(ctx, set.reader, profileID, filter, candidates)
		if err != nil {
			return libraryVisibleSet{}, err
		}
	}
	set.candidates = candidates
	return set, nil
}

// libraryBrowseTextFields attaches the text Media field values a field sort
// orders by and a text filter also matches. It reads nothing when the query
// needs neither.
func libraryBrowseTextFields(ctx context.Context, reader *sql.DB, visible []LibraryID, query LibraryBrowseQuery, candidates []libraryBrowseCandidate) error {
	sortByField := query.Sort == LibraryBrowseSortField && query.SortField != ""
	sortByFields := query.Sort == LibraryBrowseSortFields && len(query.SortFields) > 0
	matchFieldText := len(query.TextFields) > 0 && strings.TrimSpace(query.Text) != ""
	if !sortByField && !sortByFields && !matchFieldText {
		return nil
	}
	at := make(map[MediaID]int, len(candidates))
	for i, c := range candidates {
		at[c.item.ID] = i
	}
	if sortByField {
		err := libraryBrowseFieldRows(ctx, reader, "media_field_text", "value", query.SortField, visible, func(rows *sql.Rows) error {
			var id MediaID
			var value string
			if err := rows.Scan(&id, &value); err != nil {
				return err
			}
			if i, ok := at[id]; ok {
				candidates[i].field = strings.TrimSpace(value)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	if sortByFields {
		for i := range candidates {
			candidates[i].fields = make([]string, len(query.SortFields))
		}
		for key, field := range query.SortFields {
			err := libraryBrowseFieldRows(ctx, reader, "media_field_text", "value", field, visible, func(rows *sql.Rows) error {
				var id MediaID
				var value string
				if err := rows.Scan(&id, &value); err != nil {
					return err
				}
				if i, ok := at[id]; ok {
					candidates[i].fields[key] = browseSortKey(strings.TrimSpace(value))
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
	}
	if !matchFieldText {
		return nil
	}
	for _, field := range query.TextFields {
		err := libraryBrowseFieldRows(ctx, reader, "media_field_text", "value", field, visible, func(rows *sql.Rows) error {
			var id MediaID
			var value string
			if err := rows.Scan(&id, &value); err != nil {
				return err
			}
			if i, ok := at[id]; ok && value != "" {
				candidates[i].fieldText = append(candidates[i].fieldText, value)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// sortLibraryBrowseField orders candidates by their field value, ignoring
// case, then by title in the same direction. Items without a value sort last
// in both directions, by title.
func sortLibraryBrowseField(candidates []libraryBrowseCandidate, descending bool, byTitle func(a, b libraryBrowseCandidate) int) {
	keys := make(map[MediaID]string, len(candidates))
	for _, c := range candidates {
		keys[c.item.ID] = browseSortKey(c.field)
	}
	slices.SortFunc(candidates, func(a, b libraryBrowseCandidate) int {
		ka, kb := keys[a.item.ID], keys[b.item.ID]
		switch {
		case ka == "" && kb == "":
			return byTitle(a, b)
		case ka == "":
			return 1
		case kb == "":
			return -1
		}
		cmp := strings.Compare(ka, kb)
		if cmp == 0 {
			cmp = byTitle(a, b)
		}
		if descending {
			return -cmp
		}
		return cmp
	})
}

// sortLibraryBrowseFields orders candidates by each of their fields in turn,
// ignoring case, then by title, all in the same direction. At each key an
// item without a value sorts after the items that have one, in both
// directions, before the next key decides; items with no value at any key
// sort last by title, as a single field sort leaves them.
func sortLibraryBrowseFields(candidates []libraryBrowseCandidate, descending bool, byTitle func(a, b libraryBrowseCandidate) int) {
	slices.SortFunc(candidates, func(a, b libraryBrowseCandidate) int {
		valued := false
		for key := range a.fields {
			ka, kb := a.fields[key], b.fields[key]
			switch {
			case ka == kb:
				valued = valued || ka != ""
				continue
			case ka == "":
				return 1
			case kb == "":
				return -1
			}
			if descending {
				return strings.Compare(kb, ka)
			}
			return strings.Compare(ka, kb)
		}
		if descending && valued {
			return byTitle(b, a)
		}
		return byTitle(a, b)
	})
}

func countBlankField(candidates []libraryBrowseCandidate) int {
	n := 0
	for _, c := range candidates {
		if c.field == "" {
			n++
		}
	}
	return n
}

// maxLibraryBrowseFieldFacetValues caps the values one field facet reports,
// most items first, so a free-text field cannot make the facet Library-sized.
const maxLibraryBrowseFieldFacetValues = 50

// topLibraryBrowseFieldValues orders a field's values most items first, then
// by value, keeping at most maxLibraryBrowseFieldFacetValues.
func topLibraryBrowseFieldValues(counts map[string]int) ([]string, []int) {
	values := make([]string, 0, len(counts))
	for value := range counts {
		values = append(values, value)
	}
	slices.SortFunc(values, func(a, b string) int {
		if counts[a] != counts[b] {
			return counts[b] - counts[a]
		}
		return strings.Compare(a, b)
	})
	if len(values) > maxLibraryBrowseFieldFacetValues {
		values = values[:maxLibraryBrowseFieldFacetValues]
	}
	counted := make([]int, len(values))
	for i, value := range values {
		counted[i] = counts[value]
	}
	return values, counted
}

// libraryBrowseFieldFacets reports query.FacetFields over candidates, then
// drops the candidates query.FieldFilters rule out. It reads each named
// field once and nothing when the query names none.
func libraryBrowseFieldFacets(ctx context.Context, reader *sql.DB, visible []LibraryID, query LibraryBrowseQuery, candidates []libraryBrowseCandidate) ([]libraryBrowseCandidate, []LibraryBrowseFieldFacet, error) {
	facets := []LibraryBrowseFieldFacet{}
	if len(query.FacetFields) == 0 && len(query.FieldFilters) == 0 {
		return candidates, facets, nil
	}
	fields := slices.Clone(query.FacetFields)
	for field := range query.FieldFilters {
		if !slices.Contains(fields, field) {
			fields = append(fields, field)
		}
	}
	values := make(map[string]map[MediaID][]string, len(fields))
	for _, field := range fields {
		byMedia := map[MediaID][]string{}
		err := libraryBrowseFieldRows(ctx, reader, "media_field_text", "value", field, visible, func(rows *sql.Rows) error {
			var id MediaID
			var value string
			if err := rows.Scan(&id, &value); err != nil {
				return err
			}
			byMedia[id] = append(byMedia[id], value)
			return nil
		})
		if err != nil {
			return nil, nil, err
		}
		values[field] = byMedia
	}
	for _, field := range query.FacetFields {
		counts := map[string]int{}
		for _, c := range candidates {
			for _, value := range slices.Compact(slices.Sorted(slices.Values(values[field][c.item.ID]))) {
				if strings.TrimSpace(value) != "" {
					counts[value]++
				}
			}
		}
		ranked, counted := topLibraryBrowseFieldValues(counts)
		facets = append(facets, LibraryBrowseFieldFacet{Field: field, Values: ranked, Counts: counted})
	}
	if len(query.FieldFilters) > 0 {
		candidates = slices.DeleteFunc(candidates, func(c libraryBrowseCandidate) bool {
			for field, want := range query.FieldFilters {
				if !slices.Contains(values[field][c.item.ID], want) {
					return true
				}
			}
			return false
		})
	}
	return candidates, facets, nil
}
