package integrationhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/beamfall/core/internal/pluginsurface"
	"github.com/beamfall/core/internal/store"
)

// CapabilityPluginSurfaceV1 is advertised during Host API handshake negotiation
// so workers declaring ViewerSurfaces can serve host-rendered UI queries/actions.
const CapabilityPluginSurfaceV1 = "plugin-surface-v1"

// ErrSurfaceUnavailable indicates a worker surface is unavailable or disconnected.
var ErrSurfaceUnavailable = errors.New("integrationhost: plugin surface unavailable")

const (
	maxPluginStateValueBytes = 64 << 10
	maxExternalIDBatchSize   = 100
)

// PluginStateStore persists isolated JSON records owned by a single Integration
// Worker (gated by PermStatusWrite).
type PluginStateStore interface {
	GetPluginWorkerState(ctx context.Context, pluginID, key string) (pluginsurface.StateEntry, bool, error)
	PutPluginWorkerState(ctx context.Context, pluginID, key string, value json.RawMessage, now time.Time) error
	DeletePluginWorkerState(ctx context.Context, pluginID, key string) error
	ListPluginWorkerState(ctx context.Context, pluginID, prefix string, limit int) ([]pluginsurface.StateEntry, error)
}

// ExternalIDCatalogLookup performs Reveal-filtered catalog matching for external
// identifiers (gated by PermReadCatalog).
type ExternalIDCatalogLookup interface {
	LookupExternalIDs(ctx context.Context, filter store.LibraryFilter, ids []pluginsurface.ExternalIDQuery) (map[string]string, error)
}

// GetPluginState reads one state record scoped to this plugin (status-write).
func (h *Host) GetPluginState(ctx context.Context, key string) (*pluginsurface.StateEntry, error) {
	if _, err := h.authorize(ctx, PermStatusWrite); err != nil {
		return nil, err
	}
	if h.deps.State == nil {
		return nil, fmt.Errorf("%w: plugin state unavailable", ErrPermissionDenied)
	}
	entry, ok, err := h.deps.State.GetPluginWorkerState(ctx, h.pluginID, strings.TrimSpace(key))
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return &entry, nil
}

// PutPluginState writes or replaces one JSON state record scoped to this plugin (status-write).
func (h *Host) PutPluginState(ctx context.Context, key string, value json.RawMessage) error {
	if _, err := h.authorize(ctx, PermStatusWrite); err != nil {
		return err
	}
	if h.deps.State == nil {
		return fmt.Errorf("%w: plugin state unavailable", ErrPermissionDenied)
	}
	if len(value) == 0 || len(value) > maxPluginStateValueBytes || !json.Valid(value) {
		return fmt.Errorf("integrationhost: plugin state payload must be valid JSON <= %d bytes", maxPluginStateValueBytes)
	}
	return h.deps.State.PutPluginWorkerState(ctx, h.pluginID, strings.TrimSpace(key), value, h.now().UTC())
}

// DeletePluginState deletes one JSON state record scoped to this plugin (status-write).
func (h *Host) DeletePluginState(ctx context.Context, key string) error {
	if _, err := h.authorize(ctx, PermStatusWrite); err != nil {
		return err
	}
	if h.deps.State == nil {
		return fmt.Errorf("%w: plugin state unavailable", ErrPermissionDenied)
	}
	return h.deps.State.DeletePluginWorkerState(ctx, h.pluginID, strings.TrimSpace(key))
}

// ListPluginState lists state records scoped to this plugin by key prefix (status-write).
func (h *Host) ListPluginState(ctx context.Context, prefix string, limit int) ([]pluginsurface.StateEntry, error) {
	if _, err := h.authorize(ctx, PermStatusWrite); err != nil {
		return nil, err
	}
	if h.deps.State == nil {
		return nil, fmt.Errorf("%w: plugin state unavailable", ErrPermissionDenied)
	}
	return h.deps.State.ListPluginWorkerState(ctx, h.pluginID, strings.TrimSpace(prefix), limit)
}

// LookupExternalIDs checks whether external catalog IDs match visible items in
// Libraries permitted by BOTH the plugin's grant and the acting Profile (without
// bypassing Reveal filtering). Gated by read-catalog and audited high-risk.
func (h *Host) LookupExternalIDs(ctx context.Context, profileID store.ProfileID, ids []pluginsurface.ExternalIDQuery) (map[string]string, error) {
	grant, err := h.authorize(ctx, PermReadCatalog)
	if err != nil {
		return nil, err
	}
	if h.deps.ExternalIDLookup == nil {
		return nil, fmt.Errorf("%w: external-id lookup unavailable", ErrPermissionDenied)
	}
	grantFilter, err := h.resolveFilter(ctx, grant)
	if err != nil {
		return nil, err
	}
	effectiveFilter := grantFilter
	if strings.TrimSpace(string(profileID)) != "" {
		if h.deps.Profiles == nil {
			return nil, fmt.Errorf("%w: profile scope resolution unavailable", ErrPermissionDenied)
		}
		profile, err := h.deps.Profiles.Profile(ctx, profileID)
		if err != nil {
			return nil, err
		}
		effectiveFilter = intersectLibraryFilters(grantFilter, store.LibraryFilter{
			AllowedIDs: profile.Library,
			Revealed:   false,
		})
	}
	if err := h.auditHighRisk(ctx, store.ActivityPluginCatalogRead, "plugin", h.pluginID); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return map[string]string{}, nil
	}
	if len(ids) > maxExternalIDBatchSize {
		ids = ids[:maxExternalIDBatchSize]
	}
	return h.deps.ExternalIDLookup.LookupExternalIDs(ctx, effectiveFilter, ids)
}

// Connected reports whether the supervisor currently holds an active UDS session.
func (s *Supervisor) Connected() bool {
	if s == nil || !s.generation.Current() {
		return false
	}
	s.actionMu.Lock()
	connected := s.actionConn != nil
	s.actionMu.Unlock()
	return connected
}

// QueryPluginSurface forwards one Viewer surface query to the worker and
// returns the sanitized host-rendered response.
func (s *Supervisor) QueryPluginSurface(ctx context.Context, pluginID string, req pluginsurface.QueryRequest) (pluginsurface.QueryResponse, error) {
	raw, err := s.callSurface(ctx, pluginID, methodSurfaceQuery, hostRequest{
		SurfaceQuery: &req,
	})
	if err != nil {
		return pluginsurface.QueryResponse{}, err
	}
	var resp pluginsurface.QueryResponse
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &resp); err != nil {
			return pluginsurface.QueryResponse{}, fmt.Errorf("integrationhost: decode surface query response: %w", err)
		}
	}
	return pluginsurface.SanitizeQueryResponse(resp), nil
}

// InvokePluginSurfaceAction forwards one interactive Viewer surface action to
// the worker and returns the sanitized action reply.
func (s *Supervisor) InvokePluginSurfaceAction(ctx context.Context, pluginID string, req pluginsurface.ActionRequest) (pluginsurface.ActionResponse, error) {
	if err := pluginsurface.ValidateActionInput(req.SurfaceID, req.ActionID, req.Payload, req.Note); err != nil {
		return pluginsurface.ActionResponse{}, err
	}
	raw, err := s.callSurface(ctx, pluginID, methodSurfaceAction, hostRequest{
		SurfaceAction: &req,
	})
	if err != nil {
		return pluginsurface.ActionResponse{}, err
	}
	var resp pluginsurface.ActionResponse
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &resp); err != nil {
			return pluginsurface.ActionResponse{}, fmt.Errorf("integrationhost: decode surface action response: %w", err)
		}
	}
	return pluginsurface.SanitizeActionResponse(resp), nil
}

func (s *Supervisor) callSurface(ctx context.Context, pluginID, method string, body hostRequest) (json.RawMessage, error) {
	if s == nil || pluginID != s.pluginID {
		return nil, ErrSurfaceUnavailable
	}
	if !s.generation.Current() {
		return nil, ErrWorkerGenerationRetired
	}
	requestID, err := mintToken()
	if err != nil {
		return nil, err
	}
	causationToken, err := s.host.causationTokenFor("surface:"+requestID, s.host.now().UTC())
	if err != nil {
		return nil, err
	}

	ch := make(chan surfaceResult, 1)
	s.actionMu.Lock()
	conn := s.actionConn
	if conn == nil {
		s.actionMu.Unlock()
		return nil, ErrSurfaceUnavailable
	}
	if s.pendingSurfaces == nil {
		s.pendingSurfaces = map[string]chan surfaceResult{}
	}
	s.pendingSurfaces[requestID] = ch
	s.actionMu.Unlock()

	body.Method = method
	body.RequestID = requestID
	body.Causation = causationToken
	payload, err := json.Marshal(body)
	if err != nil {
		s.dropSurface(requestID)
		return nil, err
	}

	s.writeMu.Lock()
	writeErr := writeFrame(conn, payload)
	s.writeMu.Unlock()
	if writeErr != nil {
		s.dropSurface(requestID)
		return nil, fmt.Errorf("%w: %w", ErrSurfaceUnavailable, writeErr)
	}

	timer := time.NewTimer(s.configuredActionTimeout())
	defer timer.Stop()
	select {
	case res := <-ch:
		return res.payload, res.err
	case <-timer.C:
		s.dropSurface(requestID)
		return nil, fmt.Errorf("integrationhost: surface request %s timed out", requestID)
	case <-ctx.Done():
		s.dropSurface(requestID)
		return nil, ctx.Err()
	}
}

func (s *Supervisor) completeSurface(requestID string, payload json.RawMessage, errText string) {
	if requestID == "" {
		return
	}
	var res surfaceResult
	res.payload = payload
	if errText != "" {
		res.err = errors.New(errText)
	}
	s.actionMu.Lock()
	ch := s.pendingSurfaces[requestID]
	delete(s.pendingSurfaces, requestID)
	s.actionMu.Unlock()
	if ch != nil {
		ch <- res
	}
}

func (s *Supervisor) dropSurface(requestID string) {
	s.actionMu.Lock()
	delete(s.pendingSurfaces, requestID)
	s.actionMu.Unlock()
}
