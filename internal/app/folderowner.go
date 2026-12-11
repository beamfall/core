package app

import (
	"context"
	"log/slog"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// FolderOwnerRule is a plugin wiring's declaration that the folder enclosing
// one of its container kinds' folders belongs to the Entity the container
// points at through a relation, so that folder's sidecar images become the
// owner's artwork (CORE-4264).
type FolderOwnerRule = identify.FolderOwnerRule

// activeFolderOwnerRules keeps the rules of activated plugins whose bundle
// declares the relation from a container kind to another Entity kind. A rule
// naming something else is a wiring fault: it is dropped and logged.
func activeFolderOwnerRules(registry *plugin.Registry, rules []FolderOwnerRule, logger *slog.Logger) []FolderOwnerRule {
	if registry == nil {
		return nil
	}
	var active []FolderOwnerRule
	for _, rule := range rules {
		bundle, ok := registry.Bundle(plugin.ID(rule.PluginID))
		if !ok {
			continue
		}
		if !declaresFolderOwnerRelation(bundle, rule) {
			if logger != nil {
				logger.Warn("folder owner rule dropped", "plugin", rule.PluginID, "kind", rule.ContainerKind, "relation", rule.Relation)
			}
			continue
		}
		active = append(active, rule)
	}
	return active
}

func declaresFolderOwnerRelation(bundle plugin.Bundle, rule FolderOwnerRule) bool {
	for _, kind := range bundle.EntityKinds {
		if kind.Name != rule.ContainerKind || kind.Archetype != containerArchetype {
			continue
		}
		for _, rel := range kind.Relations {
			if rel.Name == rule.Relation && rel.ToKind != plugin.MediaKindName && rel.ToKind != "" {
				return true
			}
		}
	}
	return false
}

// FolderOwnersForContainer exposes identification's folder owner lookup to
// the scan, so the walk imports an owner's folder sidecars (CORE-4264).
func (a *scanIdentifier) FolderOwnersForContainer(ctx context.Context, id store.EntityID) ([]store.EntityID, error) {
	if a.service == nil {
		return nil, nil
	}
	return a.service.FolderOwnersForContainer(ctx, id)
}
