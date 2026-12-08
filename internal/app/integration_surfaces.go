package app

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/beamfall/core/internal/integrationhost"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/pluginsurface"
	"github.com/beamfall/core/internal/store"
)

type integrationStateStore struct {
	st *store.Store
}

func (s integrationStateStore) GetPluginWorkerState(ctx context.Context, pluginID, key string) (pluginsurface.StateEntry, bool, error) {
	entry, ok, err := s.st.GetPluginWorkerState(ctx, pluginID, key)
	if err != nil || !ok {
		return pluginsurface.StateEntry{}, ok, err
	}
	return pluginsurface.StateEntry{
		Key:       entry.Key,
		Value:     json.RawMessage(entry.Value),
		UpdatedAt: entry.UpdatedAt,
	}, true, nil
}

func (s integrationStateStore) PutPluginWorkerState(ctx context.Context, pluginID, key string, value json.RawMessage, now time.Time) error {
	return s.st.PutPluginWorkerState(ctx, pluginID, key, value, now)
}

func (s integrationStateStore) DeletePluginWorkerState(ctx context.Context, pluginID, key string) error {
	return s.st.DeletePluginWorkerState(ctx, pluginID, key)
}

func (s integrationStateStore) ListPluginWorkerState(ctx context.Context, pluginID, prefix string, limit int) ([]pluginsurface.StateEntry, error) {
	entries, err := s.st.ListPluginWorkerState(ctx, pluginID, prefix, limit)
	if err != nil {
		return nil, err
	}
	out := make([]pluginsurface.StateEntry, len(entries))
	for i, entry := range entries {
		out[i] = pluginsurface.StateEntry{
			Key:       entry.Key,
			Value:     json.RawMessage(entry.Value),
			UpdatedAt: entry.UpdatedAt,
		}
	}
	return out, nil
}

type integrationExternalIDLookup struct {
	st *store.Store
}

func (l integrationExternalIDLookup) LookupExternalIDs(ctx context.Context, filter store.LibraryFilter, ids []pluginsurface.ExternalIDQuery) (map[string]string, error) {
	out := make(map[string]string)
	if len(ids) == 0 {
		return out, nil
	}
	// Never bypass Reveal filtering on worker catalog lookups.
	filter.Revealed = false
	for _, q := range ids {
		scheme := strings.ToLower(strings.TrimSpace(q.Scheme))
		val := strings.TrimSpace(q.Value)
		if scheme == "" || val == "" {
			continue
		}
		if scheme == "imdb" {
			val = strings.ToLower(val)
		}
		candidates, err := l.st.MediaIDsByExternalID(ctx, scheme, val)
		if err != nil {
			return nil, err
		}
		if len(candidates) == 0 {
			continue
		}
		visible, err := l.st.VisibleMediaBatch(ctx, candidates, filter)
		if err != nil {
			return nil, err
		}
		for _, id := range candidates {
			if _, ok := visible[id]; ok {
				out[scheme+":"+val] = string(id)
				break
			}
		}
	}
	return out, nil
}

// PluginSurfaces returns active worker-declared Viewer surfaces filtered by
// optional placement and caller privilege.
func (m *integrationManager) PluginSurfaces(ctx context.Context, placement, locale string, includeAdmin bool) ([]pluginsurface.SurfaceDescriptor, error) {
	if m == nil {
		return []pluginsurface.SurfaceDescriptor{}, nil
	}
	workers := m.allWorkers()
	sort.Slice(workers, func(i, j int) bool {
		return workers[i].pluginID < workers[j].pluginID
	})

	out := make([]pluginsurface.SurfaceDescriptor, 0)
	for _, w := range workers {
		if !w.hasManifest || len(w.manifest.ViewerSurfaces) == 0 {
			continue
		}
		active, err := w.st.PluginActivation(ctx, w.pluginID)
		if err != nil {
			return nil, err
		}
		if !active {
			continue
		}
		w.mu.Lock()
		sup := w.supervisor
		w.mu.Unlock()
		healthy := sup != nil && sup.Connected()

		for _, spec := range w.manifest.ViewerSurfaces {
			if placement != "" && spec.Placement != placement {
				continue
			}
			if spec.AdminOnly && !includeAdmin {
				continue
			}
			out = append(out, pluginsurface.SurfaceDescriptor{
				PluginID:          w.pluginID,
				SurfaceID:         spec.ID,
				Placement:         spec.Placement,
				Title:             pluginsurface.StripUnsafeMarkup(spec.Title.Resolve(locale), pluginsurface.MaxTitleRunes),
				NavLabel:          pluginsurface.StripUnsafeMarkup(spec.NavLabel.Resolve(locale), pluginsurface.MaxLabelRunes),
				Description:       pluginsurface.StripUnsafeMarkup(spec.Description.Resolve(locale), pluginsurface.MaxBodyRunes),
				SearchPlaceholder: pluginsurface.StripUnsafeMarkup(spec.SearchPlaceholder.Resolve(locale), pluginsurface.MaxLabelRunes),
				Searchable:        spec.Searchable,
				AdminOnly:         spec.AdminOnly,
				Healthy:           healthy,
			})
		}
	}
	return out, nil
}

// QueryPluginSurface forwards one Viewer surface query to the owning supervised worker.
func (m *integrationManager) QueryPluginSurface(ctx context.Context, pluginID string, req pluginsurface.QueryRequest, allowAdmin bool) (pluginsurface.QueryResponse, error) {
	sup, err := m.authorizeSurfaceSupervisor(ctx, pluginID, req.SurfaceID, allowAdmin)
	if err != nil {
		return pluginsurface.QueryResponse{}, err
	}
	return sup.QueryPluginSurface(ctx, pluginID, req)
}

// InvokePluginSurfaceAction forwards one interactive Viewer surface action to the owning supervised worker.
func (m *integrationManager) InvokePluginSurfaceAction(ctx context.Context, pluginID string, req pluginsurface.ActionRequest, allowAdmin bool) (pluginsurface.ActionResponse, error) {
	sup, err := m.authorizeSurfaceSupervisor(ctx, pluginID, req.SurfaceID, allowAdmin)
	if err != nil {
		return pluginsurface.ActionResponse{}, err
	}
	return sup.InvokePluginSurfaceAction(ctx, pluginID, req)
}

func (m *integrationManager) authorizeSurfaceSupervisor(ctx context.Context, pluginID, surfaceID string, allowAdmin bool) (*integrationhost.Supervisor, error) {
	if m == nil {
		return nil, integrationhost.ErrSurfaceUnavailable
	}
	w := m.workerByID(pluginID)
	if w == nil || !w.hasManifest {
		return nil, integrationhost.ErrSurfaceUnavailable
	}
	active, err := w.st.PluginActivation(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	if !active {
		return nil, integrationhost.ErrPluginDeactivated
	}
	var found bool
	var spec plugin.ViewerSurfaceSpec
	for _, candidate := range w.manifest.ViewerSurfaces {
		if candidate.ID == surfaceID {
			spec = candidate
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("%w: surface %q not declared by %q", integrationhost.ErrSurfaceUnavailable, surfaceID, pluginID)
	}
	if spec.AdminOnly && !allowAdmin {
		return nil, fmt.Errorf("%w: surface %q requires owner or admin session", integrationhost.ErrPermissionDenied, surfaceID)
	}
	w.mu.Lock()
	sup := w.supervisor
	w.mu.Unlock()
	if sup == nil || !sup.Connected() {
		return nil, integrationhost.ErrSurfaceUnavailable
	}
	return sup, nil
}

func (m *integrationManager) workerByID(pluginID string) *integrationManager {
	if m == nil {
		return nil
	}
	if len(m.workers) > 0 {
		return m.workers[pluginID]
	}
	if m.pluginID == pluginID {
		return m
	}
	return nil
}

func (m *integrationManager) allWorkers() []*integrationManager {
	if m == nil {
		return nil
	}
	if len(m.workers) > 0 {
		out := make([]*integrationManager, 0, len(m.workers))
		for _, w := range m.workers {
			if w != nil {
				out = append(out, w)
			}
		}
		return out
	}
	if m.pluginID == "" {
		return nil
	}
	return []*integrationManager{m}
}
