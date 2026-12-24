package main

import (
	"context"
	"log/slog"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/app"
	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/store"
	filmtv "github.com/beamfall/plugin-filmtv"
	sdk "github.com/beamfall/plugin-sdk"
	"github.com/beamfall/plugin-sdk/scrobble"
)

// filmtvHydrationMapper groups a local file into the Film & TV plugin's
// container Entities from the path alone, so files with no provider match still
// land in containers. Every file is marked complete, so a rescan does not map it
// again. MapSidecar reads the file's own sidecar, whose values
// land at the locked local tier; container sidecars are not imported.
//
// The two container kinds are read from the plugin's bundle: groupKind is the
// kind that declares filmtv.SeasonOfRelation and parentKind is that relation's
// target. Core never names them (invariant 1).
type filmtvHydrationMapper struct {
	groupKind  string
	parentKind string
}

func newFilmTVHydrationMapper() filmtvHydrationMapper {
	for _, kind := range filmtv.Bundle().EntityKinds {
		for _, relation := range kind.Relations {
			if relation.Name == filmtv.SeasonOfRelation {
				return filmtvHydrationMapper{groupKind: kind.Name, parentKind: relation.ToKind}
			}
		}
	}
	return filmtvHydrationMapper{}
}

// filmtvFolderFileOwner tells which items the fixed names beside them, such as
// tvshow.nfo and poster.jpg, describe. An item the bundle declares as indexed is
// one numbered part of a series, and those files describe the series (CORE-5042).
func filmtvFolderFileOwner() func(fields map[string]string) bool {
	target := filmtv.Bundle().ScrobbleTarget
	return func(fields map[string]string) bool {
		return !slices.ContainsFunc(target.Mappings, func(m sdk.ScrobbleTargetMapping) bool {
			return m.Hint == scrobble.TargetIndexed && m.Value == fields[target.MediaField]
		})
	}
}

func (filmtvHydrationMapper) MarkerField() string { return filmtv.HydratedField }

func (filmtvHydrationMapper) ExternalIDSchemes() []string { return nil }

// HydratedMediaFields is empty: the plan carries Entities, relations and the
// completion flag but no Media field, so older scan-tier Media values are the
// filename parser's to reconcile (CORE-2554).
func (filmtvHydrationMapper) HydratedMediaFields() []string { return []string{} }

// EntityScopes scopes a group Entity by its parent: two parents can each hold
// a group with the same title.
func (m filmtvHydrationMapper) EntityScopes() []app.HydrationEntityScope {
	if m.groupKind == "" {
		return nil
	}
	return []app.HydrationEntityScope{{Kind: m.groupKind, Relation: filmtv.SeasonOfRelation}}
}

// TitleFoldKinds lets a rehydrated file merge the containers an older scan
// split by file-name spelling into the ones parentTitle now names
// (CORE-2459).
func (m filmtvHydrationMapper) TitleFoldKinds() []string {
	if m.groupKind == "" {
		return nil
	}
	return []string{m.groupKind, m.parentKind}
}

// SidecarSignatureField and SidecarSignature let a rescan re-read a file's
// sidecar when one appears, changes or goes away.
func (filmtvHydrationMapper) SidecarSignatureField() string { return filmtv.NFOSignatureField }

func (filmtvHydrationMapper) SidecarSignature(path string) (string, error) {
	return filmtv.NFOSignature(path)
}

func (m filmtvHydrationMapper) MapHydration(_ map[string]string, path string) app.HydrationPlan {
	plan := app.HydrationPlan{MarkComplete: true}
	local := filmtv.LocalHydration(path)
	// LocalHydration leaves the titles empty for files it does not group.
	if m.groupKind == "" || local.SeriesTitle == "" || local.SeasonTitle == "" {
		return plan
	}
	parent := parentTitle(path, local.SeriesTitle)
	group := app.HydrationEntity{
		Kind:  m.groupKind,
		Title: local.SeasonTitle,
		Scope: parent,
		Fields: []store.EntityField{
			{Name: "number", Type: store.EntityFieldNumber, Number: float64(local.SeasonNumber)},
		},
	}
	if local.SeasonNumber == 0 {
		group.Fields = append(group.Fields, store.EntityField{Name: "specials", Type: store.EntityFieldFlag, Flag: true})
	}
	mediaOrder := local.EpisodeIndex
	groupOrder := local.SeasonNumber
	plan.Relations = append(plan.Relations,
		app.HydrationRelation{
			From:        group,
			Name:        filmtv.SeasonEpisodeRelation,
			Cardinality: "one",
			SortOrder:   &mediaOrder,
		},
		app.HydrationRelation{
			From:             group,
			Name:             filmtv.SeasonOfRelation,
			RequiresRelation: filmtv.SeasonEpisodeRelation,
			ToEntity:         &app.HydrationEntity{Kind: m.parentKind, Title: parent},
			SortOrder:        &groupOrder,
		},
	)
	return plan
}

// MapSidecar parses the file's own sidecar: nil when it has none, Unreadable
// when it cannot be read now. Its relations target the Media, and the
// relations the format owns are stated even when the sidecar lists none of
// them, so a credit removed from it is removed from the Media. A readable
// sidecar with no values (a URL-only NFO) is a signed, empty parse, so it
// replaces what an earlier sidecar wrote.
func (filmtvHydrationMapper) MapSidecar(path string) *app.HydrationLocal {
	sidecar := filmtv.LocalNFOHydration(path)
	if sidecar.Unreadable {
		return &app.HydrationLocal{Unreadable: true}
	}
	if sidecar.Signature == "" {
		return nil
	}
	local := &app.HydrationLocal{
		Title:     sidecar.Title,
		SortTitle: sidecar.SortTitle,
		Summary:   sidecar.Summary,
		Year:      sidecar.Year,
		Signature: sidecar.Signature,
	}
	for _, field := range sidecar.MediaFields {
		local.MediaFields = append(local.MediaFields, store.MediaField{
			Name: field.Name, Type: store.EntityFieldType(field.Type), Text: field.Text, Number: field.Number, Date: field.Date,
		})
	}
	for _, relation := range sidecar.Relations {
		local.Relations = append(local.Relations, app.HydrationRelation{
			From:        app.HydrationEntity{Kind: relation.FromKind, Title: relation.FromTitle},
			Name:        relation.Name,
			Attributes:  relation.Attributes,
			Cardinality: relation.Cardinality,
			SortOrder:   relation.SortOrder,
		})
	}
	for _, owned := range filmtv.NFOOwnedRelations() {
		local.OwnedRelations = append(local.OwnedRelations, store.WrittenRelation{Kind: owned.FromKind, Name: owned.Name})
	}
	return local
}

// parentFolderDepth is how many enclosing folders parentTitle searches: the
// file's own folder, the one above it (a numbered sub-folder) and one more
// (a disc folder inside that).
const parentFolderDepth = 3

// trailingFolderTag matches the year, id or edition tags a folder name can end
// with: "(2020)", "[tvdb-123]", "{imdb-tt1}".
var trailingFolderTag = regexp.MustCompile(`\s*(\(\d{4}\)|\[[^\]]*\]|\{[^}]*\})\s*$`)

// parentTitle is the parent container's title for a file whose name parses to
// parsed. The parsed title is the file name's spelling, which can differ from
// file to file in case and punctuation ("gangs.of.london.s01e01.mkv" beside
// "Gangs of London - S02E01.mkv"), and the container's identity is its title,
// so the nearest enclosing folder whose name folds to the parsed title
// (store.FoldEntityTitle, after trailing tags) names the container instead:
// every file in that folder then lands in one container. A file in no such
// folder keeps the parsed title.
func parentTitle(path, parsed string) string {
	want := store.FoldEntityTitle(parsed)
	if want == "" {
		return parsed
	}
	dir := filepath.Dir(path)
	for range parentFolderDepth {
		name := filepath.Base(dir)
		if name == "." || name == string(filepath.Separator) || name == "" {
			break
		}
		for {
			trimmed := strings.TrimSpace(trailingFolderTag.ReplaceAllString(name, ""))
			if store.FoldEntityTitle(trimmed) == want {
				return trimmed
			}
			if trimmed == name || trimmed == "" {
				break
			}
			name = trimmed
		}
		if store.FoldEntityTitle(filepath.Base(dir)) == want {
			return strings.TrimSpace(filepath.Base(dir))
		}
		dir = filepath.Dir(dir)
	}
	return parsed
}

// filmtvEpisodeOrder places an absolute-numbered file ("[Group] Series - 13")
// on its numbered slot in the series (CORE-0362). For a candidate found by a scraper
// whose lookup embeds the series' episodes (TVmaze's embed=episodes), it
// fetches that list once per series, caches it for filmtvEpisodeOrderTTL so a
// scan's other files of the series reuse it, and scores the candidate with
// filmtv's Scorer.WithAbsoluteOrder. A parse that is not absolute, a scraper
// without the embed, or a failed fetch returns nil, which keeps the plain
// scorer.
type filmtvEpisodeOrder struct {
	now   func() time.Time
	mu    sync.Mutex
	cache map[string]filmtvEpisodeOrderEntry
}

type filmtvEpisodeOrderEntry struct {
	episodes []filmtv.EpisodeRef
	expires  time.Time
}

const (
	filmtvEpisodeOrderTTL     = 30 * time.Minute
	filmtvEpisodeOrderMaxShow = 512
)

func newFilmTVEpisodeOrder() *filmtvEpisodeOrder {
	return &filmtvEpisodeOrder{now: time.Now, cache: map[string]filmtvEpisodeOrderEntry{}}
}

func (o *filmtvEpisodeOrder) ScorerFor(ctx context.Context, request identify.CandidateScoring) identify.MatchScorer {
	episodes := o.order(ctx, request)
	if len(episodes) == 0 {
		return nil
	}
	return filmtv.NewScorer().WithAbsoluteOrder(episodes)
}

// PlaceAbsolute places the file on the group and number the series' order
// gives its absolute number, from the list ScorerFor cached for the series, so
// the identified item files under its group (identify.AbsoluteOrdinalPlacer).
func (o *filmtvEpisodeOrder) PlaceAbsolute(ctx context.Context, request identify.CandidateScoring) (string, int, bool) {
	placed, ok := filmtv.AbsoluteEpisode(o.order(ctx, request), request.Parsed.AbsoluteOrdinal)
	if !ok {
		return "", 0, false
	}
	return strconv.Itoa(placed.Season), placed.Number, true
}

// order is the candidate series' absolute order for an absolute-numbered parse,
// nil when the parse or the scraper does not qualify.
func (o *filmtvEpisodeOrder) order(ctx context.Context, request identify.CandidateScoring) []filmtv.EpisodeRef {
	if request.Parsed.AbsoluteOrdinal < 1 || request.Parsed.Sequence != "" || request.Candidate.ID == "" ||
		request.LookupDocument == nil || !strings.Contains(request.Scraper.LookupTemplate, "embed=episodes") {
		return nil
	}
	return o.episodes(ctx, request)
}

// episodes returns the series' cached absolute order, fetching it on a miss. A
// failed fetch or decode is cached empty for the same TTL, so a scan does not
// refetch it for every file of the series.
func (o *filmtvEpisodeOrder) episodes(ctx context.Context, request identify.CandidateScoring) []filmtv.EpisodeRef {
	key := request.Scraper.ID + "\x00" + request.Candidate.ID
	now := o.now()
	o.mu.Lock()
	entry, ok := o.cache[key]
	o.mu.Unlock()
	if ok && now.Before(entry.expires) {
		return entry.episodes
	}
	var episodes []filmtv.EpisodeRef
	document, err := request.LookupDocument(ctx)
	if err == nil {
		episodes, err = filmtv.DecodeTVmazeEpisodes(document)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		slog.Warn("filmtv: absolute order unavailable; scoring without it", "scraper", request.Scraper.ID, "candidate", request.Candidate.ID, "err", err)
		episodes = nil
	}
	o.mu.Lock()
	if len(o.cache) >= filmtvEpisodeOrderMaxShow {
		clear(o.cache)
	}
	o.cache[key] = filmtvEpisodeOrderEntry{episodes: episodes, expires: now.Add(filmtvEpisodeOrderTTL)}
	o.mu.Unlock()
	return episodes
}
