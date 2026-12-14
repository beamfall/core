package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/reveal"
	"github.com/beamfall/core/internal/store"
)

const prewarmConfigPattern = "/api/console/prewarm-config"

type prewarmConfigStore interface {
	PrewarmConfig(ctx context.Context) (store.PrewarmConfig, error)
	SetPrewarmConfig(ctx context.Context, cfg store.PrewarmConfig) (store.PrewarmConfig, error)
}

// WithPrewarmEnvMode records an optional bootstrap BEAMFALL_PREWARM_MODE
// override on the Server so Console policy reads can surface it.
func WithPrewarmEnvMode(mode string) Option {
	return func(s *Server) { s.prewarmEnvMode = mode }
}

func (s *Server) registerPrewarmConfigRoutes() {
	s.handle(http.MethodGet, prewarmConfigPattern, reveal.ContentJSON, s.getPrewarmConfig)
	s.handle(http.MethodPut, prewarmConfigPattern, reveal.ContentJSON, s.putPrewarmConfig)
}

type prewarmConfigPayload struct {
	Mode        string            `json:"mode"`
	PluginModes map[string]string `json:"pluginModes"`
	EnvOverride string            `json:"envOverride,omitempty"`
}

func (s *Server) requireConsolePrewarmAdmin(w http.ResponseWriter, r *http.Request) (prewarmConfigStore, bool) {
	if r.Method != http.MethodGet && r.Header.Get(auth.CSRFHeader) == "" {
		writeError(w, r, http.StatusForbidden, "missing CSRF header")
		return nil, false
	}
	scope, err := s.auth.ScopeFromRequest(r.Context(), r)
	if err != nil {
		writeScopeError(w, r, err, "invalid session")
		return nil, false
	}
	if scope.SessionID == "" ||
		scope.APITokenID != "" ||
		scope.APIKeyID != "" ||
		scope.IntegrationKeyID != "" ||
		scope.SessionKind == store.SessionKindIntegration ||
		scope.DeviceRole != store.DeviceRoleManager ||
		!scope.Admin {
		writeError(w, r, http.StatusForbidden, "admin manager session required")
		return nil, false
	}
	if s.prewarmConfigs == nil {
		writeError(w, r, http.StatusServiceUnavailable, "prewarm config unavailable")
		return nil, false
	}
	return s.prewarmConfigs, true
}

func (s *Server) getPrewarmConfig(w http.ResponseWriter, r *http.Request) {
	cfgStore, ok := s.requireConsolePrewarmAdmin(w, r)
	if !ok {
		return
	}
	cfg, err := cfgStore.PrewarmConfig(r.Context())
	if err != nil {
		writeErrorCause(w, r, http.StatusInternalServerError, "could not read prewarm config", err)
		return
	}
	writeJSON(w, http.StatusOK, s.prewarmConfigResponse(cfg))
}

func (s *Server) putPrewarmConfig(w http.ResponseWriter, r *http.Request) {
	defer func() { _ = r.Body.Close() }()
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBody)

	cfgStore, ok := s.requireConsolePrewarmAdmin(w, r)
	if !ok {
		return
	}
	if !requireJSONContentType(w, r) {
		return
	}
	var req struct {
		Mode        string            `json:"mode"`
		PluginModes map[string]string `json:"pluginModes"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeDecodeError(w, r, err)
		return
	}
	updated, err := cfgStore.SetPrewarmConfig(r.Context(), store.PrewarmConfig{
		Mode:        req.Mode,
		PluginModes: req.PluginModes,
	})
	if err != nil {
		var verr store.ValidationError
		if errors.As(err, &verr) {
			writeError(w, r, http.StatusBadRequest, string(verr))
			return
		}
		writeErrorCause(w, r, http.StatusInternalServerError, "could not save prewarm config", err)
		return
	}
	writeJSON(w, http.StatusOK, s.prewarmConfigResponse(updated))
}

func (s *Server) prewarmConfigResponse(cfg store.PrewarmConfig) prewarmConfigPayload {
	pluginModes := cfg.PluginModes
	if pluginModes == nil {
		pluginModes = map[string]string{}
	}
	return prewarmConfigPayload{
		Mode:        cfg.Mode,
		PluginModes: pluginModes,
		EnvOverride: s.prewarmEnvMode,
	}
}
