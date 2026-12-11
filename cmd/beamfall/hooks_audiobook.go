package main

import (
	"github.com/beamfall/core/internal/app"
	tagFolderPlugin "github.com/beamfall/plugin-audiobook"
)

type audiobookScanParser struct{ *tagFolderPlugin.Parser }

func (audiobookScanParser) UseFolderPoster() {}

// relationHydrationMapper turns the plugin's tag-and-folder plan
// into Core's hydration plan: Person credits, Series membership and Genre
// links on the Media (ADR-0055 amendment A). Every plan is marked
// complete. A re-tagged file re-hydrates (CORE-3021): the replace is
// additive, so the credits the old tags wrote are rewritten and a credit a
// scraper wrote survives (audiobooks design §3.2 and §9, decision 7).
// Titles do not fold: folding would let
// two credits for one person land on one credited-on row, the later role
// overwriting the earlier.
type relationHydrationMapper struct{}

func (relationHydrationMapper) MarkerField() string { return tagFolderPlugin.HydratedField }

func (relationHydrationMapper) ExternalIDSchemes() []string { return nil }

// HydratedMediaFields is empty: the plan writes relations and the completion
// flag, never a Media field, so scan-tier Media values stay the parser's.
func (relationHydrationMapper) HydratedMediaFields() []string { return []string{} }

func (relationHydrationMapper) MapHydration(tags map[string]string, path string) app.HydrationPlan {
	plan := app.HydrationPlan{MarkComplete: true}
	for _, relation := range tagFolderPlugin.MapHydration(tags, path).Relations {
		plan.Relations = append(plan.Relations, app.HydrationRelation{
			From:       app.HydrationEntity{Kind: relation.From.Kind, Title: relation.From.Title},
			Name:       relation.Name,
			Attributes: relation.Attributes,
			SortOrder:  relation.SortOrder,
		})
	}
	return plan
}

// FingerprintField names the field recording the content fingerprint a
// book's tags were last hydrated from, so a re-tagged file is re-hydrated.
func (relationHydrationMapper) FingerprintField() string {
	return tagFolderPlugin.HydratedFingerprintField
}

// DecideHydrationWrite delegates the Fresh/Skip/Replace rule to the plugin.
func (relationHydrationMapper) DecideHydrationWrite(recorded, current string) app.HydrationWrite {
	switch tagFolderPlugin.DecideHydrationWrite(recorded, current) {
	case tagFolderPlugin.HydrationWriteSkip:
		return app.HydrationWriteSkip
	case tagFolderPlugin.HydrationWriteReplace:
		return app.HydrationWriteReplace
	default:
		return app.HydrationWriteFresh
	}
}

// KeepsWrittenRelations makes the re-hydration replace additive: tags never
// delete a scraper's credits (audiobooks design §9, decision 7).
func (relationHydrationMapper) KeepsWrittenRelations() {}
