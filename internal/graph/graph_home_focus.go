package graph

import (
	"context"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/store"
)

func homeTimeZone(req request) (*time.Location, error) {
	v := newVars(req)
	zone, _ := v.String("timeZone")
	if err := v.Err(); err != nil {
		return nil, err
	}
	return manifest.LoadHomeTimeZone(zone)
}

func (h *Handler) setHomeMediaView(ctx context.Context, scope auth.Scope, req request) (*manifest.HomeFocusState, error) {
	zone, err := homeTimeZone(req)
	if err != nil {
		return nil, err
	}
	return h.manifest.SetHomeMediaView(ctx, scope, stringVar(req, "view"), zone)
}

func (h *Handler) homeMediaFilter(ctx context.Context, scope auth.Scope, req request, filter store.LibraryFilter, source manifest.SourceSpec) (store.LibraryFilter, error) {
	if h.manifest == nil || scope.ProfileID == "" || scope.DeviceID == "" {
		return filter, nil
	}
	zone, err := homeTimeZone(req)
	if err != nil {
		return store.LibraryFilter{}, err
	}
	view, err := h.manifest.HomeMediaView(ctx, scope, zone)
	if err != nil {
		return store.LibraryFilter{}, err
	}
	if !manifest.HomeMediaAllowsClass(view, manifest.HomeFocusSourceClass(source)) {
		filter.AllLibraries, filter.AllowedIDs = false, nil
		return filter, nil
	}
	return h.manifest.FilterHomeMediaLibraries(ctx, filter, view)
}

func (h *Handler) saveHomeFocus(ctx context.Context, scope auth.Scope, req request) (manifest.HomeFocusSettings, error) {
	var modes []store.HomeFocusMode
	if err := decodeGraphInput(req.Variables["modes"], &modes); err != nil {
		return manifest.HomeFocusSettings{}, clientError("invalid Home Focus modes")
	}
	var inputWindows []struct {
		ModeID string `json:"modeID"`
		Days   []*int `json:"days"`
		Start  *int   `json:"start"`
		End    *int   `json:"end"`
	}
	if err := decodeGraphInput(req.Variables["windows"], &inputWindows); err != nil {
		return manifest.HomeFocusSettings{}, clientError("invalid Home Focus windows")
	}
	windows := make([]store.HomeFocusWindow, len(inputWindows))
	for i, input := range inputWindows {
		if input.Start == nil || input.End == nil {
			return manifest.HomeFocusSettings{}, clientError("invalid Home Focus windows: start and end are required")
		}
		windows[i] = store.HomeFocusWindow{ModeID: input.ModeID, Start: *input.Start, End: *input.End}
		for _, day := range input.Days {
			if day == nil {
				return manifest.HomeFocusSettings{}, clientError("invalid Home Focus days")
			}
			windows[i].Days = append(windows[i].Days, *day)
		}
	}
	return h.manifest.SaveHomeFocus(ctx, scope, modes, windows)
}

func (h *Handler) switchHomeFocus(ctx context.Context, scope auth.Scope, req request) (*manifest.HomeFocusState, error) {
	zone, err := homeTimeZone(req)
	if err != nil {
		return nil, err
	}
	v := newVars(req)
	modeID, ok := v.String("modeID")
	if err := v.Err(); err != nil {
		return nil, err
	}
	if !ok {
		return nil, clientError("modeID is required")
	}
	return h.manifest.SwitchHomeFocus(ctx, scope, modeID, zone)
}

func homeFocusSaveArguments() []NestedArgument {
	return []NestedArgument{
		{Name: "modes", Kind: "list", Elem: &NestedArgument{Kind: "object", Fields: []NestedArgument{
			{Name: "destination", Kind: "string", Optional: true, Enum: []string{"listen", "watch"}},
			{Name: "hiddenSectionIDs", Kind: "list", Optional: true, Elem: &NestedArgument{Kind: "string"}},
			{Name: "id", Kind: "string"},
			{Name: "name", Kind: "string"},
			{Name: "sectionOrder", Kind: "list", Optional: true, Elem: &NestedArgument{Kind: "string"}},
		}}},
		{Name: "windows", Kind: "list", Elem: &NestedArgument{Kind: "object", Fields: []NestedArgument{
			{Name: "days", Kind: "list", Elem: &NestedArgument{Kind: "int"}},
			{Name: "end", Kind: "int"},
			{Name: "modeID", Kind: "string"},
			{Name: "start", Kind: "int"},
		}}},
	}
}
