package main

import (
	"encoding/json"

	"github.com/beamfall/core/internal/plugin"
)

// The directory can describe an authorized library's browse layout. Never
// forward the owner's manifest, private filters, arbitrary source arguments
// or detail layouts. Each subsequent index read still checks the live grant.
type browseSection struct {
	ID          string              `json:"id"`
	Kind        string              `json:"kind"`
	Title       plugin.LocaleString `json:"title"`
	ArtworkSlot string              `json:"artworkSlot"`
	Source      struct {
		Kind       string `json:"kind"`
		EntityKind string `json:"entityKind,omitempty"`
		CreditRole string `json:"creditRole,omitempty"`
	} `json:"source"`
}

func projectSections(raw []json.RawMessage) []browseSection {
	var sections []browseSection
	for _, b := range raw {
		var params struct {
			Source struct{ FieldFilters, EntityFilter, Value, Seed json.RawMessage }
		}
		var s browseSection
		if json.Unmarshal(b, &params) != nil || json.Unmarshal(b, &s) != nil || !safeID.MatchString(s.ID) {
			continue
		}
		p := params.Source
		if p.FieldFilters != nil || p.EntityFilter != nil || p.Value != nil || p.Seed != nil {
			continue
		}
		switch s.Kind {
		case "shelf", "grid", "list":
		default:
			continue
		}
		switch s.Source.Kind {
		case "entity-items":
			if !safeID.MatchString(s.Source.EntityKind) || s.Source.CreditRole != "" && !safeID.MatchString(s.Source.CreditRole) {
				continue
			}
		case "all-items", "recently-played", "recently-added", "continue-watching", "next-up", "most-played":
			if s.Source.CreditRole != "" || s.Source.EntityKind != "" {
				continue
			}
		default:
			continue
		}
		sections = append(sections, s)
		if len(sections) == 24 {
			break
		}
	}
	return sections
}
