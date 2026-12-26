package main

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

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
// It also holds back what the plugin's scorer lets through on a title alone, a
// shared first name or a longer title: a book is applied without review only
// when its author and its whole title agree.
type bookCandidateScorers struct{}

func (bookCandidateScorers) ScorerFor(_ context.Context, request identify.CandidateScoring) identify.MatchScorer {
	author := strings.Join(strings.Fields(resultText(request.Fields["media.author"])), " ")
	return creditedBookScorer{author: author}
}

type creditedBookScorer struct{ author string }

func (s creditedBookScorer) Score(candidate sdk.Candidate, parsed sdk.ParsedMedia) float64 {
	if s.author != "" {
		candidate.Summary = "Author: " + s.author + "\n" + candidate.Summary
	}
	score := tagFolderPlugin.NewScorer().Score(candidate, parsed)
	if !sameBookAuthor(parsed.Hints["author"], s.author) || !sameBookTitle(parsed.Title, candidate.Title) {
		return min(score, tagFolderPlugin.AutoApplyThreshold-0.01)
	}
	return score
}

// bookEditionNotes is what a title may add without naming another book:
// anything in brackets, and which edition or reading it is.
var bookEditionNotes = regexp.MustCompile(`(?i)[(\[][^)\]]*[)\]]|\b(?:un)?abridged\b|\b(?:deluxe|anniversary|special) edition\b`)

// sameBookTitle reports whether two titles have the same words once edition
// notes are gone; "Dune Messiah" is not an edition of "Dune".
func sameBookTitle(a, b string) bool {
	wordsA := lowerWords(bookEditionNotes.ReplaceAllString(a, " "))
	return len(wordsA) > 0 && slices.Equal(wordsA, lowerWords(bookEditionNotes.ReplaceAllString(b, " ")))
}

// sameBookAuthor reports whether one of the names in stated is credited: its
// surname is, and so is its first initial when both sides give a first name.
// A name may be written "First Last" or "Last, First", including compound
// surnames such as "Le Guin, Ursula K.".
func sameBookAuthor(stated, credited string) bool {
	for _, name := range bookAuthorNames(stated) {
		for _, credit := range bookAuthorNames(credited) {
			if bookAuthorsMatch(name, credit) {
				return true
			}
		}
	}
	return false
}

// bookAuthor is either a normalized name (words, surname last) or an ambiguous
// two-part comma form (given, surname) kept alongside its two-author split so
// "Le Guin, Ursula K." matches "Ursula K. Le Guin" without letting
// "Terry Pratchett, Neil Gaiman" match "Neil Pratchett".
type bookAuthor struct {
	words   []string
	given   []string
	surname []string
}

func bookAuthorsMatch(a, b bookAuthor) bool {
	if len(a.surname) == 0 && len(b.surname) == 0 {
		if a.words[len(a.words)-1] != b.words[len(b.words)-1] {
			return false
		}
		return len(a.words) == 1 || len(b.words) == 1 || firstRune(a.words[0]) == firstRune(b.words[0])
	}
	if len(a.surname) > 0 && len(b.surname) > 0 {
		return slices.Equal(a.surname, b.surname) && givenNamesMatch(a.given, b.given)
	}
	if len(b.surname) > 0 {
		a, b = b, a
	}
	return len(b.words) > len(a.surname) &&
		slices.Equal(b.words[len(b.words)-len(a.surname):], a.surname) &&
		givenNamesMatch(a.given, b.words[:len(b.words)-len(a.surname)])
}

func givenNamesMatch(a, b []string) bool {
	n := min(len(a), len(b))
	if n == 0 {
		return false
	}
	for i := range n {
		if a[i] == b[i] {
			continue
		}
		if (utf8.RuneCountInString(a[i]) == 1 || utf8.RuneCountInString(b[i]) == 1) && firstRune(a[i]) == firstRune(b[i]) {
			continue
		}
		return false
	}
	return true
}

// bookAuthorNames splits a credit into candidate author names.
func bookAuthorNames(credit string) []bookAuthor {
	var names []bookAuthor
	for _, person := range strings.FieldsFunc(strings.ReplaceAll(credit, " and ", ";"), func(r rune) bool {
		return r == ';' || r == '&' || r == '/'
	}) {
		parts := strings.Split(person, ",")
		if len(parts) == 2 {
			left, right := lowerWords(parts[0]), lowerWords(parts[1])
			if len(left) == 1 || len(right) == 1 {
				if words := append(right, left...); len(words) > 0 {
					names = append(names, bookAuthor{words: words})
				}
				continue
			}
			if len(left) > 1 && len(right) > 1 {
				names = append(names,
					bookAuthor{words: left},
					bookAuthor{words: right},
					bookAuthor{given: right, surname: left},
				)
				continue
			}
		}
		for _, part := range parts {
			if words := lowerWords(part); len(words) > 0 {
				names = append(names, bookAuthor{words: words})
			}
		}
	}
	return names
}

func lowerWords(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
	})
}

func firstRune(word string) rune {
	r, _ := utf8.DecodeRuneInString(word)
	return r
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
		if id := compactBookID(parsed.Hints[provider]); id != "" && id != compactBookID(parsed.ProviderIDs[provider]) {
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
