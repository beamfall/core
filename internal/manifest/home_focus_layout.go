package manifest

import (
	"context"
	"slices"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

func (s *Service) configuredHome(ctx context.Context, scope auth.Scope) (*store.HomeConfig, error) {
	hasProfileConfig := false
	if scope.ProfileID != "" {
		_, exists, err := s.store.HomeConfig(ctx, store.HomeConfigScopeProfile, string(scope.ProfileID))
		if err != nil {
			return nil, err
		}
		hasProfileConfig = exists
	}
	_, hasTemplate, err := s.store.HomeConfig(ctx, store.HomeConfigScopeServerTemplate, "")
	if err != nil || (!hasProfileConfig && !hasTemplate) {
		return nil, err
	}
	effective, err := s.EffectiveHomeConfig(ctx, scope)
	if err != nil {
		return nil, err
	}
	return &effective.Config, nil
}

func (s *Service) profileFocusBase(ctx context.Context, scope auth.Scope) (Layout, []store.Library, store.NavOverrideData, *store.HomeConfig, error) {
	libraries, err := s.store.Libraries(ctx, scope.LibraryFilter())
	if err != nil {
		return Layout{}, nil, store.NavOverrideData{}, nil, err
	}
	override, err := s.store.NavOverride(ctx, "server", nil)
	if err != nil {
		return Layout{}, nil, store.NavOverrideData{}, nil, err
	}
	cfg, err := s.configuredHome(ctx, scope)
	if err != nil {
		return Layout{}, nil, store.NavOverrideData{}, nil, err
	}
	if cfg != nil {
		layout, err := s.compileHomeConfigLayout(ctx, scope, *cfg, true)
		return layout, libraries, override, cfg, err
	}
	layout, err := s.composedHome(ctx, libraries)
	if err != nil {
		return Layout{}, nil, store.NavOverrideData{}, nil, err
	}
	return applyLayoutOverride([]Layout{layout}, override)[0], libraries, override, nil, nil
}

func focusLayout(layout Layout, libraries []store.Library, override store.NavOverrideData) Layout {
	generated := []Section{
		{
			ID: "focus-subscription-new", Kind: "shelf", ArtworkSlot: "poster",
			Title: plugin.LocaleString{
				"en": "New from subscriptions", "fr": "Nouveautés des abonnements",
				"de": "Neu aus Abonnements", "es": "Novedades de suscripciones", "pt": "Novidades das assinaturas",
			},
			Source: SourceSpec{Kind: "subscription-new"},
		},
		{
			ID: "focus-favorites", Kind: "shelf", ArtworkSlot: "poster",
			Title:  plugin.LocaleString{"en": "Favorites", "fr": "Favoris", "de": "Favoriten", "es": "Favoritos", "pt": "Favoritos"},
			Source: SourceSpec{Kind: "favorites"},
		},
	}
	for _, library := range libraries {
		if library.ShowOnHome {
			generated = append(generated, Section{
				ID: "focus-recent-" + string(library.ID), Kind: "shelf", Title: plugin.L(library.Title),
				ArtworkSlot: "poster", Source: SourceSpec{Kind: FocusLibrarySource, Value: string(library.ID)},
			})
		}
	}
	seen := make(map[string]bool, len(layout.Sections))
	for _, section := range layout.Sections {
		seen[section.ID] = true
	}
	layout.Sections = slices.Clone(layout.Sections)
	for _, section := range generated {
		if !seen[section.ID] {
			layout.Sections = append(layout.Sections, section)
		}
	}
	layout.SuppressAutoHero = true
	return applyLayoutOverride([]Layout{layout}, override)[0]
}

func (s *Service) focusSectionClasses(sections []Section, libraries []store.Library, cfg *store.HomeConfig) map[string]string {
	classes := make(map[store.LibraryID]string, len(libraries))
	for _, library := range libraries {
		if library.PluginID == nil || s.plugins == nil {
			continue
		}
		if bundle, ok := s.plugins.Bundle(plugin.ID(*library.PluginID)); ok {
			audio := slices.Contains(bundle.MediaClasses, "audio")
			video := slices.Contains(bundle.MediaClasses, "video")
			switch {
			case audio && !video:
				classes[library.ID] = "audio"
			case video && !audio:
				classes[library.ID] = "video"
			}
		}
	}
	out := make(map[string]string, len(sections))
	for _, section := range sections {
		switch section.Source.Kind {
		case FocusLibrarySource:
			out[section.ID] = classes[store.LibraryID(section.Source.Value)]
		case "next-up":
			out[section.ID] = section.Source.Value
		case "continue-watching":
			out[section.ID] = "video"
		case "subscription-new":
			out[section.ID] = "audio"
		default:
			out[section.ID] = classes[section.sourceLibraryID]
		}
	}
	if cfg != nil {
		for _, shelf := range cfg.Shelves {
			if len(shelf.Source.LibraryIDs) == 0 {
				continue
			}
			class := classes[shelf.Source.LibraryIDs[0]]
			for _, libraryID := range shelf.Source.LibraryIDs[1:] {
				if classes[libraryID] != class {
					class = ""
					break
				}
			}
			out[shelf.ID] = class
		}
	}
	return out
}

func focusPresetOrder(sections []Section, classes map[string]string, preferred string) []string {
	order := make([]string, 0, min(len(sections), MaxHomeLayoutIDs))
	buckets := [5][]string{}
	for _, section := range sections {
		var bucket int
		switch {
		case classes[section.ID] == preferred && (section.Source.Kind == "next-up" || section.Source.Kind == "continue-watching"):
			bucket = 0
		case preferred == "audio" && section.Source.Kind == "subscription-new":
			bucket = 1
		case preferred == "video" && (section.Source.Kind == "favorites" || section.Source.Kind == "watchlist"):
			bucket = 1
		case classes[section.ID] == preferred:
			bucket = 2
		case classes[section.ID] == "audio" || classes[section.ID] == "video":
			bucket = 4
		default:
			bucket = 3
		}
		buckets[bucket] = append(buckets[bucket], section.ID)
	}
	for _, bucket := range buckets {
		order = append(order, bucket[:min(len(bucket), MaxHomeLayoutIDs-len(order))]...)
	}
	return order
}
