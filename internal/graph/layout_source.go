package graph

import (
	"context"
	"maps"
	"reflect"
	"slices"

	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	sdk "github.com/beamfall/plugin-sdk"
)

type gridSourceSettings struct {
	source         manifest.SourceSpec
	progressFilter string
	sort           manifest.SortKeySpec
}

// sectionSourceSettings binds an addressed Source to the visible Library's
// declaration. Unaddressed calls keep the original Source echo contract.
func (h *Handler) sectionSourceSettings(ctx context.Context, filter store.LibraryFilter, req request) (*gridSourceSettings, error) {
	if req.Variables["layoutID"] == nil && req.Variables["sectionID"] == nil {
		return nil, nil
	}
	libraryID := store.LibraryID(trimmedVariable(req, "libraryID"))
	layoutID, sectionID := trimmedVariable(req, "layoutID"), trimmedVariable(req, "sectionID")
	if libraryID == "" || layoutID == "" || sectionID == "" {
		return nil, clientError("section read requires libraryID, layoutID and sectionID")
	}
	filter, ok := sourceItemsLibraryFilter(filter, libraryID)
	if !ok {
		return nil, clientError("section not found")
	}
	libraries, err := h.store.Libraries(ctx, filter)
	if err != nil {
		return nil, err
	}
	if len(libraries) == 0 || libraries[0].PluginID == nil {
		return nil, clientError("section not found")
	}
	library := libraries[0]
	if (library.Encrypted && h.libEncrypt != nil && h.libEncrypt.Sealed(string(libraryID))) || h.librarySealed(libraryID) {
		return nil, clientError("section not found")
	}
	bundle, ok := h.plugins.Bundle(plugin.ID(*library.PluginID))
	if ok {
		for _, layout := range manifest.BundleLayouts(bundle) {
			if layout.ID != layoutID {
				continue
			}
			for _, section := range layout.Sections {
				if section.ID == sectionID && section.Kind == "grid" {
					return bindGridSource(req, section)
				}
			}
		}
	}
	return nil, clientError("section not found")
}

func bindGridSource(req request, section manifest.Section) (*gridSourceSettings, error) {
	progress := section.ProgressFilter
	if len(section.ProgressFilterOptions) > 0 {
		progress = section.DefaultProgressFilter
	}
	if raw := req.Variables["progressFilter"]; raw != nil {
		choice, ok := raw.(string)
		if !ok || choice == "" || (choice != section.ProgressFilter && !slices.Contains(section.ProgressFilterOptions, choice)) {
			return nil, clientError("invalid section progressFilter")
		}
		progress = choice
	}
	sort := manifest.SortKeySpec{SortKey: section.SortKey, SortCreditRole: section.SortCreditRole}
	if raw := req.Variables["sortKey"]; raw != nil || req.Variables["sortCreditRole"] != nil {
		key, keyOK := raw.(string)
		role, roleOK := req.Variables["sortCreditRole"].(string)
		choice := manifest.SortKeySpec{SortKey: key, SortCreditRole: role}
		if !keyOK || key == "" || (!roleOK && req.Variables["sortCreditRole"] != nil) ||
			(choice != sort && !slices.Contains(section.SortKeyOptions, choice)) {
			return nil, clientError("invalid section sortKey or sortCreditRole")
		}
		sort = choice
	} else if section.DefaultSortKey != nil {
		sort = *section.DefaultSortKey
	}

	source := section.Source
	var entityFilter any
	if source.EntityFilter != nil {
		entityFilter = map[string]any{"kind": source.EntityFilter.Kind, "name": source.EntityFilter.Name}
	}
	for _, arg := range []struct{ supplied, declared any }{
		{req.Variables["kind"], source.Kind},
		{req.Variables["entityKind"], source.EntityKind},
		{req.Variables["creditRole"], source.CreditRole},
		{req.Variables["value"], source.Value},
		{req.Variables["entityFilter"], entityFilter},
	} {
		if arg.supplied != nil && !reflect.DeepEqual(arg.supplied, arg.declared) {
			return nil, clientError("invalid section Source arguments")
		}
	}
	if extra := anyMapVar(req, "fieldFilters"); len(extra) > 0 {
		fields := maps.Clone(extra)
		for name, declared := range source.FieldFilters {
			if value, ok := fields[name]; ok && !reflect.DeepEqual(value, declared) {
				return nil, clientError("invalid section Source arguments")
			}
			fields[name] = declared
		}
		source.FieldFilters = fields
	}
	if req.Variables["seed"] != nil {
		source.Seed = stringVar(req, "seed")
	}
	return &gridSourceSettings{source: source, progressFilter: progress, sort: sort}, nil
}

// readSourceItems uses the same plugin container declarations as card annotation.
func (h *Handler) readSourceItems(ctx context.Context, filter store.LibraryFilter, query store.SourceQuery) ([]store.SourceItem, error) {
	query.Layout.Containers = h.engagementContainers
	return h.store.SourceItems(ctx, filter, query)
}

func (h *Handler) layoutSourceOptions(settings gridSourceSettings) store.LayoutSourceOptions {
	options := store.LayoutSourceOptions{
		CreditRole:     settings.source.CreditRole,
		ProgressFilter: settings.progressFilter,
	}
	sortKey := settings.sort.SortKey
	sortRole := settings.sort.SortCreditRole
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
					if filterByRole && kind.Name == settings.source.EntityKind && relation.ToKind == plugin.MediaKindName {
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
