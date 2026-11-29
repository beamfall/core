package graph

import (
	"context"
	"slices"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	sdk "github.com/beamfall/plugin-sdk"
)

// readSourceItems uses the same plugin container declarations as card annotation.
func (h *Handler) readSourceItems(ctx context.Context, filter store.LibraryFilter, query store.SourceQuery) ([]store.SourceItem, error) {
	query.Layout.Containers = h.engagementContainers
	return h.store.SourceItems(ctx, filter, query)
}

func (h *Handler) layoutSourceOptions(req request, entityKind string) store.LayoutSourceOptions {
	options := store.LayoutSourceOptions{
		CreditRole:     stringVar(req, "creditRole"),
		ProgressFilter: stringVar(req, "progressFilter"),
	}
	sortKey := stringVar(req, "sortKey")
	sortRole := stringVar(req, "sortCreditRole")
	if slices.Contains(sdk.GridSortKeys(), sortKey) {
		options.SortKey = sortKey
	}
	if options.CreditRole == "" && options.SortKey != store.LayoutSortPersonRelation && options.SortKey != store.LayoutSortContainerPosition {
		return options
	}
	options.Plugins = make(map[string]store.LayoutSourcePlugin)
	for _, id := range h.plugins.IDs() {
		bundle, ok := h.plugins.Bundle(id)
		if !ok {
			continue
		}
		filterByRole := declaresCreditRole(bundle, options.CreditRole)
		sortByRole := options.SortKey == store.LayoutSortPersonRelation && declaresCreditRole(bundle, sortRole)
		var spec store.LayoutSourcePlugin
		for _, kind := range bundle.EntityKinds {
			for _, relation := range kind.Relations {
				if kind.Archetype == "person" && slices.Contains(relation.Attributes, store.LayoutCreditRoleAttribute) {
					if filterByRole && kind.Name == entityKind && relation.ToKind == plugin.MediaKindName {
						spec.CreditRelations = append(spec.CreditRelations, relation.Name)
					}
					if sortByRole {
						spec.SortRelations = append(spec.SortRelations, store.LayoutSortRelation{
							Kind: kind.Name, Name: relation.Name, TargetKind: relation.ToKind, CreditRole: sortRole,
						})
					}
				}
				if options.SortKey == store.LayoutSortContainerPosition && kind.OrderedChildren {
					spec.SortRelations = append(spec.SortRelations, store.LayoutSortRelation{
						Kind: kind.Name, Name: relation.Name, TargetKind: relation.ToKind,
						OrdinalField: kind.OrderingSourceField, SortLastField: kind.SortLastField,
					})
				}
			}
		}
		options.Plugins[string(id)] = spec
	}
	return options
}

func declaresCreditRole(bundle plugin.Bundle, role string) bool {
	return slices.ContainsFunc(bundle.CreditRoles, func(spec plugin.CreditRoleSpec) bool { return spec.ID == role })
}
