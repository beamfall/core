package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/integrationhost"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/plugin/wasmrt"
	scanpkg "github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/webhook"
	sdk "github.com/beamfall/plugin-sdk"
)

func initWASMHost(
	ctx context.Context,
	inventory *plugin.Inventory,
	activePlugins *plugin.Registry,
	st *store.Store,
	bus *plugin.ConfigChangeBus,
	logger *slog.Logger,
) (*wasmrt.Host, func(), error) {
	if inventory == nil || activePlugins == nil {
		return nil, nil, nil
	}
	modules, err := inventory.ActiveWASMModules()
	if err != nil {
		return nil, nil, err
	}
	enabled := make([]plugin.ActiveWASMModule, 0, len(modules))
	for _, mod := range modules {
		if _, ok := activePlugins.Bundle(mod.Bundle.ID); ok {
			enabled = append(enabled, mod)
		}
	}
	if len(enabled) == 0 {
		return nil, nil, nil
	}
	if logger == nil {
		logger = slog.Default()
	}

	host, err := wasmrt.NewHost(ctx, wasmrt.HostOptions{
		Logger: logger,
		ConfigLookup: func(callCtx context.Context, pluginID sdk.ID, libraryID string) (map[string]string, error) {
			bundle, ok := activePlugins.Bundle(pluginID)
			if !ok {
				return nil, nil
			}
			if libraryID == "" {
				libraryID = wasmrt.LibraryIDFromContext(callCtx)
			}
			profileID := wasmrt.ProfileIDFromContext(callCtx)
			srvVals, libVals, profVals, err := st.EffectivePluginConfigValues(callCtx, string(pluginID), libraryID, profileID)
			if err != nil {
				return nil, err
			}
			scope := plugin.ConfigScopeServer
			if profileID != "" {
				scope = plugin.ConfigScopeProfile
			} else if libraryID != "" {
				scope = plugin.ConfigScopeLibrary
			}
			resolved := plugin.ResolveEffectiveConfig(bundle.ConfigFields, srvVals, libVals, profVals, scope)
			out := make(map[string]string, len(resolved))
			for _, field := range resolved {
				if field.EffectiveValue != "" {
					out[field.Spec.Name] = field.EffectiveValue
				}
			}
			return out, nil
		},
	})
	if err != nil {
		return nil, nil, err
	}
	for _, mod := range enabled {
		if err := host.LoadModule(ctx, mod.Bundle.ID, mod.Manifest, mod.WasmBytes); err != nil {
			_ = host.Close(context.Background())
			return nil, nil, err
		}
	}
	unsub := bus.Subscribe(func(evt plugin.ConfigChangeEvent) {
		if _, ok := host.ManifestFor(evt.PluginID); ok {
			logger.Debug("WASM addon config updated",
				"plugin", evt.PluginID,
				"scope", evt.Scope,
				"scopeID", evt.ScopeID,
			)
		}
	})
	return host, unsub, nil
}

type wasmScanParser struct {
	host     *wasmrt.Host
	pluginID sdk.ID
	logger   *slog.Logger
}

func (p *wasmScanParser) Parse(path string, probe scanpkg.ParseProbe) (sdk.ParsedMedia, bool) {
	parsed, matched, err := p.host.ParseFilename(context.Background(), p.pluginID, "", path, probe)
	if err != nil {
		if p.logger != nil {
			p.logger.Warn("WASM parser invocation failed", "plugin", p.pluginID, "error", err)
		}
		return sdk.ParsedMedia{}, false
	}
	return parsed, matched
}

func mergeWASMScanParsers(
	parsers map[string]scanpkg.FilenameParser,
	host *wasmrt.Host,
	logger *slog.Logger,
) map[string]scanpkg.FilenameParser {
	if host == nil {
		return parsers
	}
	for _, id := range host.LoadedIDs() {
		if !host.HasCapability(id, "parser") {
			continue
		}
		key := string(id)
		if parsers == nil {
			parsers = map[string]scanpkg.FilenameParser{}
		}
		if _, exists := parsers[key]; exists {
			continue
		}
		parsers[key] = &wasmScanParser{host: host, pluginID: id, logger: logger}
	}
	return parsers
}

type wasmMatchScorer struct {
	host     *wasmrt.Host
	pluginID sdk.ID
	logger   *slog.Logger
}

func (s *wasmMatchScorer) Score(candidate plugin.Candidate, parsed plugin.ParsedMedia) float64 {
	score, err := s.host.ScoreCandidate(context.Background(), s.pluginID, "", candidate, parsed)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("WASM match scorer failed", "plugin", s.pluginID, "error", err)
		}
		return 0
	}
	return score
}

func registerWASMIdentifyScorers(service *identify.Service, host *wasmrt.Host, logger *slog.Logger) {
	if service == nil || host == nil {
		return
	}
	const defaultWASMThreshold = 0.8
	for _, id := range host.LoadedIDs() {
		if !host.HasCapability(id, "scorer") {
			continue
		}
		threshold := defaultWASMThreshold
		if manifest, ok := host.ManifestFor(id); ok && manifest.ScorerThreshold > 0 {
			threshold = manifest.ScorerThreshold
		}
		service.RegisterScorer(string(id), &wasmMatchScorer{
			host:     host,
			pluginID: id,
			logger:   logger,
		}, threshold)
	}
}

type wasmWebhookFormatter struct {
	host     *wasmrt.Host
	pluginID sdk.ID
	format   webhook.Format
}

func wasmWebhookFormatSlug(id sdk.ID) webhook.Format {
	raw := "wasm-" + strings.ToLower(string(id))
	var b strings.Builder
	for i := 0; i < len(raw) && b.Len() < 32; i++ {
		c := raw[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || (c == '-' && b.Len() > 0) {
			b.WriteByte(c)
		}
	}
	slug := strings.TrimRight(b.String(), "-")
	if slug == "" {
		return webhook.Format("wasm-addon")
	}
	return webhook.Format(slug)
}

func (w *wasmWebhookFormatter) Format() webhook.Format {
	return w.format
}

func (w *wasmWebhookFormatter) Render(ep webhook.Endpoint, n webhook.Notification) (webhook.RenderedRequest, error) {
	ctx := context.Background()
	if n.AggregateType == "library" && n.AggregateID != "" {
		ctx = wasmrt.WithLibraryID(ctx, n.AggregateID)
	}
	resp, err := w.host.FormatWebhook(ctx, w.pluginID, wasmrt.FormatWebhookRequest{
		Event: n.Kind,
		Title: n.Title,
		Payload: map[string]any{
			"id":            n.ID,
			"aggregateType": n.AggregateType,
			"aggregateID":   n.AggregateID,
			"mediaID":       n.MediaID,
			"mediaClass":    n.MediaClass,
			"year":          n.Year,
			"profileName":   n.ProfileName,
			"deviceName":    n.DeviceName,
		},
	})
	if err != nil {
		return webhook.RenderedRequest{}, err
	}
	headers := map[string]string{}
	for k, v := range resp.Headers {
		headers[k] = v
	}
	contentType := strings.TrimSpace(resp.ContentType)
	if contentType == "" {
		contentType = "application/json"
	}
	headers["Content-Type"] = contentType
	return webhook.RenderedRequest{
		Method:  http.MethodPost,
		URL:     ep.URL, // Always pin delivery to the owner-configured endpoint URL.
		Headers: headers,
		Body:    []byte(resp.Body),
	}, nil
}

func wasmWebhookFormatters(host *wasmrt.Host) []webhook.Formatter {
	if host == nil {
		return nil
	}
	var out []webhook.Formatter
	for _, id := range host.LoadedIDs() {
		if !host.HasCapability(id, "webhook") {
			continue
		}
		out = append(out, &wasmWebhookFormatter{
			host:     host,
			pluginID: id,
			format:   wasmWebhookFormatSlug(id),
		})
	}
	return out
}

type compositeActionRunner struct {
	wasm     *wasmrt.Host
	fallback integrationhost.ActionRunner
	logger   *slog.Logger
}

func (r *compositeActionRunner) HasWASMActionProvider(pluginID string) bool {
	return r != nil && r.wasm != nil && r.wasm.HasCapability(sdk.ID(pluginID), "action")
}

func (r *compositeActionRunner) RunAction(ctx context.Context, pluginID, actionID string) error {
	return r.RunActionWithInputs(ctx, pluginID, actionID, nil)
}

func (r *compositeActionRunner) RunActionWithInputs(ctx context.Context, pluginID, actionID string, inputs map[string]string) error {
	if r.wasm != nil && r.wasm.HasCapability(sdk.ID(pluginID), "action") {
		resp, err := r.wasm.RunAction(ctx, sdk.ID(pluginID), actionID, inputs)
		if err == nil && r.logger != nil {
			if summary := strings.TrimSpace(resp.Summary); summary != "" {
				r.logger.InfoContext(ctx, "WASM plugin action completed",
					"plugin", pluginID,
					"action", actionID,
					"summary", summary,
				)
			}
		}
		return err
	}
	if r.fallback == nil {
		return errors.New("plugin action runner unavailable")
	}
	if withInputs, ok := r.fallback.(integrationhost.ActionInputRunner); ok {
		return withInputs.RunActionWithInputs(ctx, pluginID, actionID, inputs)
	}
	return r.fallback.RunAction(ctx, pluginID, actionID)
}
