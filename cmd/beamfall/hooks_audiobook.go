package main

import (
	"context"
	"strings"

	"github.com/beamfall/core/internal/app"
	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/store"
	tagFolderPlugin "github.com/beamfall/plugin-audiobook"
	sdk "github.com/beamfall/plugin-sdk"
)

type audiobookScanParser struct{ *tagFolderPlugin.Parser }

func (audiobookScanParser) UseFolderPoster() {}

// ReadsEmbeddedTags makes a rescan probe a never-identified book before it
// retries: the title, author, ISBN and ASIN to match it by are in its tags.
func (audiobookScanParser) ReadsEmbeddedTags() {}

// bookCandidateScorers hands the plugin's scorer the author a search result
// carries. The scorer weighs a labelled credit in the candidate's summary, but
// the scraper maps the author to its own field, so without this a book with
// the right title by somebody else would score as a full match (CORE-5110).
type bookCandidateScorers struct{}

func (bookCandidateScorers) ScorerFor(_ context.Context, request identify.CandidateScoring) identify.MatchScorer {
	author := strings.Join(strings.Fields(resultText(request.Fields["media.author"])), " ")
	if author == "" {
		return nil
	}
	return creditedBookScorer{author: author}
}

type creditedBookScorer struct{ author string }

func (s creditedBookScorer) Score(candidate sdk.Candidate, parsed sdk.ParsedMedia) float64 {
	candidate.Summary = "Author: " + s.author + "\n" + candidate.Summary
	return tagFolderPlugin.NewScorer().Score(candidate, parsed)
}

// bookIDProviders are the plugin's search hints that name a provider's record.
var bookIDProviders = []string{"asin", "isbn"}

// bookProviderIDs lists a book's ISBN and ASIN from its sidecar, then from its
// embedded tags; the parser itself carries only the ones in the folder name
// (CORE-5110). A sidecar outranks tags here as it does for every other value.
func bookProviderIDs(path string, parsed identify.ParsedMedia) []identify.ProviderIDHints {
	stated := map[string]string{}
	for _, field := range tagFolderPlugin.LocalSidecar(path).MediaFields {
		stated[field.Name] = field.Text
	}
	sidecar := map[string]string{}
	for _, provider := range bookIDProviders {
		if stated[provider] == "" {
			continue
		}
		// The plugin's tag reader drops a value that is no ISBN or ASIN.
		read, _ := tagFolderPlugin.New().Parse(path, sdk.ParseProbe{Tags: map[string]string{provider: stated[provider]}})
		if id := compactBookID(read.Hints[provider]); id != "" {
			sidecar[provider] = id
		}
	}
	tags := map[string]string{}
	for _, provider := range bookIDProviders {
		if id := compactBookID(parsed.Hints[provider]); id != "" && parsed.ProviderIDs[provider] == "" {
			tags[provider] = id
		}
	}
	return []identify.ProviderIDHints{
		{Source: string(sdk.ParseHintSourceSidecar), IDs: sidecar},
		{Source: "tag", IDs: tags},
	}
}

// compactBookID writes an ISBN or ASIN the way providers index it: no hyphens
// or spaces, upper case.
func compactBookID(id string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(id))
}

// relationHydrationMapper turns the plugin's tag-and-folder plan
// into Core's hydration plan: Person credits, Series membership and Genre
// links on the Media (ADR-0055 amendment A). Every plan is marked
// complete. A re-tagged file re-hydrates (CORE-3021): the replace is
// additive, so the credits the old tags wrote are rewritten and a credit a
// scraper wrote survives (spoken-word design §3.2 and §9, decision 7).
// Audiobookshelf sidecars beside the file (metadata.json, OPF, desc.txt) are
// read as the local tier (CORE-3020). Titles do not fold: folding would let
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
// delete a scraper's credits (spoken-word design §9, decision 7).
func (relationHydrationMapper) KeepsWrittenRelations() {}

// SidecarSignatureField and SidecarSignature let a rescan re-read a book's
// sidecars when one appears, changes or goes away.
func (relationHydrationMapper) SidecarSignatureField() string {
	return tagFolderPlugin.SidecarSignatureField
}

func (relationHydrationMapper) SidecarSignature(path string) (string, error) {
	return tagFolderPlugin.SidecarSignature(path)
}

// MapSidecar parses the book folder's sidecars: nil when it has none,
// Unreadable when they cannot be read now. metadata.json beats the OPF, which
// beats desc.txt. Its relations target the Media, and the relations the
// sidecars own are stated even when they list none, so a credit removed from
// them is removed from the Media.
func (relationHydrationMapper) MapSidecar(path string) *app.HydrationLocal {
	sidecar := tagFolderPlugin.LocalSidecar(path)
	if sidecar.Unreadable {
		return &app.HydrationLocal{Unreadable: true}
	}
	if sidecar.Signature == "" {
		return nil
	}
	local := &app.HydrationLocal{
		Title:     sidecar.Title,
		Summary:   sidecar.Summary,
		Year:      sidecar.Year,
		Signature: sidecar.Signature,
	}
	for _, field := range sidecar.MediaFields {
		local.MediaFields = append(local.MediaFields, store.MediaField{Name: field.Name, Type: store.EntityFieldText, Text: field.Text})
	}
	for _, relation := range sidecar.Relations {
		local.Relations = append(local.Relations, app.HydrationRelation{
			From:       app.HydrationEntity{Kind: relation.From.Kind, Title: relation.From.Title},
			Name:       relation.Name,
			Attributes: relation.Attributes,
			SortOrder:  relation.SortOrder,
		})
	}
	for _, owned := range tagFolderPlugin.SidecarOwnedRelations() {
		local.OwnedRelations = append(local.OwnedRelations, store.WrittenRelation{Kind: owned.FromKind, Name: owned.Name})
	}
	return local
}
