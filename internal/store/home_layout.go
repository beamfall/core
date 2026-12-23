package store

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"
)

// Home layout v2 (ADR-0251 §3.2, CORE-4190): one document per (scope, scope
// ID) storing the delta a layer makes over the resolved layer above it.

const (
	HomeLayoutScopeServerTemplate = "server_template"
	HomeLayoutScopeProfile        = "profile"

	HomeLayoutDocumentVersion = 2
	// HomeLayoutRetainedRevisions is how many revisions each (scope, scope
	// ID) keeps.
	HomeLayoutRetainedRevisions = 20
	// MaxHomeLayoutDocumentBytes bounds a saved document's JSON.
	MaxHomeLayoutDocumentBytes = 32 << 10
	// MaxHomeLayoutTitleLen bounds each locale's title, in characters.
	MaxHomeLayoutTitleLen = 120

	maxHomeLayoutKeys   = 256
	maxHomeLayoutKeyLen = 128
	maxHomeLayoutLocale = 35
)

// HomeLayoutCoreKeys are the row keys of core rows: the manifest Section IDs
// of the default rows plus the Home editor's favorites and random rows
// (ADR-0251 §3.3).
var HomeLayoutCoreKeys = []string{"continue", "next-up", "continue-listening", "watchlist", "recent", "your-most-played", "favorites", "random"}

// HomeLayoutDocument is one layer's delta. The revision fields come from the
// row's columns, not from document_json.
type HomeLayoutDocument struct {
	Version      int    `json:"version"`
	Revision     int64  `json:"revision,omitempty"`
	BaseRevision int64  `json:"baseRevision,omitempty"`
	Actor        string `json:"actor,omitempty"`
	SavedAtMs    int64  `json:"savedAtMs,omitempty"`
	// Hero replaces the upstream hero when set.
	Hero *HomeHeroConfig `json:"hero,omitempty"`
	// Order lists the keys whose position this layer sets. Other rows keep
	// their upstream position by anchored insertion (ADR-0251 §3.5).
	Order []string `json:"order,omitempty"`
	// Rows holds per-row overrides keyed by row key.
	Rows map[string]HomeLayoutRowOverride `json:"rows,omitempty"`
	// Added holds rows this layer created.
	Added []HomeLayoutAddedRow `json:"added,omitempty"`
	// Removed drops upstream rows from this layer and below.
	Removed []string `json:"removed,omitempty"`
}

// HomeLayoutRowOverride changes one row. A nil field keeps the upstream value.
type HomeLayoutRowOverride struct {
	Hidden *bool `json:"hidden,omitempty"`
	// Title is a locale map; it replaces the upstream title as a whole.
	Title  map[string]string `json:"title,omitempty"`
	Params *HomeLayoutParams `json:"params,omitempty"`
}

// HomeLayoutAddedRow is a row a layer created from the row catalog.
type HomeLayoutAddedRow struct {
	Key string `json:"key"`
	// CatalogKind is the row's source type (a Home editor source type).
	CatalogKind string            `json:"catalogKind"`
	Params      HomeLayoutParams  `json:"params"`
	Title       map[string]string `json:"title,omitempty"`
}

// HomeLayoutParams are a row's typed parameters. In an override, each set
// display field replaces the upstream one, and any set source field replaces
// the upstream source fields as a group.
type HomeLayoutParams struct {
	Style         string `json:"style,omitempty"`
	ArtworkSlot   string `json:"artworkSlot,omitempty"`
	Limit         int    `json:"limit,omitempty"`
	HideWhenEmpty *bool  `json:"hideWhenEmpty,omitempty"`
	HomeLayoutSourceParams
}

// HomeLayoutSourceParams are the source fields of a row: HomeShelfSource
// without its type, which is the row's catalog kind.
type HomeLayoutSourceParams struct {
	BuiltinKind      string          `json:"builtinKind,omitempty"`
	LibraryIDs       []LibraryID     `json:"libraryIDs,omitempty"`
	Rules            *SmartRuleGroup `json:"rules,omitempty"`
	Sort             *HomeShelfSort  `json:"sort,omitempty"`
	RollUpContainers *bool           `json:"rollUpContainers,omitempty"`
	PlaylistID       string          `json:"playlistID,omitempty"`
	CollectionID     string          `json:"collectionID,omitempty"`
	SavedFilterID    string          `json:"savedFilterID,omitempty"`
	EntityKind       string          `json:"entityKind,omitempty"`
	EntityID         string          `json:"entityID,omitempty"`
	EntityName       string          `json:"entityName,omitempty"`
}

func (p HomeLayoutSourceParams) hasSource() bool {
	return !reflect.DeepEqual(p.normalized(), HomeLayoutSourceParams{})
}

func (p HomeLayoutSourceParams) normalized() HomeLayoutSourceParams {
	if len(p.LibraryIDs) == 0 {
		p.LibraryIDs = nil
	}
	return p
}

// HomeLayoutRow is one resolved row.
type HomeLayoutRow struct {
	Key         string
	CatalogKind string
	Title       map[string]string
	Hidden      bool
	Params      HomeLayoutParams
}

// HomeLayoutResolved is the outcome of applying layers in order.
type HomeLayoutResolved struct {
	Hero HomeHeroConfig
	Rows []HomeLayoutRow
}

// HomeLayoutDefaults is the defaults layer before any document (ADR-0251
// §3.1 step 1): the core rows in built-in order, then one row per Smart
// Collection in the order given. Suggested plugin rows join here once plugins
// declare them (CORE-4191).
func HomeLayoutDefaults(smart []SmartCollection) HomeLayoutResolved {
	return homeLayoutFromConfig(homeConfigWithSmart(smart))
}

func homeConfigWithSmart(smart []SmartCollection) HomeConfig {
	cfg := DefaultHomeConfig()
	for _, col := range smart {
		cfg.Shelves = append(cfg.Shelves, HomeShelf{
			ID:            "smart-" + string(col.ID),
			Title:         col.Name,
			HideWhenEmpty: true,
			Display:       HomeShelfDisplay{Style: "shelf", ArtworkSlot: "auto", Limit: 20},
			Source: HomeShelfSource{
				Type:         "collection",
				CollectionID: string(col.ID),
				LibraryIDs:   []LibraryID{col.LibraryID},
			},
		})
	}
	return cfg
}

func homeLayoutFromConfig(cfg HomeConfig) HomeLayoutResolved {
	out := HomeLayoutResolved{Hero: normalizedHomeHero(cfg.Hero), Rows: make([]HomeLayoutRow, 0, len(cfg.Shelves))}
	for _, sh := range cfg.Shelves {
		out.Rows = append(out.Rows, homeLayoutRowFromShelf(sh))
	}
	return out
}

// HomeLayoutKeyForShelf maps a Home editor (v1) shelf ID to its v2 row key:
// core IDs keep their key, "smart-<id>" becomes "smart.<id>", and any other ID
// becomes a stable custom key, so a template shelf and its Profile copy share
// one key.
func HomeLayoutKeyForShelf(id string) string {
	if slices.Contains(HomeLayoutCoreKeys, id) {
		return id
	}
	if rest, ok := strings.CutPrefix(id, "smart-"); ok && rest != "" {
		return "smart." + rest
	}
	return homeLayoutDerivedCustomKey(id)
}

var homeLayoutKeyEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

func homeLayoutDerivedCustomKey(seed string) string {
	sum := sha256.Sum256([]byte("home-layout-v1:" + seed))
	return "custom." + strings.ToLower(homeLayoutKeyEncoding.EncodeToString(sum[:10]))
}

// NewHomeLayoutCustomKey returns a fresh key for a row a user or Manager adds.
func NewHomeLayoutCustomKey() (string, error) {
	var b [10]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "custom." + strings.ToLower(homeLayoutKeyEncoding.EncodeToString(b[:])), nil
}

func homeLayoutRowFromShelf(sh HomeShelf) HomeLayoutRow {
	hideWhenEmpty := sh.HideWhenEmpty
	src := sh.Source
	return HomeLayoutRow{
		Key:         HomeLayoutKeyForShelf(sh.ID),
		CatalogKind: src.Type,
		Title:       map[string]string{"en": sh.Title},
		Hidden:      sh.Hidden,
		Params: HomeLayoutParams{
			Style:         sh.Display.Style,
			ArtworkSlot:   sh.Display.ArtworkSlot,
			Limit:         sh.Display.Limit,
			HideWhenEmpty: &hideWhenEmpty,
			HomeLayoutSourceParams: HomeLayoutSourceParams{
				BuiltinKind:      src.BuiltinKind,
				LibraryIDs:       src.LibraryIDs,
				Rules:            src.Rules,
				Sort:             src.Sort,
				RollUpContainers: src.RollUpContainers,
				PlaylistID:       src.PlaylistID,
				CollectionID:     src.CollectionID,
				SavedFilterID:    src.SavedFilterID,
				EntityKind:       src.EntityKind,
				EntityID:         src.EntityID,
				EntityName:       src.EntityName,
			},
		}.normalized(),
	}
}

func (p HomeLayoutParams) normalized() HomeLayoutParams {
	p.HomeLayoutSourceParams = p.HomeLayoutSourceParams.normalized()
	return p
}

func normalizedHomeHero(h HomeHeroConfig) HomeHeroConfig {
	if h.Mode == "" {
		h.Mode = "auto"
	}
	if h.Mode != "shelf" {
		h.Source = nil
	}
	return h
}

// ResolveHomeLayout applies documents in order (template, then Profile) over
// base. A nil document is an absent layer. The access filter and Home Focus
// overlay belong to the manifest resolver (ADR-0251 §3.1 steps 4 and 5,
// CORE-4192). The resolved row limit is checked when a layout is written.
func ResolveHomeLayout(base HomeLayoutResolved, docs ...*HomeLayoutDocument) HomeLayoutResolved {
	out := cloneHomeLayoutResolved(base)
	for _, doc := range docs {
		out = applyHomeLayoutDocument(out, doc)
	}
	return out
}

func cloneHomeLayoutResolved(in HomeLayoutResolved) HomeLayoutResolved {
	return HomeLayoutResolved{Hero: in.Hero, Rows: slices.Clone(in.Rows)}
}

func applyHomeLayoutDocument(up HomeLayoutResolved, doc *HomeLayoutDocument) HomeLayoutResolved {
	if doc == nil {
		return up
	}
	removed := homeLayoutKeySet(doc.Removed)
	rows := make([]HomeLayoutRow, 0, len(up.Rows)+len(doc.Added))
	index := make(map[string]int, cap(rows))
	for _, row := range up.Rows {
		if !removed[row.Key] {
			index[row.Key] = len(rows)
			rows = append(rows, row)
		}
	}
	for _, added := range doc.Added {
		if removed[added.Key] {
			continue
		}
		row := HomeLayoutRow{Key: added.Key, CatalogKind: added.CatalogKind, Title: added.Title, Params: added.Params.normalized()}
		// An added row whose key exists upstream replaces that row in place.
		if i, ok := index[added.Key]; ok {
			rows[i] = row
			continue
		}
		index[added.Key] = len(rows)
		rows = append(rows, row)
	}
	for i := range rows {
		if override, ok := doc.Rows[rows[i].Key]; ok {
			rows[i] = applyHomeLayoutOverride(rows[i], override)
		}
	}
	out := HomeLayoutResolved{Hero: up.Hero, Rows: anchorHomeLayoutOrder(rows, doc.Order)}
	if doc.Hero != nil {
		out.Hero = normalizedHomeHero(*doc.Hero)
	}
	return out
}

func applyHomeLayoutOverride(row HomeLayoutRow, o HomeLayoutRowOverride) HomeLayoutRow {
	if o.Hidden != nil {
		row.Hidden = *o.Hidden
	}
	if len(o.Title) > 0 {
		row.Title = o.Title
	}
	if p := o.Params; p != nil {
		if p.Style != "" {
			row.Params.Style = p.Style
		}
		if p.ArtworkSlot != "" {
			row.Params.ArtworkSlot = p.ArtworkSlot
		}
		if p.Limit != 0 {
			row.Params.Limit = p.Limit
		}
		if p.HideWhenEmpty != nil {
			v := *p.HideWhenEmpty
			row.Params.HideWhenEmpty = &v
		}
		if p.hasSource() {
			row.Params.HomeLayoutSourceParams = p.HomeLayoutSourceParams.normalized()
		}
	}
	return row
}

// anchorHomeLayoutOrder puts the rows order names in that order and places
// every other row directly after the nearest preceding row (in rows' order)
// that order names, or first if there is none (ADR-0251 §3.5).
func anchorHomeLayoutOrder(rows []HomeLayoutRow, order []string) []HomeLayoutRow {
	if len(order) == 0 {
		return rows
	}
	byKey := make(map[string]HomeLayoutRow, len(rows))
	for _, row := range rows {
		byKey[row.Key] = row
	}
	placed := make(map[string]bool, len(order))
	sequence := make([]string, 0, len(order))
	for _, key := range order {
		if _, ok := byKey[key]; ok && !placed[key] {
			placed[key] = true
			sequence = append(sequence, key)
		}
	}
	var lead []HomeLayoutRow
	after := map[string][]HomeLayoutRow{}
	anchor := ""
	for _, row := range rows {
		switch {
		case placed[row.Key]:
			anchor = row.Key
		case anchor == "":
			lead = append(lead, row)
		default:
			after[anchor] = append(after[anchor], row)
		}
	}
	out := make([]HomeLayoutRow, 0, len(rows))
	out = append(out, lead...)
	for _, key := range sequence {
		out = append(out, byKey[key])
		out = append(out, after[key]...)
	}
	return out
}

// ConvertHomeConfigToLayout returns the delta over upstream that resolves to
// cfg's Home (ADR-0251 §3.9). It sets the full order, overrides only what
// differs, adds the rows upstream lacks, and removes the upstream rows cfg
// omits. A row whose source type differs from its upstream row is removed
// and re-added under a derived custom key, since an override cannot change a
// row's catalog kind.
func ConvertHomeConfigToLayout(upstream HomeLayoutResolved, cfg HomeConfig) HomeLayoutDocument {
	target := homeLayoutFromConfig(cfg)
	up := make(map[string]HomeLayoutRow, len(upstream.Rows))
	for _, row := range upstream.Rows {
		up[row.Key] = row
	}
	doc := HomeLayoutDocument{Version: HomeLayoutDocumentVersion, Rows: map[string]HomeLayoutRowOverride{}}
	if !reflect.DeepEqual(target.Hero, upstream.Hero) {
		hero := target.Hero
		doc.Hero = &hero
	}
	kept := map[string]bool{}
	for _, row := range target.Rows {
		if kept[row.Key] || slices.Contains(doc.Order, row.Key) {
			continue
		}
		u, ok := up[row.Key]
		if ok && u.CatalogKind == row.CatalogKind {
			kept[row.Key] = true
			doc.Order = append(doc.Order, row.Key)
			if o, changed := diffHomeLayoutRow(u, row); changed {
				doc.Rows[row.Key] = o
			}
			continue
		}
		// A row whose source kind changed keeps its key: the added row
		// replaces the upstream row in place when the layers resolve.
		if ok {
			kept[row.Key] = true
		}
		doc.Order = append(doc.Order, row.Key)
		doc.Added = append(doc.Added, HomeLayoutAddedRow{Key: row.Key, CatalogKind: row.CatalogKind, Params: row.Params, Title: row.Title})
		if row.Hidden {
			hidden := true
			doc.Rows[row.Key] = HomeLayoutRowOverride{Hidden: &hidden}
		}
	}
	for _, row := range upstream.Rows {
		if !kept[row.Key] {
			doc.Removed = append(doc.Removed, row.Key)
		}
	}
	if len(doc.Rows) == 0 {
		doc.Rows = nil
	}
	return doc
}

func diffHomeLayoutRow(up, want HomeLayoutRow) (HomeLayoutRowOverride, bool) {
	var o HomeLayoutRowOverride
	changed := false
	if up.Hidden != want.Hidden {
		hidden := want.Hidden
		o.Hidden = &hidden
		changed = true
	}
	if !maps.Equal(up.Title, want.Title) {
		o.Title = want.Title
		changed = true
	}
	var p HomeLayoutParams
	paramsChanged := false
	if up.Params.Style != want.Params.Style {
		p.Style, paramsChanged = want.Params.Style, true
	}
	if up.Params.ArtworkSlot != want.Params.ArtworkSlot {
		p.ArtworkSlot, paramsChanged = want.Params.ArtworkSlot, true
	}
	if up.Params.Limit != want.Params.Limit {
		p.Limit, paramsChanged = want.Params.Limit, true
	}
	if !reflect.DeepEqual(up.Params.HideWhenEmpty, want.Params.HideWhenEmpty) {
		p.HideWhenEmpty, paramsChanged = want.Params.HideWhenEmpty, true
	}
	if !reflect.DeepEqual(up.Params.HomeLayoutSourceParams.normalized(), want.Params.HomeLayoutSourceParams.normalized()) {
		p.HomeLayoutSourceParams, paramsChanged = want.Params.HomeLayoutSourceParams, true
	}
	if paramsChanged {
		o.Params = &p
		changed = true
	}
	return o, changed
}

// ValidateHomeLayoutDocument validates and normalizes a document's content in
// place. The resolved row limit needs the upstream layers, so the store checks
// it in the write transaction.
func ValidateHomeLayoutDocument(doc *HomeLayoutDocument) error {
	if doc == nil {
		return ValidationError("home layout document is required")
	}
	if doc.Version == 0 {
		doc.Version = HomeLayoutDocumentVersion
	}
	if doc.Version != HomeLayoutDocumentVersion {
		return ValidationError(fmt.Sprintf("unsupported home layout version %d", doc.Version))
	}
	if doc.Hero != nil {
		cfg := HomeConfig{Version: HomeConfigCurrentVersion, Hero: *doc.Hero}
		if err := ValidateAndNormalizeHomeConfig(&cfg); err != nil {
			return err
		}
		doc.Hero = &cfg.Hero
	}
	removed, err := validateHomeLayoutKeyList("removed", doc.Removed)
	if err != nil {
		return err
	}
	order, err := validateHomeLayoutKeyList("order", doc.Order)
	if err != nil {
		return err
	}
	for key := range order {
		if removed[key] {
			return ValidationError("home layout row is both ordered and removed: " + key)
		}
	}
	if len(doc.Rows) > maxHomeLayoutKeys {
		return ValidationError(fmt.Sprintf("at most %d home layout row overrides are allowed", maxHomeLayoutKeys))
	}
	for key, o := range doc.Rows {
		if err := validateHomeLayoutKey(key); err != nil {
			return err
		}
		if err := validateHomeLayoutTitle(o.Title); err != nil {
			return err
		}
		if o.Params != nil {
			if err := validateHomeLayoutParams(o.Params, ""); err != nil {
				return ValidationError("row " + key + ": " + err.Error())
			}
		}
		doc.Rows[key] = o
	}
	if len(doc.Added) > MaxHomeShelves {
		return ValidationError(fmt.Sprintf("at most %d added home layout rows are allowed", MaxHomeShelves))
	}
	added := make(map[string]bool, len(doc.Added))
	for i := range doc.Added {
		row := &doc.Added[i]
		if err := validateHomeLayoutKey(row.Key); err != nil {
			return err
		}
		if strings.HasPrefix(row.Key, "plugin.") {
			return ValidationError("plugin rows cannot be added as custom rows: " + row.Key)
		}
		if added[row.Key] {
			return ValidationError("duplicate added home layout row: " + row.Key)
		}
		if removed[row.Key] {
			return ValidationError("home layout row is both added and removed: " + row.Key)
		}
		added[row.Key] = true
		if !slices.Contains(homeSourceTypes, row.CatalogKind) {
			return ValidationError("invalid catalog kind: " + row.CatalogKind)
		}
		if err := validateHomeLayoutTitle(row.Title); err != nil {
			return err
		}
		if err := validateHomeLayoutParams(&row.Params, row.CatalogKind); err != nil {
			return ValidationError("row " + row.Key + ": " + err.Error())
		}
	}
	return nil
}

func validateHomeLayoutKeyList(name string, keys []string) (map[string]bool, error) {
	if len(keys) > maxHomeLayoutKeys {
		return nil, ValidationError(fmt.Sprintf("at most %d home layout %s keys are allowed", maxHomeLayoutKeys, name))
	}
	set := make(map[string]bool, len(keys))
	for _, key := range keys {
		if err := validateHomeLayoutKey(key); err != nil {
			return nil, err
		}
		if set[key] {
			return nil, ValidationError(fmt.Sprintf("duplicate home layout %s key: %s", name, key))
		}
		set[key] = true
	}
	return set, nil
}

// validateHomeLayoutKey accepts the row key forms of ADR-0251 §3.3.
func validateHomeLayoutKey(key string) error {
	invalid := ValidationError("invalid home layout row key: " + key)
	if key == "" || len(key) > maxHomeLayoutKeyLen || strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return invalid
	}
	if slices.Contains(HomeLayoutCoreKeys, key) {
		return nil
	}
	kind, rest, ok := strings.Cut(key, ".")
	if !ok || rest == "" {
		return invalid
	}
	switch kind {
	case "smart", "custom":
		return nil
	case "library":
		if id, ok := strings.CutSuffix(rest, ".recent"); ok && id != "" {
			return nil
		}
	case "plugin":
		if pluginID, rowID, ok := strings.Cut(rest, "."); ok && pluginID != "" && rowID != "" {
			return nil
		}
	}
	return invalid
}

func validateHomeLayoutTitle(title map[string]string) error {
	for locale, text := range title {
		if locale == "" || len(locale) > maxHomeLayoutLocale {
			return ValidationError("invalid home layout title locale: " + locale)
		}
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			return ValidationError("home layout title is empty for locale " + locale)
		}
		if utf8.RuneCountInString(trimmed) > MaxHomeLayoutTitleLen {
			return ValidationError(fmt.Sprintf("home layout title exceeds %d characters", MaxHomeLayoutTitleLen))
		}
		title[locale] = trimmed
	}
	return nil
}

// validateHomeLayoutParams checks params against the Home editor value lists.
// With a catalog kind (an added row) the source must be complete for that
// kind; without one (an override) only the fields present are checked.
func validateHomeLayoutParams(p *HomeLayoutParams, catalogKind string) error {
	if p.Style != "" && !slices.Contains(homeShelfStyles, p.Style) {
		return ValidationError("invalid display style: " + p.Style)
	}
	if p.ArtworkSlot != "" && !slices.Contains(homeArtworkSlots, p.ArtworkSlot) {
		return ValidationError("invalid artwork slot: " + p.ArtworkSlot)
	}
	if p.Limit != 0 && (p.Limit < MinHomeShelfLimit || p.Limit > MaxHomeShelfLimit) {
		return ValidationError(fmt.Sprintf("shelf limit must be between %d and %d", MinHomeShelfLimit, MaxHomeShelfLimit))
	}
	if catalogKind == "" && !p.hasSource() {
		return nil
	}
	sp := p.HomeLayoutSourceParams
	src := HomeShelfSource{
		Type: catalogKind, BuiltinKind: sp.BuiltinKind, LibraryIDs: sp.LibraryIDs, Rules: sp.Rules, Sort: sp.Sort,
		RollUpContainers: sp.RollUpContainers, PlaylistID: sp.PlaylistID, CollectionID: sp.CollectionID,
		SavedFilterID: sp.SavedFilterID, EntityKind: sp.EntityKind, EntityID: sp.EntityID, EntityName: sp.EntityName,
	}
	if catalogKind == "" {
		// An override's source keeps the upstream row's kind, which the
		// document does not know; check the kind-independent fields.
		src.Type = "rules"
		if src.Rules == nil {
			src.Rules = &SmartRuleGroup{Match: "all"}
		}
	}
	if err := validateAndNormalizeHomeSource(&src); err != nil {
		return err
	}
	if catalogKind == "" {
		src.Rules = sp.Rules
	}
	p.HomeLayoutSourceParams = HomeLayoutSourceParams{
		BuiltinKind: src.BuiltinKind, LibraryIDs: src.LibraryIDs, Rules: src.Rules, Sort: src.Sort,
		RollUpContainers: src.RollUpContainers, PlaylistID: src.PlaylistID, CollectionID: src.CollectionID,
		SavedFilterID: src.SavedFilterID, EntityKind: src.EntityKind, EntityID: src.EntityID, EntityName: src.EntityName,
	}.normalized()
	return nil
}

func homeLayoutKeySet(keys []string) map[string]bool {
	set := make(map[string]bool, len(keys))
	for _, key := range keys {
		set[key] = true
	}
	return set
}
