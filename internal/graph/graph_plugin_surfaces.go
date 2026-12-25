package graph

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/integrationhost"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/pluginsurface"
	"github.com/beamfall/core/internal/store"
)

// SetPluginSurfaceService wires the worker-backed generic Viewer surface service on Handler.
func (h *Handler) SetPluginSurfaceService(svc PluginSurfaceService) {
	h.pluginSurfaceService = svc
}

func (h *Handler) callerPrivilege(ctx context.Context, scope auth.Scope) (profileName string, isOwner bool) {
	if scope.ProfileID != "" && h.store != nil {
		if profile, err := h.store.Profile(ctx, scope.ProfileID); err == nil {
			profileName = profile.Name
		}
		if owner, err := h.store.ProfileIsOwner(ctx, scope.ProfileID); err == nil {
			isOwner = owner
		}
	}
	return profileName, isOwner
}

func (h *Handler) pluginSurfaceStanding(pluginID string) (officialSigned bool, provenance, trustState, storeSensitivity string) {
	pid := plugin.ID(pluginID)
	resolved := false
	if h.plugins != nil {
		if bundle, ok := h.plugins.Bundle(pid); ok {
			storeSensitivity = bundle.StoreSensitivity
			resolved = true
		}
		if standing, ok := h.plugins.Standing(pid); ok {
			provenance = string(standing.Provenance)
			trustState = string(standing.TrustState)
			resolved = true
		}
		officialSigned = h.plugins.IsOfficialSigned(pid)
	}
	if !resolved && h.addonManager != nil {
		if installed, err := h.addonManager.ListInstalled(); err == nil {
			for _, item := range installed {
				if item.PluginID == pluginID {
					provenance = string(item.Provenance)
					trustState = string(item.TrustState)
					officialSigned = item.Provenance == plugin.ProvenanceFirstParty && (item.Executable || item.TrustState == plugin.PluginTrusted)
					break
				}
			}
		}
	}
	if storeSensitivity == "" && h.shippedPlugins != nil {
		if bundle, ok := h.shippedPlugins.Bundle(pid); ok {
			storeSensitivity = bundle.StoreSensitivity
		}
	}
	return officialSigned, provenance, trustState, storeSensitivity
}

func isAppStoreSafeSurface(pluginID string, officialSigned bool, provenance, trustState, storeSensitivity string) bool {
	if strings.TrimSpace(pluginID) == "" || strings.TrimSpace(storeSensitivity) != "" {
		return false
	}
	if !officialSigned {
		return false
	}
	prov := strings.TrimSpace(provenance)
	trust := strings.TrimSpace(trustState)
	if prov != "" || trust != "" {
		if prov != string(plugin.ProvenanceFirstParty) || trust != string(plugin.PluginTrusted) {
			return false
		}
	}
	return true
}

func isAppStoreSurfaceScope(scope auth.Scope) bool {
	return isAppStoreBuild || scope.DistributionClass == store.DeviceDistributionAppStore
}

func (h *Handler) pluginSurfaces(ctx context.Context, scope auth.Scope, req request) ([]pluginsurface.SurfaceDescriptor, error) {
	if h.pluginSurfaceService == nil {
		return []pluginsurface.SurfaceDescriptor{}, nil
	}
	placement := strings.ToLower(trimmedVariable(req, "placement"))
	if placement == "" {
		placement = strings.ToLower(trimmedVariable(req, "slot"))
	}
	if placement != "" &&
		placement != plugin.ViewerSurfacePlacementSearch &&
		placement != plugin.ViewerSurfacePlacementWorkflow &&
		placement != plugin.ViewerSurfacePlacementEntityDetail {
		return nil, clientError("invalid surface placement")
	}
	locale := trimmedVariable(req, "locale")
	allowAdmin := allowAdminPluginSurface(scope)

	list, err := h.pluginSurfaceService.PluginSurfaces(ctx, placement, locale, allowAdmin)
	if err != nil {
		return nil, err
	}
	appStoreScope := isAppStoreSurfaceScope(scope)
	filtered := make([]pluginsurface.SurfaceDescriptor, 0, len(list))
	for _, s := range list {
		if h.pluginSuppressed(plugin.ID(s.PluginID)) {
			continue
		}
		if s.Slot == "" {
			s.Slot = s.Placement
		}
		official, prov, trust, sens := h.pluginSurfaceStanding(s.PluginID)
		s.OfficialSigned = official
		s.PluginProvenance = prov
		s.PluginTrustState = trust
		s.StoreSensitivity = sens
		if appStoreScope && !isAppStoreSafeSurface(s.PluginID, s.OfficialSigned, s.PluginProvenance, s.PluginTrustState, s.StoreSensitivity) {
			continue
		}
		filtered = append(filtered, s)
	}
	return filtered, nil
}

func (h *Handler) pluginSurfaceQuery(ctx context.Context, scope auth.Scope, req request) (pluginsurface.QueryResponse, error) {
	if h.pluginSurfaceService == nil {
		return pluginsurface.QueryResponse{}, clientError("plugin surfaces unavailable")
	}
	pluginID := pluginIDVariable(req)
	surfaceID := trimmedVariable(req, "surfaceID")
	if pluginID == "" || surfaceID == "" {
		return pluginsurface.QueryResponse{}, clientError("pluginID and surfaceID are required")
	}
	if h.pluginSuppressed(plugin.ID(pluginID)) {
		return pluginsurface.QueryResponse{}, clientError("plugin unavailable")
	}
	if isAppStoreSurfaceScope(scope) {
		official, prov, trust, sens := h.pluginSurfaceStanding(pluginID)
		if !isAppStoreSafeSurface(pluginID, official, prov, trust, sens) {
			return pluginsurface.QueryResponse{}, clientError("plugin surface unavailable")
		}
	}
	profileName, isOwner := h.callerPrivilege(ctx, scope)
	allowAdmin := allowAdminPluginSurface(scope)

	queryReq := pluginsurface.SanitizeQueryRequest(pluginsurface.QueryRequest{
		SurfaceID: surfaceID,
		Query:     trimmedVariable(req, "query"),
		Filter:    trimmedVariable(req, "filter"),
		MediaID:   trimmedVariable(req, "mediaID"),
		EntityID:  trimmedVariable(req, "entityID"),
		Limit:     boundedIntVar(req, "limit", 25, pluginsurface.MaxSurfaceItems),
		Caller: pluginsurface.CallerContext{
			ProfileID:   string(scope.ProfileID),
			ProfileName: profileName,
			IsOwner:     isOwner && allowAdmin,
			IsAdmin:     allowAdmin,
			Locale:      trimmedVariable(req, "locale"),
		},
	})
	resp, err := h.pluginSurfaceService.QueryPluginSurface(ctx, pluginID, queryReq, allowAdmin)
	if err != nil {
		return pluginsurface.QueryResponse{}, mapPluginSurfaceError(err)
	}
	return resp, nil
}

func (h *Handler) invokePluginSurfaceAction(ctx context.Context, scope auth.Scope, req request) (pluginsurface.ActionResponse, error) {
	if h.pluginSurfaceService == nil {
		return pluginsurface.ActionResponse{}, clientError("plugin surfaces unavailable")
	}
	pluginID := pluginIDVariable(req)
	surfaceID := trimmedVariable(req, "surfaceID")
	actionID := trimmedVariable(req, "actionID")
	if pluginID == "" || surfaceID == "" || actionID == "" {
		return pluginsurface.ActionResponse{}, clientError("pluginID, surfaceID, and actionID are required")
	}
	if h.pluginSuppressed(plugin.ID(pluginID)) {
		return pluginsurface.ActionResponse{}, clientError("plugin unavailable")
	}
	if isAppStoreSurfaceScope(scope) {
		official, prov, trust, sens := h.pluginSurfaceStanding(pluginID)
		if !isAppStoreSafeSurface(pluginID, official, prov, trust, sens) {
			return pluginsurface.ActionResponse{}, clientError("plugin surface unavailable")
		}
	}
	var payloadRaw json.RawMessage
	rawPayload, exists := req.Variables["payload"]
	if !exists || rawPayload == nil {
		rawPayload, exists = req.Variables["params"]
	}
	if exists && rawPayload != nil {
		encoded, err := json.Marshal(rawPayload)
		if err != nil {
			return pluginsurface.ActionResponse{}, clientError("invalid payload")
		}
		payloadRaw = encoded
	}
	if itemID := trimmedVariable(req, "itemID"); itemID != "" {
		if len(payloadRaw) == 0 {
			encoded, err := json.Marshal(map[string]any{"itemID": itemID})
			if err != nil {
				return pluginsurface.ActionResponse{}, clientError("invalid payload")
			}
			payloadRaw = encoded
		} else {
			var obj map[string]any
			if err := json.Unmarshal(payloadRaw, &obj); err == nil && obj != nil {
				if _, hasItem := obj["itemID"]; !hasItem {
					obj["itemID"] = itemID
					if encoded, err := json.Marshal(obj); err == nil {
						payloadRaw = encoded
					}
				}
			}
		}
	}
	note := trimmedVariable(req, "note")
	if err := pluginsurface.ValidateActionInput(surfaceID, actionID, payloadRaw, note); err != nil {
		return pluginsurface.ActionResponse{}, clientError(err.Error())
	}

	profileName, isOwner := h.callerPrivilege(ctx, scope)
	allowAdmin := allowAdminPluginSurface(scope)
	actionReq := pluginsurface.SanitizeActionRequest(pluginsurface.ActionRequest{
		SurfaceID: surfaceID,
		ActionID:  actionID,
		MediaID:   trimmedVariable(req, "mediaID"),
		EntityID:  trimmedVariable(req, "entityID"),
		Payload:   payloadRaw,
		Note:      note,
		Caller: pluginsurface.CallerContext{
			ProfileID:   string(scope.ProfileID),
			ProfileName: profileName,
			IsOwner:     isOwner && allowAdmin,
			IsAdmin:     allowAdmin,
			Locale:      trimmedVariable(req, "locale"),
		},
	})
	resp, err := h.pluginSurfaceService.InvokePluginSurfaceAction(ctx, pluginID, actionReq, allowAdmin)
	if err != nil {
		return pluginsurface.ActionResponse{}, mapPluginSurfaceError(err)
	}
	return resp, nil
}

func allowAdminPluginSurface(scope auth.Scope) bool {
	return scope.Admin && scope.DeviceRole == store.DeviceRoleManager && !scope.IsPlayerBound()
}

func mapPluginSurfaceError(err error) error {
	switch {
	case errors.Is(err, pluginsurface.ErrInvalidInput):
		return clientError(err.Error())
	case errors.Is(err, integrationhost.ErrPermissionDenied):
		return clientError("forbidden")
	case errors.Is(err, integrationhost.ErrSurfaceUnavailable), errors.Is(err, integrationhost.ErrPluginDeactivated):
		return clientError("plugin surface unavailable")
	default:
		return err
	}
}
