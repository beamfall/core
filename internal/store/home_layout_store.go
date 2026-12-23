package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Home layout v2 storage (ADR-0251 §3.2, §3.7; CORE-4190).

const (
	HomeLayoutRevisionSave    = "save"
	HomeLayoutRevisionReset   = "reset"
	HomeLayoutRevisionRestore = "restore"
	HomeLayoutRevisionMigrate = "migrate"

	HomeLayoutLockNone = "none"
	HomeLayoutLockRows = "rows"
	HomeLayoutLockAll  = "all"

	// HomeLayoutMigrationActor is the actor of revisions the v1 conversion
	// writes.
	HomeLayoutMigrationActor = "system:migration"

	maxHomeLayoutActorLen = 200
)

var (
	// ErrHomeLayoutConflict reports a write whose base revision is not the
	// current revision.
	ErrHomeLayoutConflict = errors.New("home layout revision conflict")
	// ErrHomeLayoutLocked reports a Profile write that a lock refuses.
	ErrHomeLayoutLocked = errors.New("home layout is locked")
)

// HomeLayoutConflictError is the CONFLICT outcome: nothing was written, and
// CurrentRevision is the revision the caller must rebase onto.
type HomeLayoutConflictError struct {
	Scope           string
	ScopeID         string
	BaseRevision    int64
	CurrentRevision int64
}

func (e *HomeLayoutConflictError) Error() string {
	return fmt.Sprintf("home layout %s/%s: base revision %d is stale, current revision is %d", e.Scope, e.ScopeID, e.BaseRevision, e.CurrentRevision)
}

func (e *HomeLayoutConflictError) Unwrap() error { return ErrHomeLayoutConflict }

// HomeLayoutState is a layer's stored state. Document is nil when the layer
// has no document; Revision is its current revision (0 when it never had one).
type HomeLayoutState struct {
	Document *HomeLayoutDocument
	Revision int64
}

// HomeLayoutRevision is one retained history entry. Document is nil for a
// revision that left no document (a reset, or a restore of one).
type HomeLayoutRevision struct {
	Revision     int64
	BaseRevision int64
	Kind         string
	RestoredFrom int64
	Document     *HomeLayoutDocument
	Actor        string
	SavedAtMs    int64
}

// HomeLayoutLock limits what a Profile may change (ADR-0251 §3.7).
type HomeLayoutLock struct {
	Mode       string   `json:"mode"`
	LockedRows []string `json:"lockedRows,omitempty"`
	Actor      string   `json:"actor,omitempty"`
	AtMs       int64    `json:"atMs,omitempty"`
}

// HomeLayoutWrite is a save, reset or restore of one layer. BaseRevision is
// the revision the caller edited; IgnoreLocks is for Manager writes.
type HomeLayoutWrite struct {
	Scope        string
	ScopeID      string
	BaseRevision int64
	Actor        string
	IgnoreLocks  bool
}

func normalizeHomeLayoutScope(scope, scopeID string) (string, error) {
	switch scope {
	case HomeLayoutScopeServerTemplate:
		return "", nil
	case HomeLayoutScopeProfile:
		scopeID = strings.TrimSpace(scopeID)
		if scopeID == "" {
			return "", ValidationError("profile scope ID is required")
		}
		return scopeID, nil
	default:
		return "", ValidationError("invalid home layout scope: " + scope)
	}
}

func (w *HomeLayoutWrite) normalize() error {
	scopeID, err := normalizeHomeLayoutScope(w.Scope, w.ScopeID)
	if err != nil {
		return err
	}
	w.ScopeID = scopeID
	w.Actor = strings.TrimSpace(w.Actor)
	if w.Actor == "" || len(w.Actor) > maxHomeLayoutActorLen {
		return ValidationError("home layout actor is required")
	}
	if w.BaseRevision < 0 {
		return ValidationError("home layout base revision must not be negative")
	}
	return nil
}

// HomeLayout returns a layer's document and current revision.
func (s *Store) HomeLayout(ctx context.Context, scope, scopeID string) (HomeLayoutState, error) {
	scopeID, err := normalizeHomeLayoutScope(scope, scopeID)
	if err != nil {
		return HomeLayoutState{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return HomeLayoutState{}, err
	}
	return homeLayoutStateTx(ctx, s.catalogR, scope, scopeID)
}

func homeLayoutStateTx(ctx context.Context, db queryRower, scope, scopeID string) (HomeLayoutState, error) {
	current, err := homeLayoutCurrentRevision(ctx, db, scope, scopeID)
	if err != nil {
		return HomeLayoutState{}, err
	}
	var (
		raw, actor          string
		revision, updatedAt int64
		base                sql.NullInt64
	)
	err = db.QueryRowContext(ctx, `
		SELECT d.document_json, d.revision, d.actor, d.updated_at_ms, r.base_revision
		FROM home_layout_document d
		LEFT JOIN home_layout_revision r
		  ON r.scope = d.scope AND r.scope_id = d.scope_id AND r.revision = d.revision
		WHERE d.scope = ? AND d.scope_id = ?
	`, scope, scopeID).Scan(&raw, &revision, &actor, &updatedAt, &base)
	if errors.Is(err, sql.ErrNoRows) {
		return HomeLayoutState{Revision: current}, nil
	}
	if err != nil {
		return HomeLayoutState{}, err
	}
	doc, err := decodeHomeLayoutDocument(raw)
	if err != nil {
		return HomeLayoutState{}, fmt.Errorf("decode home layout %s/%s: %w", scope, scopeID, err)
	}
	doc.Revision, doc.BaseRevision, doc.Actor, doc.SavedAtMs = revision, base.Int64, actor, updatedAt
	return HomeLayoutState{Document: &doc, Revision: current}, nil
}

func homeLayoutCurrentRevision(ctx context.Context, db queryRower, scope, scopeID string) (int64, error) {
	var current int64
	err := db.QueryRowContext(ctx, `
		SELECT COALESCE(MAX(revision), 0) FROM home_layout_revision WHERE scope = ? AND scope_id = ?
	`, scope, scopeID).Scan(&current)
	return current, err
}

func decodeHomeLayoutDocument(raw string) (HomeLayoutDocument, error) {
	var doc HomeLayoutDocument
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return HomeLayoutDocument{}, err
	}
	return doc, nil
}

// encodeHomeLayoutDocument stores the content only: revision, base revision,
// actor and time live in columns.
func encodeHomeLayoutDocument(doc HomeLayoutDocument) (string, error) {
	doc.Revision, doc.BaseRevision, doc.Actor, doc.SavedAtMs = 0, 0, "", 0
	raw, err := json.Marshal(doc)
	return string(raw), err
}

// SaveHomeLayout validates doc and writes it as the layer's new revision.
func (s *Store) SaveHomeLayout(ctx context.Context, w HomeLayoutWrite, doc HomeLayoutDocument, now time.Time) (int64, error) {
	if err := w.normalize(); err != nil {
		return 0, err
	}
	if err := ValidateHomeLayoutDocument(&doc); err != nil {
		return 0, err
	}
	raw, err := encodeHomeLayoutDocument(doc)
	if err != nil {
		return 0, err
	}
	if len(raw) > MaxHomeLayoutDocumentBytes {
		return 0, ValidationError(fmt.Sprintf("home layout document exceeds %d bytes", MaxHomeLayoutDocumentBytes))
	}
	return s.writeHomeLayout(ctx, w, HomeLayoutRevisionSave, 0, &doc, now)
}

// ResetHomeLayout deletes the layer's document, recording the reset as a
// revision so it can be restored. A layer without a document is unchanged.
func (s *Store) ResetHomeLayout(ctx context.Context, w HomeLayoutWrite, now time.Time) (int64, error) {
	if err := w.normalize(); err != nil {
		return 0, err
	}
	return s.writeHomeLayout(ctx, w, HomeLayoutRevisionReset, 0, nil, now)
}

// RestoreHomeLayout writes a new revision with the content of an earlier
// one. Restoring a revision without a document deletes the document.
func (s *Store) RestoreHomeLayout(ctx context.Context, w HomeLayoutWrite, revision int64, now time.Time) (int64, error) {
	if err := w.normalize(); err != nil {
		return 0, err
	}
	if revision <= 0 {
		return 0, ValidationError("home layout revision is required")
	}
	return s.writeHomeLayout(ctx, w, HomeLayoutRevisionRestore, revision, nil, now)
}

func (s *Store) writeHomeLayout(ctx context.Context, w HomeLayoutWrite, kind string, restoreFrom int64, doc *HomeLayoutDocument, now time.Time) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return 0, err
	}
	tx, err := s.catalogW.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	state, err := homeLayoutStateTx(ctx, tx, w.Scope, w.ScopeID)
	if err != nil {
		return 0, err
	}
	if w.BaseRevision != state.Revision {
		return 0, &HomeLayoutConflictError{Scope: w.Scope, ScopeID: w.ScopeID, BaseRevision: w.BaseRevision, CurrentRevision: state.Revision}
	}
	if kind == HomeLayoutRevisionRestore {
		var raw sql.NullString
		err := tx.QueryRowContext(ctx, `
			SELECT document_json FROM home_layout_revision WHERE scope = ? AND scope_id = ? AND revision = ?
		`, w.Scope, w.ScopeID, restoreFrom).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ValidationError(fmt.Sprintf("home layout revision %d is not retained", restoreFrom))
		}
		if err != nil {
			return 0, err
		}
		if raw.Valid {
			restored, err := decodeHomeLayoutDocument(raw.String)
			if err != nil {
				return 0, err
			}
			doc = &restored
		}
	}
	if kind == HomeLayoutRevisionReset && state.Document == nil {
		return state.Revision, nil
	}
	if w.Scope == HomeLayoutScopeProfile && !w.IgnoreLocks {
		if err := checkHomeLayoutLockTx(ctx, tx, w.ScopeID, state.Document, doc); err != nil {
			return 0, err
		}
	}
	// A write with no document returns the layer to upstream, like a reset, and
	// always passes.
	if doc != nil {
		if err := checkHomeLayoutRowLimitTx(ctx, tx, w.Scope, state.Document, doc); err != nil {
			return 0, err
		}
	}
	revision, err := insertHomeLayoutRevisionTx(ctx, tx, w.Scope, w.ScopeID, state.Revision, kind, restoreFrom, doc, w.Actor, now)
	if err != nil {
		return 0, err
	}
	return revision, tx.Commit()
}

// insertHomeLayoutRevisionTx writes revision base+1, sets or deletes the
// document to match, and prunes revisions past the retention limit.
func insertHomeLayoutRevisionTx(ctx context.Context, tx *sql.Tx, scope, scopeID string, base int64, kind string, restoredFrom int64, doc *HomeLayoutDocument, actor string, now time.Time) (int64, error) {
	revision := base + 1
	at := now.UTC().UnixMilli()
	var raw sql.NullString
	if doc != nil {
		encoded, err := encodeHomeLayoutDocument(*doc)
		if err != nil {
			return 0, err
		}
		raw = sql.NullString{String: encoded, Valid: true}
	}
	var from sql.NullInt64
	if restoredFrom > 0 {
		from = sql.NullInt64{Int64: restoredFrom, Valid: true}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO home_layout_revision (scope, scope_id, revision, base_revision, kind, restored_from, document_json, actor, saved_at_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, scope, scopeID, revision, base, kind, from, raw, actor, at); err != nil {
		return 0, err
	}
	if raw.Valid {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO home_layout_document (scope, scope_id, revision, document_json, actor, updated_at_ms)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(scope, scope_id) DO UPDATE SET
				revision = excluded.revision,
				document_json = excluded.document_json,
				actor = excluded.actor,
				updated_at_ms = excluded.updated_at_ms
		`, scope, scopeID, revision, raw.String, actor, at); err != nil {
			return 0, err
		}
	} else if _, err := tx.ExecContext(ctx, `DELETE FROM home_layout_document WHERE scope = ? AND scope_id = ?`, scope, scopeID); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM home_layout_revision WHERE scope = ? AND scope_id = ? AND revision <= ?
	`, scope, scopeID, revision-HomeLayoutRetainedRevisions); err != nil {
		return 0, err
	}
	return revision, nil
}

// HomeLayoutHistory returns a layer's retained revisions, newest first.
func (s *Store) HomeLayoutHistory(ctx context.Context, scope, scopeID string) ([]HomeLayoutRevision, error) {
	scopeID, err := normalizeHomeLayoutScope(scope, scopeID)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.catalogR.QueryContext(ctx, `
		SELECT revision, base_revision, kind, restored_from, document_json, actor, saved_at_ms
		FROM home_layout_revision
		WHERE scope = ? AND scope_id = ?
		ORDER BY revision DESC
	`, scope, scopeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HomeLayoutRevision
	for rows.Next() {
		var (
			rev  HomeLayoutRevision
			from sql.NullInt64
			raw  sql.NullString
		)
		if err := rows.Scan(&rev.Revision, &rev.BaseRevision, &rev.Kind, &from, &raw, &rev.Actor, &rev.SavedAtMs); err != nil {
			return nil, err
		}
		rev.RestoredFrom = from.Int64
		if raw.Valid {
			doc, err := decodeHomeLayoutDocument(raw.String)
			if err != nil {
				return nil, err
			}
			doc.Revision, doc.BaseRevision, doc.Actor, doc.SavedAtMs = rev.Revision, rev.BaseRevision, rev.Actor, rev.SavedAtMs
			rev.Document = &doc
		}
		out = append(out, rev)
	}
	return out, rows.Err()
}

// SetHomeLayoutLock stores the lock record of the template or a Profile. A
// Profile record overrides the template's, so mode none on a Profile opts it
// out of a template lock.
func (s *Store) SetHomeLayoutLock(ctx context.Context, scope, scopeID string, lock HomeLayoutLock, now time.Time) error {
	scopeID, err := normalizeHomeLayoutScope(scope, scopeID)
	if err != nil {
		return err
	}
	if err := normalizeHomeLayoutLock(&lock); err != nil {
		return err
	}
	rowsJSON, err := json.Marshal(lock.LockedRows)
	if err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	_, err = s.catalogW.ExecContext(ctx, `
		INSERT INTO home_layout_lock (scope, scope_id, mode, locked_rows_json, actor, at_ms)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(scope, scope_id) DO UPDATE SET
			mode = excluded.mode,
			locked_rows_json = excluded.locked_rows_json,
			actor = excluded.actor,
			at_ms = excluded.at_ms
	`, scope, scopeID, lock.Mode, string(rowsJSON), lock.Actor, now.UTC().UnixMilli())
	return err
}

// ClearHomeLayoutLock deletes a lock record; a Profile then follows the
// template's lock again.
func (s *Store) ClearHomeLayoutLock(ctx context.Context, scope, scopeID string) error {
	scopeID, err := normalizeHomeLayoutScope(scope, scopeID)
	if err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return err
	}
	_, err = s.catalogW.ExecContext(ctx, `DELETE FROM home_layout_lock WHERE scope = ? AND scope_id = ?`, scope, scopeID)
	return err
}

func normalizeHomeLayoutLock(lock *HomeLayoutLock) error {
	lock.Actor = strings.TrimSpace(lock.Actor)
	if lock.Actor == "" || len(lock.Actor) > maxHomeLayoutActorLen {
		return ValidationError("home layout lock actor is required")
	}
	switch lock.Mode {
	case HomeLayoutLockNone, HomeLayoutLockAll:
		lock.LockedRows = nil
		return nil
	case HomeLayoutLockRows:
		rows, err := validateHomeLayoutKeyList("locked", lock.LockedRows)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return ValidationError("a rows lock needs at least one locked row")
		}
		return nil
	default:
		return ValidationError("invalid home layout lock mode: " + lock.Mode)
	}
}

// HomeLayoutLock returns the lock record stored for a scope.
func (s *Store) HomeLayoutLock(ctx context.Context, scope, scopeID string) (HomeLayoutLock, bool, error) {
	scopeID, err := normalizeHomeLayoutScope(scope, scopeID)
	if err != nil {
		return HomeLayoutLock{}, false, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return HomeLayoutLock{}, false, err
	}
	return homeLayoutLockTx(ctx, s.catalogR, scope, scopeID)
}

// EffectiveHomeLayoutLock returns the lock that applies to a Profile: its own
// record, else the template's, else none.
func (s *Store) EffectiveHomeLayoutLock(ctx context.Context, profileID string) (HomeLayoutLock, error) {
	profileID, err := normalizeHomeLayoutScope(HomeLayoutScopeProfile, profileID)
	if err != nil {
		return HomeLayoutLock{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return HomeLayoutLock{}, err
	}
	return effectiveHomeLayoutLockTx(ctx, s.catalogR, profileID)
}

func effectiveHomeLayoutLockTx(ctx context.Context, db queryRower, profileID string) (HomeLayoutLock, error) {
	lock, ok, err := homeLayoutLockTx(ctx, db, HomeLayoutScopeProfile, profileID)
	if err != nil || ok {
		return lock, err
	}
	lock, ok, err = homeLayoutLockTx(ctx, db, HomeLayoutScopeServerTemplate, "")
	if err != nil || ok {
		return lock, err
	}
	return HomeLayoutLock{Mode: HomeLayoutLockNone}, nil
}

func homeLayoutLockTx(ctx context.Context, db queryRower, scope, scopeID string) (HomeLayoutLock, bool, error) {
	var (
		lock     HomeLayoutLock
		rowsJSON string
	)
	err := db.QueryRowContext(ctx, `
		SELECT mode, locked_rows_json, actor, at_ms FROM home_layout_lock WHERE scope = ? AND scope_id = ?
	`, scope, scopeID).Scan(&lock.Mode, &rowsJSON, &lock.Actor, &lock.AtMs)
	if errors.Is(err, sql.ErrNoRows) {
		return HomeLayoutLock{}, false, nil
	}
	if err != nil {
		return HomeLayoutLock{}, false, err
	}
	if err := json.Unmarshal([]byte(rowsJSON), &lock.LockedRows); err != nil {
		return HomeLayoutLock{}, false, fmt.Errorf("decode home layout lock %s/%s: %w", scope, scopeID, err)
	}
	return lock, true, nil
}

// checkHomeLayoutLockTx refuses a Profile write the effective lock forbids
// (ADR-0251 §3.7). Under all, any change is refused. Under rows, each locked
// row must keep its presence and visibility and the locked rows their
// relative order, as resolved over the defaults and the template, unless the
// write returns them to the upstream state.
func checkHomeLayoutLockTx(ctx context.Context, tx *sql.Tx, profileID string, prev, next *HomeLayoutDocument) error {
	lock, err := effectiveHomeLayoutLockTx(ctx, tx, profileID)
	if err != nil {
		return err
	}
	switch lock.Mode {
	case HomeLayoutLockAll:
		return ErrHomeLayoutLocked
	case HomeLayoutLockRows:
	default:
		return nil
	}
	upstream, err := homeLayoutUpstreamTx(ctx, tx, HomeLayoutScopeProfile)
	if err != nil {
		return err
	}
	locked := homeLayoutKeySet(lock.LockedRows)
	upState := lockedHomeLayoutRows(upstream, locked)
	prevState := lockedHomeLayoutRows(ResolveHomeLayout(upstream, prev), locked)
	nextState := lockedHomeLayoutRows(ResolveHomeLayout(upstream, next), locked)
	if !slices.Equal(nextState, prevState) && !slices.Equal(nextState, upState) {
		return ErrHomeLayoutLocked
	}
	return nil
}

// checkHomeLayoutRowLimitTx refuses a write that grows the resolved layout
// past MaxHomeShelves rows, hidden rows included (ADR-0251 §3.2). Rows added
// upstream can put a layout over the limit without a write to it, so a write
// that does not add to the row count still passes.
func checkHomeLayoutRowLimitTx(ctx context.Context, tx *sql.Tx, scope string, prev, next *HomeLayoutDocument) error {
	upstream, err := homeLayoutUpstreamTx(ctx, tx, scope)
	if err != nil {
		return err
	}
	rows := len(ResolveHomeLayout(upstream, next).Rows)
	if rows > MaxHomeShelves && rows > len(ResolveHomeLayout(upstream, prev).Rows) {
		return ValidationError(fmt.Sprintf("at most %d rows are allowed on Home", MaxHomeShelves))
	}
	return nil
}

type lockedHomeLayoutRow struct {
	key    string
	hidden bool
}

// lockedHomeLayoutRows lists the locked rows present in resolved, in order,
// with their visibility. Equal lists mean equal presence, visibility and
// relative order.
func lockedHomeLayoutRows(resolved HomeLayoutResolved, locked map[string]bool) []lockedHomeLayoutRow {
	var out []lockedHomeLayoutRow
	for _, row := range resolved.Rows {
		if locked[row.Key] {
			out = append(out, lockedHomeLayoutRow{key: row.Key, hidden: row.Hidden})
		}
	}
	return out
}

// homeLayoutUpstreamTx resolves the layers above scope: the defaults for the
// template, and the defaults plus the template for a Profile. Smart
// Collections of Encrypted Libraries are outside the catalog and absent here.
func homeLayoutUpstreamTx(ctx context.Context, tx *sql.Tx, scope string) (HomeLayoutResolved, error) {
	smart, err := catalogHomeSmartCollectionsTx(ctx, tx, true)
	if err != nil {
		return HomeLayoutResolved{}, err
	}
	defaults := HomeLayoutDefaults(smart)
	if scope == HomeLayoutScopeServerTemplate {
		return defaults, nil
	}
	tmpl, err := homeLayoutStateTx(ctx, tx, HomeLayoutScopeServerTemplate, "")
	if err != nil {
		return HomeLayoutResolved{}, err
	}
	return ResolveHomeLayout(defaults, tmpl.Document), nil
}

// catalogHomeSmartCollectionsTx lists the catalog's Smart Collections in the
// order Home shows them by default: by Library, newest first. skipTrashed
// leaves out trashed Smart Collections (CORE-3122); catalog migration 0177
// runs before 0194 adds smart_collection.trashed_at_ms and passes false.
func catalogHomeSmartCollectionsTx(ctx context.Context, tx *sql.Tx, skipTrashed bool) ([]SmartCollection, error) {
	trashed := ""
	if skipTrashed {
		trashed = " AND sc.trashed_at_ms IS NULL"
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT sc.id, sc.library_id, sc.name
		FROM smart_collection sc
		JOIN library l ON l.id = sc.library_id
		WHERE l.trashed_at_ms IS NULL AND l.encrypted = 0`+trashed+`
		ORDER BY l.rowid, sc.created_at_ms DESC, sc.id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SmartCollection
	for rows.Next() {
		var col SmartCollection
		if err := rows.Scan(&col.ID, &col.LibraryID, &col.Name); err != nil {
			return nil, err
		}
		out = append(out, col)
	}
	return out, rows.Err()
}

// ProjectHomeLayoutLegacyPref applies a CORE-1972 Home preference (Section
// order and hidden IDs) to cfg: listed shelves first in listed order, then the
// rest in cfg's order.
func ProjectHomeLayoutLegacyPref(cfg HomeConfig, pref SectionOverrideData) HomeConfig {
	hidden := homeLayoutKeySet(pref.HiddenSectionIDs)
	byID := make(map[string]HomeShelf, len(cfg.Shelves))
	for _, sh := range cfg.Shelves {
		byID[sh.ID] = sh
	}
	ordered := make([]HomeShelf, 0, len(cfg.Shelves))
	seen := make(map[string]bool, len(cfg.Shelves))
	for _, id := range pref.SectionOrder {
		if sh, ok := byID[id]; ok && !seen[id] {
			sh.Hidden = hidden[id]
			ordered = append(ordered, sh)
			seen[id] = true
		}
	}
	for _, sh := range cfg.Shelves {
		if !seen[sh.ID] {
			sh.Hidden = hidden[sh.ID]
			ordered = append(ordered, sh)
		}
	}
	cfg.Shelves = ordered
	return cfg
}

// convertHomeLayoutsV1Tx runs inside catalog migration 0177. It writes a
// revision-1 document for the template's home_config, for each Profile's
// home_config, and for each Profile's CORE-1972 Home preference when that
// Profile has no home_config (ADR-0251 §3.9). Each resolves to the Home the
// v1 rules produced. Rows that do not decode are left to the v1 tables,
// which stay readable for one release.
func convertHomeLayoutsV1Tx(ctx context.Context, tx *sql.Tx, now time.Time) error {
	smart, err := catalogHomeSmartCollectionsTx(ctx, tx, false)
	if err != nil {
		return err
	}
	configs, err := homeConfigsV1Tx(ctx, tx)
	if err != nil {
		return err
	}
	prefs, err := homePrefsV1Tx(ctx, tx)
	if err != nil {
		return err
	}
	docs := convertHomeLayoutsV1(smart, configs, prefs)
	keys := slices.SortedFunc(maps.Keys(docs), func(a, b homeConfigKey) int {
		return cmp.Or(cmp.Compare(a.scope, b.scope), cmp.Compare(a.scopeID, b.scopeID))
	})
	for _, key := range keys {
		doc := docs[key]
		if _, err := insertHomeLayoutRevisionTx(ctx, tx, key.scope, key.scopeID, 0, HomeLayoutRevisionMigrate, 0, &doc, HomeLayoutMigrationActor, now); err != nil {
			return err
		}
	}
	return nil
}

// convertHomeLayoutsV1 converts v1 Home state into v2 documents keyed by
// (scope, scope ID). The template's document is a delta over the defaults; a
// Profile's is a delta over the defaults plus the template. A Profile's
// home_config wins over its CORE-1972 preference, and the preference, which
// v1 applied to the defaults whatever the template held, converts to the
// delta that reproduces that projection under the template.
func convertHomeLayoutsV1(smart []SmartCollection, configs map[homeConfigKey]HomeConfig, prefs map[string]SectionOverrideData) map[homeConfigKey]HomeLayoutDocument {
	defaults := HomeLayoutDefaults(smart)
	docs := map[homeConfigKey]HomeLayoutDocument{}
	upstream := defaults
	templateKey := homeConfigKey{HomeConfigScopeServerTemplate, ""}
	if tmpl, ok := configs[templateKey]; ok {
		doc := ConvertHomeConfigToLayout(defaults, tmpl)
		docs[templateKey] = doc
		upstream = ResolveHomeLayout(defaults, &doc)
	}
	for key, cfg := range configs {
		if key.scope == HomeConfigScopeProfile && key.scopeID != "" {
			docs[key] = ConvertHomeConfigToLayout(upstream, cfg)
		}
	}
	base := homeConfigWithSmart(smart)
	for profileID, pref := range prefs {
		key := homeConfigKey{HomeConfigScopeProfile, profileID}
		if _, ok := configs[key]; !ok {
			docs[key] = ConvertHomeConfigToLayout(upstream, ProjectHomeLayoutLegacyPref(base, pref))
		}
	}
	return docs
}

type homeConfigKey struct{ scope, scopeID string }

func homeConfigsV1Tx(ctx context.Context, tx *sql.Tx) (map[homeConfigKey]HomeConfig, error) {
	rows, err := tx.QueryContext(ctx, `SELECT scope, scope_id, data_json FROM home_config`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[homeConfigKey]HomeConfig{}
	for rows.Next() {
		var key homeConfigKey
		var raw string
		if err := rows.Scan(&key.scope, &key.scopeID, &raw); err != nil {
			return nil, err
		}
		var cfg HomeConfig
		if json.Unmarshal([]byte(raw), &cfg) != nil {
			continue
		}
		out[key] = cfg
	}
	return out, rows.Err()
}

func homePrefsV1Tx(ctx context.Context, tx *sql.Tx) (map[string]SectionOverrideData, error) {
	rows, err := tx.QueryContext(ctx, `SELECT scope_id, data FROM nav_override WHERE scope = 'profile' AND scope_id != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]SectionOverrideData{}
	for rows.Next() {
		var profileID, raw string
		if err := rows.Scan(&profileID, &raw); err != nil {
			return nil, err
		}
		var data NavOverrideData
		if json.Unmarshal([]byte(raw), &data) != nil {
			continue
		}
		pref := data.LayoutSectionOverrides[homeLayoutV1LayoutID]
		if len(pref.SectionOrder) > 0 || len(pref.HiddenSectionIDs) > 0 {
			out[profileID] = pref
		}
	}
	return out, rows.Err()
}

// homeLayoutV1LayoutID is manifest.HomeLayoutID, the Layout the CORE-1972
// preference is stored under.
const homeLayoutV1LayoutID = "layout-home"
