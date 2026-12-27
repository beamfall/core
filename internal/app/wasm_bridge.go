package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/integrationhost"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/plugin/wasmrt"
	"github.com/beamfall/core/internal/pluginsurface"
	scanpkg "github.com/beamfall/core/internal/scan"
	schedulepkg "github.com/beamfall/core/internal/schedule"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/subtitlesearch"
	"github.com/beamfall/core/internal/webhook"
	sdk "github.com/beamfall/plugin-sdk"
)

// WASMScheduledTaskJobKind is the durable background job kind registered for
// scheduled tasks declared by WASM addons.
const WASMScheduledTaskJobKind store.JobKind = "plugin.wasm.task"

// wasmBridgeDeps holds late-bound composition-root seams attached to the WASM
// runtime after earlier startup steps complete.
type wasmBridgeDeps struct {
	mu                  sync.RWMutex
	host                *wasmrt.Host
	lifecycle           *integrationhost.Lifecycle
	outbound            *integrationhost.HardenedOutboundProxy
	artwork             integrationhost.ArtworkWriter
	extBroker           integrationhost.ExtensionBroker
	bundles             map[sdk.ID]plugin.Bundle
	loopGuard           *wasmEventLoopGuard
	hasEventSubscribers func(string) bool
}

func (d *wasmBridgeDeps) eventLoopGuard() *wasmEventLoopGuard {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.loopGuard == nil {
		d.loopGuard = newWASMEventLoopGuard()
	}
	return d.loopGuard
}

func newWASMBridgeDeps(activePlugins *plugin.Registry) *wasmBridgeDeps {
	bundles := make(map[sdk.ID]plugin.Bundle)
	if activePlugins != nil {
		for _, id := range activePlugins.IDs() {
			if b, ok := activePlugins.Bundle(id); ok {
				bundles[id] = b
			}
		}
	}
	return &wasmBridgeDeps{bundles: bundles}
}

func (d *wasmBridgeDeps) setHost(h *wasmrt.Host) {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.host = h
	d.mu.Unlock()
}

func (d *wasmBridgeDeps) getHost() *wasmrt.Host {
	if d == nil {
		return nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.host
}

func (d *wasmBridgeDeps) setLifecycle(lc *integrationhost.Lifecycle) {
	if d == nil || lc == nil {
		return
	}
	d.mu.Lock()
	d.lifecycle = lc
	d.outbound = integrationhost.NewHardenedOutboundProxy(lc)
	d.mu.Unlock()
}

func (d *wasmBridgeDeps) getLifecycle() *integrationhost.Lifecycle {
	if d == nil {
		return nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.lifecycle
}

func (d *wasmBridgeDeps) getOutbound() *integrationhost.HardenedOutboundProxy {
	if d == nil {
		return nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.outbound
}

func (d *wasmBridgeDeps) setArtwork(w integrationhost.ArtworkWriter) {
	if d == nil || w == nil {
		return
	}
	d.mu.Lock()
	d.artwork = w
	d.mu.Unlock()
}

func (d *wasmBridgeDeps) getArtwork() integrationhost.ArtworkWriter {
	if d == nil {
		return nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.artwork
}

func (d *wasmBridgeDeps) setExtensionBroker(b integrationhost.ExtensionBroker) {
	if d == nil || b == nil {
		return
	}
	d.mu.Lock()
	d.extBroker = b
	d.mu.Unlock()
}

func (d *wasmBridgeDeps) getExtensionBroker() integrationhost.ExtensionBroker {
	if d == nil {
		return nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.extBroker
}

func (d *wasmBridgeDeps) syncBundles(modules []plugin.ActiveWASMModule) {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.bundles == nil {
		d.bundles = make(map[sdk.ID]plugin.Bundle)
	}
	for _, mod := range modules {
		d.bundles[mod.Bundle.ID] = mod.Bundle
	}
	d.mu.Unlock()
}

func (d *wasmBridgeDeps) bundleFor(id sdk.ID) (plugin.Bundle, bool) {
	if d == nil {
		return plugin.Bundle{}, false
	}
	d.mu.RLock()
	b, ok := d.bundles[id]
	d.mu.RUnlock()
	return b, ok
}

func initWASMHost(
	ctx context.Context,
	inventory *plugin.Inventory,
	activePlugins *plugin.Registry,
	st *store.Store,
	secrets secretFiles,
	bus *plugin.ConfigChangeBus,
	logger *slog.Logger,
) (*wasmrt.Host, *wasmBridgeDeps, func(), error) {
	if inventory == nil || activePlugins == nil {
		return nil, nil, nil, nil
	}
	modules, err := inventory.ActiveWASMModules()
	if err != nil {
		return nil, nil, nil, err
	}
	enabled := make([]plugin.ActiveWASMModule, 0, len(modules))
	for _, mod := range modules {
		if _, ok := activePlugins.Bundle(mod.Bundle.ID); ok {
			enabled = append(enabled, mod)
		}
	}
	if logger == nil {
		logger = slog.Default()
	}

	deps := newWASMBridgeDeps(activePlugins)
	deps.syncBundles(enabled)

	host, err := wasmrt.NewHost(ctx, wasmrt.HostOptions{
		Logger: logger,
		ConfigLookup: func(callCtx context.Context, pluginID sdk.ID, libraryID string) (map[string]string, error) {
			bundle, ok := deps.bundleFor(pluginID)
			if !ok {
				bundle, ok = activePlugins.Bundle(pluginID)
			}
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
		OutboundHTTP:     wasmOutboundAdapter{deps: deps, st: st},
		Secrets:          wasmSecretAdapter{secrets: secrets, st: st},
		State:            wasmStateAdapter{store: integrationStateStore{st: st}},
		ExternalIDLookup: wasmExternalIDLookupAdapter{st: st},
		Catalog:          &wasmCatalogAdapter{st: st, deps: deps},
		Playback:         &wasmPlaybackAdapter{st: st},
		Extensions:       compositeExtensionBroker{deps: deps},
	})
	if err != nil {
		return nil, nil, nil, err
	}
	deps.setHost(host)

	for _, mod := range enabled {
		if err := host.LoadModule(ctx, mod.Bundle.ID, mod.Manifest, mod.WasmBytes); err != nil {
			_ = host.Close(context.Background())
			return nil, nil, nil, err
		}
	}
	var unsub func()
	if bus != nil {
		unsub = bus.Subscribe(func(evt plugin.ConfigChangeEvent) {
			if _, ok := host.ManifestFor(evt.PluginID); ok {
				logger.Debug("WASM addon config updated",
					"plugin", evt.PluginID,
					"scope", evt.Scope,
					"scopeID", evt.ScopeID,
				)
			}
		})
	}
	return host, deps, unsub, nil
}

func registerWASMOutboundDeclarations(ctx context.Context, host *wasmrt.Host, lifecycle *integrationhost.Lifecycle, logger *slog.Logger) {
	if host == nil || lifecycle == nil {
		return
	}
	for _, id := range host.LoadedIDs() {
		manifest, ok := host.ManifestFor(id)
		if !ok || len(manifest.Outbound) == 0 {
			continue
		}
		if err := lifecycle.RegisterOutboundDeclaration(ctx, plugin.OutboundDeclaration{
			PluginID: id,
			Origins:  manifest.Outbound,
		}); err != nil && logger != nil {
			logger.WarnContext(ctx, "WASM addon outbound declaration registration failed",
				"plugin", id,
				"error", err,
			)
		}
	}
}

// --- Hostcall adapters (outbound, secrets, state, external IDs, extensions, catalog, playback) ---

type wasmOutboundAdapter struct {
	deps *wasmBridgeDeps
	st   *store.Store
}

// CheckOutbound verifies that rawURL targets an operator-approved outbound
// origin BEFORE any plugin-scoped secret is resolved on the host.
func (a wasmOutboundAdapter) CheckOutbound(ctx context.Context, pluginID, rawURL string) error {
	lc := a.deps.getLifecycle()
	if lc == nil {
		return fmt.Errorf("%w: outbound policy unavailable", integrationhost.ErrPermissionDenied)
	}
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return errors.New("wasm outbound: invalid URL")
	}
	policy, ok, err := lc.OutboundPolicy(ctx, pluginID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: no outbound policy for %q", integrationhost.ErrPermissionDenied, pluginID)
	}
	origin := parsed.Scheme + "://" + parsed.Host
	if norm, normErr := plugin.NormalizeOutboundOrigin(origin); normErr == nil && policy.Allows(norm) {
		return nil
	}
	if localNorm, localErr := plugin.NormalizeLocalOutboundOrigin(origin); localErr == nil && policy.AllowsLocal(localNorm) {
		return nil
	}
	return fmt.Errorf("%w: outbound origin not approved", integrationhost.ErrPermissionDenied)
}

func (a wasmOutboundAdapter) RequestOutbound(ctx context.Context, pluginID string, call wasmrt.WASMOutboundRequest) (wasmrt.WASMOutboundResponse, error) {
	proxy := a.deps.getOutbound()
	if proxy == nil {
		return wasmrt.WASMOutboundResponse{}, fmt.Errorf("%w: outbound proxy unavailable", integrationhost.ErrPermissionDenied)
	}
	if a.st != nil {
		if err := a.st.AppendActivity(ctx, store.ActivityEntry{
			Action:     store.ActivityPluginOutboundRequest,
			OccurredAt: time.Now().UTC(),
			TargetType: "plugin",
			TargetID:   pluginID,
		}); err != nil {
			return wasmrt.WASMOutboundResponse{}, err
		}
	}
	resp, err := proxy.RequestOutbound(ctx, pluginID, integrationhost.OutboundRequest{
		Method: call.Method,
		URL:    call.URL,
		Header: call.Headers,
		Body:   call.Body,
	})
	if err != nil {
		return wasmrt.WASMOutboundResponse{}, err
	}
	return wasmrt.WASMOutboundResponse{
		StatusCode: resp.StatusCode,
		Headers:    resp.Header,
		Body:       resp.Body,
	}, nil
}

type wasmSecretAdapter struct {
	secrets secretFiles
	st      *store.Store
}

func (a wasmSecretAdapter) AuthorizeSecret(ctx context.Context, pluginID sdk.ID) error {
	if a.st == nil {
		return fmt.Errorf("%w: store unavailable", integrationhost.ErrPermissionDenied)
	}
	pid := string(pluginID)
	active, err := a.st.PluginActivation(ctx, pid)
	if err != nil {
		return err
	}
	if !active {
		return fmt.Errorf("%w: plugin %s deactivated", integrationhost.ErrPluginDeactivated, pid)
	}
	grants, err := a.st.PluginGrants(ctx, pid)
	if err != nil {
		return err
	}
	for _, g := range grants {
		if g.Kind == integrationhost.PermPluginSecret && g.Approved {
			return nil
		}
	}
	return fmt.Errorf("%w: grant %q not approved for %s", integrationhost.ErrPermissionDenied, integrationhost.PermPluginSecret, pid)
}

func (a wasmSecretAdapter) ResolveSecret(ctx context.Context, pluginID sdk.ID, ref string) (string, error) {
	if err := a.AuthorizeSecret(ctx, pluginID); err != nil {
		return "", err
	}
	scoped := plugin.ScopedCredentialRef(pluginID, ref)
	if scoped == "" {
		return "", fmt.Errorf("%w: invalid plugin credential ref", integrationhost.ErrPermissionDenied)
	}
	return a.secrets.Secret(scoped)
}

type wasmStateAdapter struct {
	store integrationStateStore
}

func (a wasmStateAdapter) GetPluginState(ctx context.Context, pluginID, key string) (pluginsurface.StateEntry, bool, error) {
	return a.store.GetPluginWorkerState(ctx, pluginID, key)
}

func (a wasmStateAdapter) PutPluginState(ctx context.Context, pluginID, key string, value json.RawMessage) (pluginsurface.StateEntry, error) {
	now := time.Now().UTC()
	if err := a.store.PutPluginWorkerState(ctx, pluginID, key, value, now); err != nil {
		return pluginsurface.StateEntry{}, err
	}
	return pluginsurface.StateEntry{
		Key:       key,
		Value:     append(json.RawMessage(nil), value...),
		UpdatedAt: now,
	}, nil
}

func (a wasmStateAdapter) DeletePluginState(ctx context.Context, pluginID, key string) error {
	return a.store.DeletePluginWorkerState(ctx, pluginID, key)
}

func (a wasmStateAdapter) ListPluginState(ctx context.Context, pluginID, prefix string, limit int) ([]pluginsurface.StateEntry, error) {
	return a.store.ListPluginWorkerState(ctx, pluginID, prefix, limit)
}

type wasmExternalIDLookupAdapter struct {
	st *store.Store
}

func (a wasmExternalIDLookupAdapter) LookupExternalIDs(ctx context.Context, pluginID sdk.ID, profileID string, queries []pluginsurface.ExternalIDQuery) (map[string]string, error) {
	if a.st == nil {
		return nil, fmt.Errorf("%w: store unavailable", integrationhost.ErrPermissionDenied)
	}
	pid := store.ProfileID(strings.TrimSpace(profileID))
	if pid == "" {
		return nil, fmt.Errorf("%w: catalog lookup requires profile scope", integrationhost.ErrPermissionDenied)
	}
	grantFilter, boundProfile, err := resolveWASMGrantScope(ctx, a.st, pluginID, integrationhost.PermReadCatalog)
	if err != nil {
		return nil, err
	}
	if boundProfile != "" && boundProfile != pid {
		return nil, fmt.Errorf("%w: read-catalog grant is bound to a different profile", integrationhost.ErrPermissionDenied)
	}
	profileFilter, err := profileUnrevealedFilter(ctx, a.st, string(pid))
	if err != nil {
		return nil, err
	}
	effectiveFilter := intersectLibraryFilters(grantFilter, profileFilter)
	effectiveFilter.ViewerProfileID = pid
	if err := auditWASMOp(ctx, a.st, store.ActivityPluginCatalogRead, pluginID, pid, ""); err != nil {
		return nil, err
	}
	if len(queries) == 0 {
		return map[string]string{}, nil
	}
	return integrationExternalIDLookup(a).LookupExternalIDs(ctx, effectiveFilter, queries)
}

func mergeCertificationConstraints(a, b []store.CertificationConstraint) []store.CertificationConstraint {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	out := make([]store.CertificationConstraint, 0, len(a)+len(b))
	out = append(out, a...)
	out = append(out, b...)
	return out
}

func intersectGrantedMediaIDs(a, b store.LibraryFilter) []store.MediaID {
	if len(a.GrantedMediaIDs) > 0 && len(b.GrantedMediaIDs) > 0 {
		haveA := make(map[store.MediaID]bool, len(a.GrantedMediaIDs))
		for _, id := range a.GrantedMediaIDs {
			haveA[id] = true
		}
		var out []store.MediaID
		for _, id := range b.GrantedMediaIDs {
			if haveA[id] {
				out = append(out, id)
			}
		}
		return out
	}
	if b.ViewerProfileID != "" {
		return slices.Clone(b.GrantedMediaIDs)
	}
	return slices.Clone(a.GrantedMediaIDs)
}

func intersectLibraryFilters(a, b store.LibraryFilter) store.LibraryFilter {
	certs := mergeCertificationConstraints(a.Certification, b.Certification)
	grants := intersectGrantedMediaIDs(a, b)
	if a.AllLibraries && b.AllLibraries {
		return store.LibraryFilter{
			AllLibraries:    true,
			Revealed:        false,
			Certification:   certs,
			GrantedMediaIDs: grants,
		}
	}
	if a.AllLibraries {
		out := append([]store.LibraryID(nil), b.AllowedIDs...)
		sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
		return store.LibraryFilter{
			AllowedIDs:      out,
			Revealed:        false,
			Certification:   certs,
			GrantedMediaIDs: grants,
		}
	}
	if b.AllLibraries {
		out := append([]store.LibraryID(nil), a.AllowedIDs...)
		sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
		return store.LibraryFilter{
			AllowedIDs:      out,
			Revealed:        false,
			Certification:   certs,
			GrantedMediaIDs: grants,
		}
	}
	allowedA := make(map[store.LibraryID]bool, len(a.AllowedIDs))
	for _, id := range a.AllowedIDs {
		allowedA[id] = true
	}
	seen := make(map[store.LibraryID]bool)
	var out []store.LibraryID
	for _, id := range b.AllowedIDs {
		if allowedA[id] && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return store.LibraryFilter{
		AllowedIDs:      out,
		Revealed:        false,
		Certification:   certs,
		GrantedMediaIDs: grants,
	}
}

func profileUnrevealedFilter(ctx context.Context, st *store.Store, profileID string) (store.LibraryFilter, error) {
	if st == nil {
		return store.LibraryFilter{}, errors.New("store unavailable")
	}
	pid := store.ProfileID(strings.TrimSpace(profileID))
	if pid == "" {
		return store.LibraryFilter{AllLibraries: true, Revealed: false}, nil
	}
	profile, err := st.Profile(ctx, pid)
	if err != nil {
		return store.LibraryFilter{}, err
	}
	if profile.Disabled {
		return store.LibraryFilter{}, store.ErrProfileDisabled
	}
	var grantedIDs []store.MediaID
	if profile.Kind == store.ProfileManaged {
		grantedIDs, _ = st.GrantedMediaIDsForProfile(ctx, profile.ID)
	}
	return store.LibraryFilter{
		AllowedIDs:      profile.Library,
		Revealed:        false,
		Certification:   st.CertificationConstraints(profile.CertificationCeilings),
		GrantedMediaIDs: grantedIDs,
		ViewerProfileID: profile.ID,
	}, nil
}

type compositeExtensionBroker struct {
	deps *wasmBridgeDeps
}

func (b compositeExtensionBroker) ListExtensions(ctx context.Context, parentPluginID string) ([]wasmrt.WASMExtensionBinding, error) {
	var out []wasmrt.WASMExtensionBinding
	seen := make(map[string]bool)
	if host := b.deps.getHost(); host != nil {
		for _, item := range host.ListWASMExtensionBindings(parentPluginID) {
			key := item.ExtensionPointID + "\x00" + item.ChildPluginID
			if !seen[key] {
				seen[key] = true
				out = append(out, item)
			}
		}
	}
	if broker := b.deps.getExtensionBroker(); broker != nil {
		workerBindings, err := broker.ListExtensions(ctx, parentPluginID)
		if err != nil {
			return nil, err
		}
		for _, item := range workerBindings {
			key := item.ExtensionPointID + "\x00" + item.ChildPluginID
			if !seen[key] {
				seen[key] = true
				out = append(out, wasmrt.WASMExtensionBinding{
					ParentPluginID:   item.ParentPluginID,
					ExtensionPointID: item.ExtensionPointID,
					ChildPluginID:    item.ChildPluginID,
					Interface:        item.Interface,
					InterfaceVersion: item.InterfaceVersion,
				})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ExtensionPointID != out[j].ExtensionPointID {
			return out[i].ExtensionPointID < out[j].ExtensionPointID
		}
		return out[i].ChildPluginID < out[j].ChildPluginID
	})
	return out, nil
}

func (b compositeExtensionBroker) InvokeExtension(ctx context.Context, req wasmrt.WASMExtensionInvokeRequest) (wasmrt.WASMExtensionInvokeResponse, error) {
	if host := b.deps.getHost(); host != nil && host.HasCapability(sdk.ID(req.ChildPluginID), "extension") {
		return host.InvokeWASMExtension(ctx, req)
	}
	if broker := b.deps.getExtensionBroker(); broker != nil {
		start := time.Now()
		resp, err := broker.InvokeExtension(ctx, integrationhost.ExtensionInvokeRequest{
			ParentPluginID:   req.ParentPluginID,
			ExtensionPointID: req.ExtensionPointID,
			ChildPluginID:    req.ChildPluginID,
			Payload:          req.Input,
		})
		if err != nil {
			return wasmrt.WASMExtensionInvokeResponse{
				OK:         false,
				Error:      err.Error(),
				DurationMS: time.Since(start).Milliseconds(),
			}, err
		}
		return wasmrt.WASMExtensionInvokeResponse{
			OK:           true,
			Output:       resp.Payload,
			DurationMS:   time.Since(start).Milliseconds(),
			CapabilityOK: true,
		}, nil
	}
	return wasmrt.WASMExtensionInvokeResponse{}, integrationhost.ErrExtensionUnavailable
}

func (m *integrationManager) wasmExtensionBroker() integrationhost.ExtensionBroker {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	b := m.deps.Extensions
	m.mu.Unlock()
	if b != nil {
		return b
	}
	for _, w := range m.workers {
		if w == nil {
			continue
		}
		w.mu.Lock()
		wb := w.deps.Extensions
		w.mu.Unlock()
		if wb != nil {
			return wb
		}
	}
	return nil
}

// --- Catalog & Playback bridges (strictly grant-checked, Reveal-filtered, audited) ---

type wasmCatalogAdapter struct {
	st   *store.Store
	deps *wasmBridgeDeps
}

func resolveWASMGrantScope(ctx context.Context, st *store.Store, pluginID sdk.ID, kinds ...string) (store.LibraryFilter, store.ProfileID, error) {
	if st == nil {
		return store.LibraryFilter{}, "", fmt.Errorf("%w: store unavailable", integrationhost.ErrPermissionDenied)
	}
	pid := string(pluginID)
	active, err := st.PluginActivation(ctx, pid)
	if err != nil {
		return store.LibraryFilter{}, "", err
	}
	if !active {
		return store.LibraryFilter{}, "", fmt.Errorf("%w: plugin %s deactivated", integrationhost.ErrPluginDeactivated, pid)
	}
	grants, err := st.PluginGrants(ctx, pid)
	if err != nil {
		return store.LibraryFilter{}, "", err
	}
	var matched *store.PluginGrantRow
	for _, kind := range kinds {
		for i := range grants {
			if grants[i].Kind == kind && grants[i].Approved {
				matched = &grants[i]
				break
			}
		}
		if matched != nil {
			break
		}
	}
	if matched == nil {
		return store.LibraryFilter{}, "", fmt.Errorf("%w: grant %q not approved for %s", integrationhost.ErrPermissionDenied, strings.Join(kinds, "/"), pid)
	}
	return narrowWASMGrantFilter(ctx, st, *matched)
}

func narrowWASMGrantFilter(ctx context.Context, st *store.Store, matched store.PluginGrantRow) (store.LibraryFilter, store.ProfileID, error) {
	if matched.AllLibraries {
		if strings.TrimSpace(string(matched.BoundProfileID)) == "" {
			return store.LibraryFilter{AllLibraries: true, Revealed: false}, "", nil
		}
		profileFilter, err := profileUnrevealedFilter(ctx, st, string(matched.BoundProfileID))
		if err != nil {
			return store.LibraryFilter{}, "", err
		}
		return profileFilter, matched.BoundProfileID, nil
	}
	if matched.BoundProfileID == "" {
		return store.LibraryFilter{}, "", fmt.Errorf("%w: grant %q has no scope binding", integrationhost.ErrPermissionDenied, matched.Kind)
	}
	profileFilter, err := profileUnrevealedFilter(ctx, st, string(matched.BoundProfileID))
	if err != nil {
		return store.LibraryFilter{}, "", err
	}
	return profileFilter, matched.BoundProfileID, nil
}

func resolveWASMCatalogFilter(ctx context.Context, st *store.Store, pluginID sdk.ID, callerProfileID string, kinds ...string) (store.LibraryFilter, store.ProfileID, error) {
	grantFilter, boundProfile, err := resolveWASMGrantScope(ctx, st, pluginID, kinds...)
	if err != nil {
		return store.LibraryFilter{}, "", err
	}
	trimmed := store.ProfileID(strings.TrimSpace(callerProfileID))
	if trimmed == "" {
		return grantFilter, boundProfile, nil
	}
	if boundProfile != "" && boundProfile != trimmed {
		return store.LibraryFilter{}, "", fmt.Errorf("%w: %s grant is bound to a different profile", integrationhost.ErrPermissionDenied, strings.Join(kinds, "/"))
	}
	profileFilter, err := profileUnrevealedFilter(ctx, st, string(trimmed))
	if err != nil {
		return store.LibraryFilter{}, "", err
	}
	effective := intersectLibraryFilters(grantFilter, profileFilter)
	effective.ViewerProfileID = trimmed
	return effective, trimmed, nil
}

func auditWASMOp(ctx context.Context, st *store.Store, action string, pluginID sdk.ID, profileID store.ProfileID, libraryID store.LibraryID) error {
	return st.AppendActivity(ctx, store.ActivityEntry{
		Action:     action,
		OccurredAt: time.Now().UTC(),
		ProfileID:  profileID,
		TargetType: "plugin",
		TargetID:   string(pluginID),
		LibraryID:  libraryID,
	})
}

func (a *wasmCatalogAdapter) SearchMedia(ctx context.Context, pluginID sdk.ID, callerProfileID string, query string, limit int) ([]wasmrt.CatalogMediaItem, error) {
	filter, auditProfile, err := resolveWASMCatalogFilter(ctx, a.st, pluginID, callerProfileID, integrationhost.PermReadCatalog)
	if err != nil {
		return nil, err
	}
	if err := auditWASMOp(ctx, a.st, store.ActivityPluginCatalogRead, pluginID, auditProfile, ""); err != nil {
		return nil, err
	}
	rows, err := a.st.SearchMedia(ctx, filter, query, limit)
	if err != nil {
		return nil, err
	}
	out := make([]wasmrt.CatalogMediaItem, 0, len(rows))
	for _, row := range rows {
		m, mErr := a.st.Media(ctx, row.ID, filter)
		if mErr != nil {
			continue
		}
		out = append(out, wasmrt.CatalogMediaItem{
			ID:         string(m.ID),
			LibraryID:  string(m.LibraryID),
			Title:      m.Title,
			Year:       m.Year,
			MediaClass: string(m.Class),
		})
	}
	return out, nil
}

func (a *wasmCatalogAdapter) GetMedia(ctx context.Context, pluginID sdk.ID, callerProfileID string, mediaID string) (wasmrt.CatalogMediaItem, bool, error) {
	filter, auditProfile, err := resolveWASMCatalogFilter(ctx, a.st, pluginID, callerProfileID, integrationhost.PermReadCatalog)
	if err != nil {
		return wasmrt.CatalogMediaItem{}, false, err
	}
	m, err := a.st.Media(ctx, store.MediaID(mediaID), filter)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "not found") {
			return wasmrt.CatalogMediaItem{}, false, nil
		}
		return wasmrt.CatalogMediaItem{}, false, err
	}
	if err := auditWASMOp(ctx, a.st, store.ActivityPluginCatalogRead, pluginID, auditProfile, m.LibraryID); err != nil {
		return wasmrt.CatalogMediaItem{}, false, err
	}
	item := wasmrt.CatalogMediaItem{
		ID:         string(m.ID),
		LibraryID:  string(m.LibraryID),
		Title:      m.Title,
		Year:       m.Year,
		MediaClass: string(m.Class),
	}
	if extIDs, extErr := a.st.MediaExternalIDs(ctx, m.ID); extErr == nil && len(extIDs) > 0 {
		item.ExternalIDs = make(map[string]string, len(extIDs))
		for _, ext := range extIDs {
			item.ExternalIDs[ext.Scheme] = ext.Value
		}
	}
	if fields, fErr := a.st.MediaFields(ctx, m.ID, filter); fErr == nil && len(fields) > 0 {
		item.Fields = make(map[string]any, len(fields))
		for _, f := range fields {
			switch f.Type {
			case store.EntityFieldNumber:
				item.Fields[f.Name] = f.Number
			case store.EntityFieldFlag:
				item.Fields[f.Name] = f.Flag
			case store.EntityFieldDate:
				if !f.Date.IsZero() {
					item.Fields[f.Name] = f.Date.UTC().Format(time.RFC3339)
				}
			default:
				item.Fields[f.Name] = f.Text
			}
		}
	}
	return item, true, nil
}

func (a *wasmCatalogAdapter) WriteMetadata(ctx context.Context, pluginID sdk.ID, callerProfileID string, mediaIDs []string, fields []wasmrt.CatalogMetadataField) (string, error) {
	filter, auditProfile, err := resolveWASMCatalogFilter(ctx, a.st, pluginID, callerProfileID, integrationhost.PermWriteMetadata)
	if err != nil {
		return "", err
	}
	snapped, err := a.st.SnapshotLibraryWriteFilter(ctx, filter.WithWriteScope(auditProfile, "", 0))
	if err != nil {
		return "", err
	}
	ids := make([]store.MediaID, len(mediaIDs))
	var libraryID store.LibraryID
	for i, rawID := range mediaIDs {
		id := store.MediaID(rawID)
		m, mErr := a.st.Media(ctx, id, snapped)
		if mErr != nil {
			return "", integrationhost.ErrTargetNotFound
		}
		if libraryID != "" && m.LibraryID != libraryID {
			return "", errors.New("wasm catalog: media must share one Library per call")
		}
		libraryID = m.LibraryID
		ids[i] = id
	}
	storeFields := make([]store.MediaField, 0, len(fields))
	for _, f := range fields {
		mf := store.MediaField{
			Name:   f.Name,
			Type:   store.EntityFieldType(f.Type),
			Text:   f.Text,
			Number: f.Number,
			Flag:   f.Flag,
		}
		if mf.Type == store.EntityFieldDate {
			if f.Date == nil || f.Date.IsZero() {
				return "", fmt.Errorf("wasm catalog: date field %q requires a timestamp", f.Name)
			}
			mf.Date = f.Date.UTC()
		}
		storeFields = append(storeFields, mf)
	}
	now := time.Now().UTC()
	_, _, chainDepth, writes, fromEvent := wasmEventOriginFromContext(ctx)
	if fromEvent && (chainDepth >= wasmEventWriteChainLimit || (writes != nil && int(writes.Load()) >= wasmEventWriteChainLimit)) {
		return "", errors.New("wasm catalog: event-triggered metadata write loop limit reached")
	}
	guard := a.deps.eventLoopGuard()
	trackOrigin := guard != nil && (a.deps == nil || a.deps.hasEventSubscribers == nil || a.deps.hasEventSubscribers("media.updated"))
	if err := auditWASMOp(ctx, a.st, store.ActivityPluginMetadataWrite, pluginID, auditProfile, libraryID); err != nil {
		return "", err
	}
	if trackOrigin {
		endWrite := guard.beginWrite()
		defer endWrite()
		if err := guard.checkCapacity(len(ids)); err != nil {
			return "", err
		}
	}
	batch, err := a.st.BulkEditApplyAll(ctx, ids, storeFields, snapped, now)
	if err != nil {
		return "", err
	}
	if writes != nil {
		writes.Add(1)
	}
	if trackOrigin && len(batch.EventSeqs) > 0 {
		guard.recordWrittenSeqs(pluginID, chainDepth+1, batch.EventSeqs)
	}
	return batch.ID, nil
}

func (a *wasmCatalogAdapter) CreateCollection(ctx context.Context, pluginID sdk.ID, callerProfileID string, libraryID, name string) (wasmrt.CatalogCollection, error) {
	filter, auditProfile, err := resolveWASMCatalogFilter(ctx, a.st, pluginID, callerProfileID, integrationhost.PermWriteCollections)
	if err != nil {
		return wasmrt.CatalogCollection{}, err
	}
	libID := store.LibraryID(libraryID)
	visible, err := a.st.LibraryVisible(ctx, libID, filter)
	if err != nil || !visible {
		return wasmrt.CatalogCollection{}, integrationhost.ErrTargetNotFound
	}
	if err := auditWASMOp(ctx, a.st, store.ActivityPluginCollectionWrite, pluginID, auditProfile, libID); err != nil {
		return wasmrt.CatalogCollection{}, err
	}
	created, err := a.st.CreateCollection(ctx, store.Collection{LibraryID: libID, Name: name}, time.Now().UTC())
	if err != nil {
		return wasmrt.CatalogCollection{}, err
	}
	return wasmrt.CatalogCollection{
		ID:        string(created.ID),
		LibraryID: string(created.LibraryID),
		Name:      created.Name,
		ItemCount: created.MemberCount,
	}, nil
}

func (a *wasmCatalogAdapter) AddCollectionMedia(ctx context.Context, pluginID sdk.ID, callerProfileID string, collectionID string, mediaIDs []string) (wasmrt.CatalogCollection, error) {
	filter, auditProfile, err := resolveWASMCatalogFilter(ctx, a.st, pluginID, callerProfileID, integrationhost.PermWriteCollections)
	if err != nil {
		return wasmrt.CatalogCollection{}, err
	}
	col, err := a.st.CollectionByID(ctx, store.CollectionID(collectionID), false)
	if err != nil {
		return wasmrt.CatalogCollection{}, integrationhost.ErrTargetNotFound
	}
	visible, err := a.st.LibraryVisible(ctx, col.LibraryID, filter)
	if err != nil || !visible {
		return wasmrt.CatalogCollection{}, integrationhost.ErrTargetNotFound
	}
	ids := make([]store.MediaID, len(mediaIDs))
	for i, rawID := range mediaIDs {
		id := store.MediaID(rawID)
		m, mErr := a.st.Media(ctx, id, filter)
		if mErr != nil {
			return wasmrt.CatalogCollection{}, integrationhost.ErrTargetNotFound
		}
		if m.LibraryID != col.LibraryID {
			return wasmrt.CatalogCollection{}, errors.New("wasm catalog: media must be in the collection's Library")
		}
		ids[i] = id
	}
	if err := auditWASMOp(ctx, a.st, store.ActivityPluginCollectionWrite, pluginID, auditProfile, col.LibraryID); err != nil {
		return wasmrt.CatalogCollection{}, err
	}
	updated, err := a.st.AddCollectionMedia(ctx, col.ID, ids, filter, time.Now().UTC())
	if err != nil {
		return wasmrt.CatalogCollection{}, err
	}
	return wasmrt.CatalogCollection{
		ID:        string(updated.ID),
		LibraryID: string(updated.LibraryID),
		Name:      updated.Name,
		ItemCount: updated.MemberCount,
	}, nil
}

func (a *wasmCatalogAdapter) SetArtwork(ctx context.Context, pluginID sdk.ID, callerProfileID string, mediaID, slot string, image []byte) error {
	artworkWriter := a.deps.getArtwork()
	if artworkWriter == nil {
		return fmt.Errorf("%w: artwork writer unavailable", integrationhost.ErrPermissionDenied)
	}
	filter, auditProfile, err := resolveWASMCatalogFilter(ctx, a.st, pluginID, callerProfileID, integrationhost.PermWriteArtwork)
	if err != nil {
		return err
	}
	m, err := a.st.Media(ctx, store.MediaID(mediaID), filter)
	if err != nil {
		return integrationhost.ErrTargetNotFound
	}
	if err := auditWASMOp(ctx, a.st, store.ActivityPluginArtworkWrite, pluginID, auditProfile, m.LibraryID); err != nil {
		return err
	}
	return artworkWriter.ImportArtwork(store.WithArtworkOwner(ctx, m.LibraryID), m.ID, slot, image)
}

func (a *wasmCatalogAdapter) WriteMarkers(ctx context.Context, pluginID sdk.ID, callerProfileID string, mediaID, method string, markers []wasmrt.CatalogMarker) error {
	filter, auditProfile, err := resolveWASMCatalogFilter(ctx, a.st, pluginID, callerProfileID, "write-markers", integrationhost.PermWriteMetadata)
	if err != nil {
		return err
	}
	m, err := a.st.Media(ctx, store.MediaID(mediaID), filter)
	if err != nil {
		return integrationhost.ErrTargetNotFound
	}
	storeMarkers := make([]store.Marker, 0, len(markers))
	for _, mk := range markers {
		if strings.EqualFold(strings.TrimSpace(mk.SegmentKind), store.SegmentKindAd) {
			return errors.New("wasm catalog: ad segment kind is reserved to core detection")
		}
		storeMarkers = append(storeMarkers, store.Marker{
			MediaID:      m.ID,
			Title:        mk.Title,
			SegmentKind:  mk.SegmentKind,
			StartSeconds: mk.StartSeconds,
			EndSeconds:   mk.EndSeconds,
			Tags:         append([]string(nil), mk.Tags...),
			Provenance:   store.ProvenanceDetected,
			Method:       method,
		})
	}
	if err := auditWASMOp(ctx, a.st, store.ActivityPluginMetadataWrite, pluginID, auditProfile, m.LibraryID); err != nil {
		return err
	}
	return a.st.ReplaceDetectedMarkers(ctx, m.ID, method, storeMarkers, filter, time.Now().UTC())
}

type wasmPlaybackAdapter struct {
	st *store.Store
}

func resolveWASMProfileGrant(ctx context.Context, st *store.Store, pluginID sdk.ID, kind string) (store.LibraryFilter, store.ProfileID, error) {
	filter, boundProfile, err := resolveWASMGrantScope(ctx, st, pluginID, kind)
	if err != nil {
		return store.LibraryFilter{}, "", err
	}
	if boundProfile == "" || filter.AllLibraries {
		return store.LibraryFilter{}, "", fmt.Errorf("%w: %s requires a grant bound to one Profile", integrationhost.ErrPermissionDenied, kind)
	}
	return filter, boundProfile, nil
}

func (a *wasmPlaybackAdapter) ReadPlaybackState(ctx context.Context, pluginID sdk.ID, _ string, mediaID string) (wasmrt.PlaybackState, error) {
	filter, boundProfile, err := resolveWASMProfileGrant(ctx, a.st, pluginID, integrationhost.PermReadPlaybackState)
	if err != nil {
		return wasmrt.PlaybackState{}, err
	}
	m, err := a.st.Media(ctx, store.MediaID(mediaID), filter)
	if err != nil {
		return wasmrt.PlaybackState{}, integrationhost.ErrTargetNotFound
	}
	if err := auditWASMOp(ctx, a.st, store.ActivityPluginPlaybackStateRead, pluginID, boundProfile, m.LibraryID); err != nil {
		return wasmrt.PlaybackState{}, err
	}
	progress, found, err := a.st.PlaybackProgressFor(ctx, boundProfile, m.ID)
	if err != nil {
		return wasmrt.PlaybackState{}, err
	}
	state := wasmrt.PlaybackState{MediaID: string(m.ID), Found: found}
	if found {
		state.PositionSeconds = progress.PositionSeconds
		state.DurationSeconds = progress.DurationSeconds
		state.Watched = progress.Watched
		state.PlayCount = progress.PlayCount
		state.UpdatedAt = progress.UpdatedAt
	}
	return state, nil
}

func (a *wasmPlaybackAdapter) SetWatched(ctx context.Context, pluginID sdk.ID, _ string, mediaID string, watched bool) error {
	filter, boundProfile, err := resolveWASMProfileGrant(ctx, a.st, pluginID, integrationhost.PermWriteWatchState)
	if err != nil {
		return err
	}
	m, err := a.st.Media(ctx, store.MediaID(mediaID), filter)
	if err != nil {
		return integrationhost.ErrTargetNotFound
	}
	if err := auditWASMOp(ctx, a.st, store.ActivityPluginWatchStateWrite, pluginID, boundProfile, m.LibraryID); err != nil {
		return err
	}
	return integrationWatchStateWriter{st: a.st}.SetWatched(ctx, boundProfile, m.ID, watched, filter, time.Now().UTC())
}

// --- Composite Viewer Plugin Surface service (Workers + WASM) ---

type compositePluginSurfaceService struct {
	workers graph.PluginSurfaceService
	wasm    *wasmrt.Host
	store   *store.Store
}

func (c *compositePluginSurfaceService) PluginSurfaces(ctx context.Context, placement, locale string, includeAdmin bool) ([]pluginsurface.SurfaceDescriptor, error) {
	seen := make(map[string]bool)
	out := make([]pluginsurface.SurfaceDescriptor, 0)
	if c.workers != nil {
		list, err := c.workers.PluginSurfaces(ctx, placement, locale, includeAdmin)
		if err != nil {
			return nil, err
		}
		for _, item := range list {
			if item.Slot == "" {
				item.Slot = item.Placement
			}
			key := item.PluginID + "\x00" + item.SurfaceID
			seen[key] = true
			out = append(out, item)
		}
	}
	if c.wasm != nil {
		for _, item := range c.wasm.SurfaceDescriptors(placement, locale, includeAdmin) {
			if c.store != nil {
				active, err := c.store.PluginActivation(ctx, item.PluginID)
				if err != nil {
					return nil, err
				}
				if !active {
					continue
				}
			}
			if item.Slot == "" {
				item.Slot = item.Placement
			}
			key := item.PluginID + "\x00" + item.SurfaceID
			if !seen[key] {
				seen[key] = true
				out = append(out, item)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		if out[i].PluginID != out[j].PluginID {
			return out[i].PluginID < out[j].PluginID
		}
		return out[i].SurfaceID < out[j].SurfaceID
	})
	return out, nil
}

func (c *compositePluginSurfaceService) QueryPluginSurface(ctx context.Context, pluginID string, req pluginsurface.QueryRequest, allowAdmin bool) (pluginsurface.QueryResponse, error) {
	if c.wasm != nil && c.wasm.HasCapability(sdk.ID(pluginID), "surface") {
		if c.store != nil {
			active, err := c.store.PluginActivation(ctx, pluginID)
			if err != nil {
				return pluginsurface.QueryResponse{}, err
			}
			if !active {
				return pluginsurface.QueryResponse{}, integrationhost.ErrPluginDeactivated
			}
		}
		callCtx := wasmrt.WithProfileID(ctx, req.Caller.ProfileID)
		return c.wasm.QuerySurface(callCtx, sdk.ID(pluginID), req, allowAdmin)
	}
	if c.workers != nil {
		return c.workers.QueryPluginSurface(ctx, pluginID, req, allowAdmin)
	}
	return pluginsurface.QueryResponse{}, integrationhost.ErrSurfaceUnavailable
}

func (c *compositePluginSurfaceService) InvokePluginSurfaceAction(ctx context.Context, pluginID string, req pluginsurface.ActionRequest, allowAdmin bool) (pluginsurface.ActionResponse, error) {
	if c.wasm != nil && c.wasm.HasCapability(sdk.ID(pluginID), "surface") {
		if c.store != nil {
			active, err := c.store.PluginActivation(ctx, pluginID)
			if err != nil {
				return pluginsurface.ActionResponse{}, err
			}
			if !active {
				return pluginsurface.ActionResponse{}, integrationhost.ErrPluginDeactivated
			}
		}
		callCtx := wasmrt.WithProfileID(ctx, req.Caller.ProfileID)
		return c.wasm.InvokeSurfaceAction(callCtx, sdk.ID(pluginID), req, allowAdmin)
	}
	if c.workers != nil {
		return c.workers.InvokePluginSurfaceAction(ctx, pluginID, req, allowAdmin)
	}
	return pluginsurface.ActionResponse{}, integrationhost.ErrSurfaceUnavailable
}

// --- Subtitle search provider bridge ---

const (
	wasmSubtitlePrefix    = "wasm-"
	wasmWebhookPrefix     = "wasm-"
	wasmSubtitleMaxSlug   = 64
	wasmWebhookMaxSlug    = 32
	wasmSlugHashHexLength = 8
)

func wasmPrefixedSlug(prefix string, id sdk.ID, maxLen int) string {
	norm := strings.ToLower(strings.TrimSpace(string(id)))
	sum := sha256.Sum256([]byte(norm))
	suffix := "-" + hex.EncodeToString(sum[:])[:wasmSlugHashHexLength]
	bodyMax := maxLen - len(prefix) - len(suffix)
	var b strings.Builder
	b.WriteString(prefix)
	written := 0
	for i := 0; i < len(norm) && written < bodyMax; i++ {
		c := norm[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || (c == '-' && written > 0) {
			b.WriteByte(c)
			written++
		}
	}
	base := strings.TrimRight(b.String(), "-")
	if base == "" || base == strings.TrimRight(prefix, "-") {
		base = prefix + "addon"
	}
	return base + suffix
}

func wasmSubtitleProviderID(id sdk.ID) string {
	return wasmPrefixedSlug(wasmSubtitlePrefix, id, wasmSubtitleMaxSlug)
}

type wasmSubtitleProvider struct {
	host     *wasmrt.Host
	pluginID sdk.ID
}

func (p *wasmSubtitleProvider) ID() string {
	return wasmSubtitleProviderID(p.pluginID)
}

func (p *wasmSubtitleProvider) Ready(_ context.Context) bool {
	return p.host != nil && p.host.HasCapability(p.pluginID, "subtitle")
}

func (p *wasmSubtitleProvider) Search(ctx context.Context, q subtitlesearch.Query) ([]subtitlesearch.Result, error) {
	items, err := p.host.SubtitleSearch(ctx, p.pluginID, wasmrt.SubtitleSearchRequest{
		OSHash:    q.OSHash,
		ByteSize:  q.ByteSize,
		Title:     q.Title,
		Year:      q.Year,
		Sequence:  q.Sequence,
		Index:     q.Index,
		Languages: append([]string(nil), q.Languages...),
	})
	if err != nil {
		return nil, err
	}
	out := make([]subtitlesearch.Result, 0, len(items))
	providerID := p.ID()
	for _, item := range items {
		out = append(out, subtitlesearch.Result{
			Provider:  providerID,
			FileID:    item.FileID,
			Language:  item.Language,
			Release:   item.Release,
			Rating:    item.Rating,
			Downloads: item.Downloads,
			HashMatch: item.HashMatch,
			SDH:       item.SDH,
			Forced:    item.Forced,
		})
	}
	return out, nil
}

func (p *wasmSubtitleProvider) Download(ctx context.Context, fileID string) ([]byte, error) {
	return p.host.SubtitleDownload(ctx, p.pluginID, fileID)
}

func wasmSubtitleProviders(host *wasmrt.Host) []subtitlesearch.ProviderRegistration {
	if host == nil {
		return nil
	}
	ids := host.SubtitleProviderIDs()
	out := make([]subtitlesearch.ProviderRegistration, 0, len(ids))
	for _, id := range ids {
		pluginID := id
		var origins []string
		if manifest, ok := host.ManifestFor(pluginID); ok && len(manifest.Outbound) > 0 {
			origins = append([]string(nil), manifest.Outbound...)
		} else {
			origins = []string{"wasm://" + strings.ToLower(string(pluginID))}
		}
		out = append(out, subtitlesearch.ProviderRegistration{
			ID:      wasmSubtitleProviderID(pluginID),
			Origins: origins,
			New: func(_ subtitlesearch.Egress, _ func(string) (string, error), _ string) subtitlesearch.Provider {
				return &wasmSubtitleProvider{host: host, pluginID: pluginID}
			},
		})
	}
	return out
}

func wasmSubtitleProviderIDs(host *wasmrt.Host) []string {
	if host == nil {
		return nil
	}
	ids := host.SubtitleProviderIDs()
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, wasmSubtitleProviderID(id))
	}
	return out
}

// --- Scheduled tasks bridge ---

type wasmScheduledTaskPayload struct {
	PluginID   string `json:"pluginID"`
	ScheduleID string `json:"scheduleID"`
}

type wasmScheduleReconciler struct {
	mu       sync.Mutex
	host     *wasmrt.Host
	schedule *schedulepkg.Service
	logger   *slog.Logger
	active   map[store.ScheduleID]bool
}

func registerWASMSchedules(
	host *wasmrt.Host,
	scheduleService *schedulepkg.Service,
	jobRegistry *jobs.Registry,
	st *store.Store,
	logger *slog.Logger,
) *wasmScheduleReconciler {
	if host == nil || scheduleService == nil || jobRegistry == nil {
		return nil
	}
	jobRegistry.Register(WASMScheduledTaskJobKind, func(ctx context.Context, job store.Job) (jobs.Result, error) {
		var payload wasmScheduledTaskPayload
		if err := json.Unmarshal(job.Payload, &payload); err != nil {
			return jobs.Result{}, fmt.Errorf("decode WASM scheduled task payload: %w", err)
		}
		if payload.PluginID == "" || payload.ScheduleID == "" {
			return jobs.Result{}, errors.New("WASM scheduled task requires pluginID and scheduleID")
		}
		if st != nil {
			active, err := st.PluginActivation(ctx, payload.PluginID)
			if err != nil {
				return jobs.Result{}, err
			}
			if !active {
				return jobs.Result{}, nil
			}
		}
		if !host.HasCapability(sdk.ID(payload.PluginID), "schedule") {
			return jobs.Result{}, nil
		}
		resp, err := host.RunScheduledTask(ctx, sdk.ID(payload.PluginID), wasmrt.RunScheduledTaskRequest{
			ScheduleID:  payload.ScheduleID,
			TriggeredAt: time.Now().UTC(),
		})
		if err != nil {
			return jobs.Result{}, err
		}
		if !resp.OK {
			msg := strings.TrimSpace(resp.Summary)
			if msg == "" {
				msg = "scheduled task reported failure"
			}
			return jobs.Result{}, errors.New(msg)
		}
		if logger != nil && strings.TrimSpace(resp.Summary) != "" {
			logger.InfoContext(ctx, "WASM scheduled task completed",
				"plugin", payload.PluginID,
				"schedule", payload.ScheduleID,
				"items", resp.ItemsProcessed,
				"summary", resp.Summary,
			)
		}
		return jobs.Result{}, nil
	})
	rec := &wasmScheduleReconciler{
		host:     host,
		schedule: scheduleService,
		logger:   logger,
		active:   make(map[store.ScheduleID]bool),
	}
	rec.syncSpecsLocked()
	return rec
}

func (r *wasmScheduleReconciler) syncSpecsLocked() {
	if r == nil || r.host == nil || r.schedule == nil {
		return
	}
	desired := make(map[store.ScheduleID]bool)
	for _, binding := range r.host.ScheduledTasks() {
		schedID := store.ScheduleID("wasm:" + string(binding.PluginID) + ":" + binding.Schedule.ID)
		desired[schedID] = true
		pluginID := string(binding.PluginID)
		taskID := binding.Schedule.ID
		trigger := store.ScheduleTrigger{
			Kind:    store.ScheduleTriggerKind(binding.Schedule.TriggerKind),
			N:       binding.Schedule.Interval,
			Unit:    store.ScheduleEveryUnit(binding.Schedule.Unit),
			Weekday: binding.Schedule.Weekday,
			Hour:    binding.Schedule.Hour,
			Minute:  binding.Schedule.Minute,
		}
		r.schedule.Register(schedulepkg.Spec{
			ID:              string(schedID),
			JobKind:         WASMScheduledTaskJobKind,
			DefaultTrigger:  trigger,
			DefaultDisabled: binding.Schedule.DefaultDisabled,
			BuildJobs: func(_ context.Context, now time.Time) ([]store.Job, error) {
				raw, err := json.Marshal(wasmScheduledTaskPayload{
					PluginID:   pluginID,
					ScheduleID: taskID,
				})
				if err != nil {
					return nil, err
				}
				return []store.Job{{
					Kind:      WASMScheduledTaskJobKind,
					Class:     store.JobClassBackground,
					Payload:   raw,
					CreatedAt: now,
					RunAfter:  now,
				}}, nil
			},
		})
	}
	for oldID := range r.active {
		if !desired[oldID] {
			r.schedule.Unregister(oldID)
		}
	}
	r.active = desired
}

func (r *wasmScheduleReconciler) Reconcile(ctx context.Context, now time.Time) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	r.syncSpecsLocked()
	r.mu.Unlock()
	return r.schedule.Reconcile(ctx, now)
}

// --- Reveal-filtered WASM Event Dispatcher ---

type wasmEventOriginKey struct{}

type wasmEventOrigin struct {
	pluginID   sdk.ID
	event      string
	chainDepth int
	writes     *atomic.Int32
}

func withWASMEventOrigin(ctx context.Context, pluginID sdk.ID, event string, chainDepth int) context.Context {
	return context.WithValue(ctx, wasmEventOriginKey{}, wasmEventOrigin{
		pluginID:   pluginID,
		event:      event,
		chainDepth: chainDepth,
		writes:     &atomic.Int32{},
	})
}

func wasmEventOriginFromContext(ctx context.Context) (sdk.ID, string, int, *atomic.Int32, bool) {
	if ctx == nil {
		return "", "", 0, nil, false
	}
	origin, ok := ctx.Value(wasmEventOriginKey{}).(wasmEventOrigin)
	return origin.pluginID, origin.event, origin.chainDepth, origin.writes, ok && origin.pluginID != ""
}

const (
	wasmEventWriteChainLimit     = 2
	wasmEventLoopGuardMaxEntries = 16384
)

type wasmEventSeqOrigin struct {
	writer     sdk.ID
	mediaID    store.MediaID
	chainDepth int
}

type wasmEventLoopGuard struct {
	writeMu sync.RWMutex
	mu      sync.Mutex
	bySeq   map[int64]wasmEventSeqOrigin
}

func newWASMEventLoopGuard() *wasmEventLoopGuard {
	return &wasmEventLoopGuard{bySeq: map[int64]wasmEventSeqOrigin{}}
}

func (g *wasmEventLoopGuard) beginWrite() func() {
	if g == nil {
		return func() {}
	}
	g.writeMu.Lock()
	return g.writeMu.Unlock
}

func (g *wasmEventLoopGuard) checkCapacity(additional int) error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.bySeq)+additional > wasmEventLoopGuardMaxEntries {
		return errors.New("wasm catalog: pending event origin queue full")
	}
	return nil
}

func (g *wasmEventLoopGuard) recordWrittenSeqs(writer sdk.ID, chainDepth int, seqs map[int64]store.MediaID) {
	if g == nil || len(seqs) == 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.bySeq == nil {
		g.bySeq = map[int64]wasmEventSeqOrigin{}
	}
	for seq, mediaID := range seqs {
		g.bySeq[seq] = wasmEventSeqOrigin{
			writer:     writer,
			mediaID:    mediaID,
			chainDepth: chainDepth,
		}
	}
}

func (g *wasmEventLoopGuard) claimSeqOrigin(seq int64, mediaID store.MediaID) (sdk.ID, int, bool) {
	if g == nil || seq <= 0 || mediaID == "" {
		return "", 0, false
	}
	g.writeMu.RLock()
	defer g.writeMu.RUnlock()
	g.mu.Lock()
	defer g.mu.Unlock()
	rec, ok := g.bySeq[seq]
	if !ok {
		return "", 0, false
	}
	delete(g.bySeq, seq)
	if rec.mediaID != mediaID {
		return "", 0, false
	}
	return rec.writer, rec.chainDepth, true
}

func (g *wasmEventLoopGuard) releaseSeq(seq int64) {
	if g == nil || seq <= 0 {
		return
	}
	g.writeMu.RLock()
	defer g.writeMu.RUnlock()
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.bySeq, seq)
}

func (g *wasmEventLoopGuard) releaseThrough(maxSeq int64) {
	if g == nil || maxSeq <= 0 {
		return
	}
	g.writeMu.RLock()
	defer g.writeMu.RUnlock()
	g.mu.Lock()
	defer g.mu.Unlock()
	for seq := range g.bySeq {
		if seq <= maxSeq {
			delete(g.bySeq, seq)
		}
	}
}

func wasmEventPayloadSeq(payload map[string]any) (int64, bool) {
	if len(payload) == 0 {
		return 0, false
	}
	raw, ok := payload["seq"]
	if !ok || raw == nil {
		return 0, false
	}
	switch v := raw.(type) {
	case int64:
		return v, v > 0
	case int:
		return int64(v), v > 0
	case float64:
		return int64(v), v > 0
	case json.Number:
		n, err := v.Int64()
		return n, err == nil && n > 0
	default:
		return 0, false
	}
}

type wasmEventDispatcher struct {
	host           *wasmrt.Host
	store          *store.Store
	sealed         func(store.LibraryID) bool
	logger         *slog.Logger
	perCallTimeout time.Duration
	loopGuard      *wasmEventLoopGuard
}

func (d *wasmEventDispatcher) isLibraryPermitted(ctx context.Context, libraryID store.LibraryID) bool {
	if libraryID == "" {
		return true
	}
	if d.sealed != nil && d.sealed(libraryID) {
		return false
	}
	if d.store != nil {
		visible, err := d.store.LibraryVisible(ctx, libraryID, store.LibraryFilter{AllLibraries: true, Revealed: false})
		if err != nil || !visible {
			// Never dispatch restricted/unrevealed Library events to WASM addons.
			return false
		}
	}
	return true
}

// DispatchEvent fans out one Reveal- and seal-filtered lifecycle event to every
// active WASM addon that declared "event" and subscribed to event.
func (d *wasmEventDispatcher) DispatchEvent(ctx context.Context, event string, mediaID string, libraryID store.LibraryID, profileID string, payload map[string]any) {
	d.DispatchEventAt(ctx, event, time.Time{}, mediaID, libraryID, profileID, payload)
}

// DispatchEventAt is DispatchEvent preserving the event's original OccurredAt
// timestamp (falling back to time.Now().UTC() only when occurredAt is zero).
func (d *wasmEventDispatcher) DispatchEventAt(ctx context.Context, event string, occurredAt time.Time, mediaID string, libraryID store.LibraryID, profileID string, payload map[string]any) {
	if d == nil || d.host == nil {
		return
	}
	var (
		suppressedWriter sdk.ID
		chainDepth       int
	)
	if event == "media.updated" && mediaID != "" && d.loopGuard != nil {
		if evSeq, hasSeq := wasmEventPayloadSeq(payload); hasSeq {
			suppressedWriter, chainDepth, _ = d.loopGuard.claimSeqOrigin(evSeq, store.MediaID(mediaID))
		}
	}
	subscribers := d.host.EventSubscribers(event)
	if len(subscribers) == 0 {
		return
	}
	if !d.isLibraryPermitted(ctx, libraryID) {
		return
	}
	if occurredAt.IsZero() {
		occurredAt = time.Now().UTC()
	} else {
		occurredAt = occurredAt.UTC()
	}
	req := wasmrt.EventRequest{
		Event:      event,
		OccurredAt: occurredAt,
		MediaID:    mediaID,
		LibraryID:  string(libraryID),
		ProfileID:  profileID,
		Payload:    payload,
	}
	for _, id := range subscribers {
		if ctx.Err() != nil {
			return
		}
		// Re-check seal/visibility between subscribers in case the owner sealed
		// the Library while an earlier subscriber was running.
		if !d.isLibraryPermitted(ctx, libraryID) {
			return
		}
		if d.store != nil {
			grantFilter, boundProfile, gErr := resolveWASMGrantScope(ctx, d.store, id, integrationhost.PermEventSubscribe)
			if gErr != nil {
				continue
			}
			if boundProfile != "" && profileID != "" && store.ProfileID(profileID) != boundProfile {
				continue
			}
			if libraryID != "" {
				visible, vErr := d.store.LibraryVisible(ctx, libraryID, grantFilter)
				if vErr != nil || !visible {
					continue
				}
			}
			if mediaID != "" && event != "media.removed" {
				if _, mErr := d.store.Media(ctx, store.MediaID(mediaID), grantFilter); mErr != nil {
					continue
				}
			}
		}
		if suppressedWriter != "" && id == suppressedWriter {
			continue
		}
		timeout := d.perCallTimeout
		if timeout <= 0 {
			timeout = defaultWASMEventCallTimeout
		}
		callCtx, cancel := context.WithTimeout(withWASMEventOrigin(wasmrt.WithProfileID(ctx, profileID), id, event, chainDepth), timeout)
		if _, err := d.host.DispatchEvent(callCtx, id, req); err != nil && d.logger != nil {
			d.logger.WarnContext(ctx, "WASM event subscriber failed",
				"plugin", id,
				"event", event,
				"error", err,
			)
		}
		cancel()
	}
}

// Watched bridges unwatched-to-watched transitions to "playback.watched" WASM subscribers.
func (d *wasmEventDispatcher) Watched(t graph.WatchedTransition) {
	if d == nil || d.host == nil {
		return
	}
	if len(d.host.EventSubscribers("playback.watched")) == 0 {
		return
	}
	payload := map[string]any{
		"mediaID":   string(t.MediaID),
		"libraryID": string(t.LibraryID),
		"class":     string(t.Class),
		"title":     t.Title,
		"year":      t.Year,
		"watchedAt": t.WatchedAt.UTC().Format(time.RFC3339),
	}
	go d.DispatchEvent(context.Background(), "playback.watched", string(t.MediaID), t.LibraryID, string(t.ProfileID), payload)
}

type multiWatchedObserver []graph.WatchedObserver

func (m multiWatchedObserver) Watched(t graph.WatchedTransition) {
	for _, obs := range m {
		if obs != nil {
			obs.Watched(t)
		}
	}
}

// --- Live Hot Reloader & Diagnostics Provider ---

type wasmHotReloader struct {
	mu        sync.Mutex
	inventory *plugin.Inventory
	addonMgr  *plugin.AddonManager
	host      *wasmrt.Host
	store     *store.Store
	deps      *wasmBridgeDeps
	schedules *wasmScheduleReconciler
	subtitles *subtitlesearch.Service
	webhooks  *webhook.Manager
	skins     *bfpSkinCatalog
	logger    *slog.Logger
}

func (r *wasmHotReloader) ApplyStagedPlugins(ctx context.Context) (graph.PluginHotReloadResultInfo, error) {
	if r == nil || r.inventory == nil || r.host == nil {
		return graph.PluginHotReloadResultInfo{}, errors.New("plugin hot reloader unavailable")
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	beforeMods, err := r.inventory.ActiveWASMModules()
	if err != nil {
		return graph.PluginHotReloadResultInfo{}, err
	}
	beforeHash := make(map[string][32]byte, len(beforeMods))
	for _, mod := range beforeMods {
		beforeHash[string(mod.Bundle.ID)] = sha256.Sum256(mod.WasmBytes)
	}
	beforeLoaded := make(map[string]bool)
	for _, id := range r.host.LoadedIDs() {
		beforeLoaded[string(id)] = true
	}
	beforeDecl, err := r.inventory.ActiveDeclarativeDigests()
	if err != nil {
		return graph.PluginHotReloadResultInfo{}, err
	}

	_, applied, err := r.inventory.Apply()
	if err != nil {
		return graph.PluginHotReloadResultInfo{}, err
	}
	if r.skins != nil {
		r.skins.Refresh(r.inventory)
	}
	afterMods, err := r.inventory.ActiveWASMModules()
	if err != nil {
		return graph.PluginHotReloadResultInfo{}, err
	}
	overrides := map[string]bool{}
	if r.store != nil {
		if ov, ovErr := r.store.PluginActivations(ctx); ovErr == nil {
			overrides = ov
		}
	}
	enabled := make([]plugin.ActiveWASMModule, 0, len(afterMods))
	afterMap := make(map[string][32]byte, len(afterMods))
	for _, mod := range afterMods {
		pid := string(mod.Bundle.ID)
		if active, hasOverride := overrides[pid]; hasOverride && !active {
			continue
		}
		enabled = append(enabled, mod)
		afterMap[pid] = sha256.Sum256(mod.WasmBytes)
	}

	if err := r.host.SyncModules(ctx, enabled); err != nil {
		return graph.PluginHotReloadResultInfo{}, err
	}
	r.deps.syncBundles(enabled)
	registerWASMOutboundDeclarations(ctx, r.host, r.deps.getLifecycle(), r.logger)
	if r.schedules != nil {
		if err := r.schedules.Reconcile(ctx, time.Now().UTC()); err != nil && r.logger != nil {
			r.logger.WarnContext(ctx, "WASM schedule reconciliation failed after hot reload", "error", err)
		}
	}
	if r.subtitles != nil {
		if err := r.subtitles.SetDynamicProviders(wasmSubtitlePrefix, wasmSubtitleProviders(r.host)); err != nil && r.logger != nil {
			r.logger.WarnContext(ctx, "WASM subtitle provider reload failed", "error", err)
		}
	}
	if r.webhooks != nil {
		if err := r.webhooks.SetDynamicFormatters(wasmWebhookPrefix, wasmWebhookFormatters(r.host)); err != nil && r.logger != nil {
			r.logger.WarnContext(ctx, "WASM webhook formatter reload failed", "error", err)
		}
	}

	afterDecl, err := r.inventory.ActiveDeclarativeDigests()
	if err != nil {
		return graph.PluginHotReloadResultInfo{}, err
	}

	var loaded, unloaded, reloaded []string
	// Skins and other declarative plugins have no runtime to sync; they go live
	// when the inventory promotes them, so report them from the digest diff.
	for id, digest := range afterDecl {
		pid := string(id)
		if active, hasOverride := overrides[pid]; hasOverride && !active {
			continue
		}
		if prev, ok := beforeDecl[id]; !ok {
			loaded = append(loaded, pid)
		} else if prev != digest {
			reloaded = append(reloaded, pid)
		}
	}
	for id := range beforeDecl {
		if _, ok := afterDecl[id]; !ok {
			unloaded = append(unloaded, string(id))
		}
	}
	for pid, digest := range afterMap {
		if !beforeLoaded[pid] {
			loaded = append(loaded, pid)
			continue
		}
		if prevDigest, ok := beforeHash[pid]; !ok || prevDigest != digest {
			reloaded = append(reloaded, pid)
		}
	}
	for pid := range beforeLoaded {
		if _, ok := afterMap[pid]; !ok {
			unloaded = append(unloaded, pid)
		}
	}
	sort.Strings(loaded)
	sort.Strings(unloaded)
	sort.Strings(reloaded)

	if r.store != nil {
		_ = r.store.AppendActivity(ctx, store.ActivityEntry{
			Action:     store.ActivityPluginUpdate,
			OccurredAt: time.Now().UTC(),
			TargetType: "plugin_hot_reload",
			TargetID:   "wasm",
		})
	}

	pendingRestart := false
	if r.addonMgr != nil {
		pendingRestart = r.addonMgr.HasPendingStaged()
	}
	return graph.PluginHotReloadResultInfo{
		Applied:        applied || len(loaded) > 0 || len(unloaded) > 0 || len(reloaded) > 0,
		Loaded:         loaded,
		Unloaded:       unloaded,
		Reloaded:       reloaded,
		PendingRestart: pendingRestart,
	}, nil
}

type wasmDiagnosticsProvider struct {
	host      *wasmrt.Host
	inventory *plugin.Inventory
}

func (p *wasmDiagnosticsProvider) PluginDiagnostics(_ context.Context, pluginID string) ([]graph.PluginDiagnosticsInfo, error) {
	if p == nil || p.host == nil {
		return []graph.PluginDiagnosticsInfo{}, nil
	}
	versions := map[string]string{}
	if p.inventory != nil {
		if mods, err := p.inventory.ActiveWASMModules(); err == nil {
			for _, mod := range mods {
				versions[string(mod.Bundle.ID)] = mod.Bundle.Version
			}
		}
	}
	var raw []wasmrt.PluginDiagnostics
	if pluginID != "" {
		if d, ok := p.host.Diagnostics(sdk.ID(pluginID)); ok {
			raw = []wasmrt.PluginDiagnostics{d}
		}
	} else {
		raw = p.host.AllDiagnostics()
	}
	out := make([]graph.PluginDiagnosticsInfo, 0, len(raw))
	for _, d := range raw {
		logs := make([]graph.PluginDiagnosticLogEntry, 0, len(d.RecentLogs))
		for _, entry := range d.RecentLogs {
			msg := entry.Message
			if len(entry.Fields) > 0 {
				if encoded, err := json.Marshal(entry.Fields); err == nil {
					msg = msg + " " + string(encoded)
				}
			}
			logs = append(logs, graph.PluginDiagnosticLogEntry{
				Timestamp: entry.Timestamp.UTC().Format(time.RFC3339),
				Level:     entry.Level,
				Message:   msg,
			})
		}
		var lastCall string
		if d.LastCallAt != nil && !d.LastCallAt.IsZero() {
			lastCall = d.LastCallAt.UTC().Format(time.RFC3339)
		}
		caps := append([]string(nil), d.Capabilities...)
		if caps == nil {
			caps = []string{}
		}
		out = append(out, graph.PluginDiagnosticsInfo{
			PluginID:       string(d.PluginID),
			Runtime:        "wasm",
			Version:        versions[string(d.PluginID)],
			Capabilities:   caps,
			CallCount:      d.TotalCalls,
			ErrorCount:     d.ErrorCalls,
			LastError:      d.LastError,
			LastCallAt:     lastCall,
			AvgLatencyMS:   d.AvgLatencyMs,
			P95LatencyMS:   d.P95LatencyMs,
			LastLatencyMS:  d.LastLatencyMs,
			OutboundCalls:  d.OutboundCalls,
			StateOps:       d.StateOps,
			ExtensionCalls: d.ExtensionCalls,
			CatalogOps:     d.CatalogOps,
			PlaybackOps:    d.PlaybackOps,
			RecentLogs:     logs,
		})
	}
	return out, nil
}

// --- Custom metadata provider, scan parser, match scorer, webhook formatter, and action runner adapters ---

type wasmCustomMetadataSource struct {
	host   *wasmrt.Host
	logger *slog.Logger
}

func (s *wasmCustomMetadataSource) HasMetadataProvider(pluginID string) bool {
	return s != nil && s.host != nil && pluginID != "" && s.host.HasCapability(sdk.ID(pluginID), "metadata")
}

func (s *wasmCustomMetadataSource) SearchMetadata(ctx context.Context, libraryID store.LibraryID, pluginID, query string, year int, mediaClass string, externalIDs map[string]string) ([]identify.ExternalMetadataCandidate, error) {
	if s == nil || s.host == nil {
		return nil, errors.New("WASM metadata source unavailable")
	}
	callCtx := wasmrt.WithLibraryID(ctx, string(libraryID))
	resp, err := s.host.MetadataSearch(callCtx, sdk.ID(pluginID), wasmrt.MetadataSearchRequest{
		Query:       query,
		Year:        year,
		MediaClass:  mediaClass,
		ExternalIDs: externalIDs,
	})
	if err != nil {
		return nil, err
	}
	out := make([]identify.ExternalMetadataCandidate, len(resp.Candidates))
	for i, c := range resp.Candidates {
		out[i] = identify.ExternalMetadataCandidate{
			ExternalID: c.ExternalID,
			Scheme:     c.Scheme,
			Title:      c.Title,
			Summary:    c.Summary,
			ImageURL:   c.ImageURL,
			Year:       c.Year,
			Score:      c.Score,
			Fields:     c.Fields,
		}
	}
	return out, nil
}

func (s *wasmCustomMetadataSource) FetchMetadata(ctx context.Context, libraryID store.LibraryID, pluginID, externalID, scheme string, mediaID store.MediaID, locale string) (identify.ExternalMetadataDocument, error) {
	if s == nil || s.host == nil {
		return identify.ExternalMetadataDocument{}, errors.New("WASM metadata source unavailable")
	}
	callCtx := wasmrt.WithLibraryID(ctx, string(libraryID))
	resp, err := s.host.MetadataFetch(callCtx, sdk.ID(pluginID), wasmrt.MetadataFetchRequest{
		ExternalID: externalID,
		Scheme:     scheme,
		MediaID:    string(mediaID),
		Locale:     locale,
	})
	if err != nil {
		return identify.ExternalMetadataDocument{}, err
	}
	return identify.ExternalMetadataDocument{
		ExternalID:  resp.ExternalID,
		Title:       resp.Title,
		Summary:     resp.Summary,
		ImageURL:    resp.ImageURL,
		Year:        resp.Year,
		ExternalIDs: resp.ExternalIDs,
		Fields:      convertWASMMetadataFields(resp.Fields, s.logger, pluginID),
		Tags:        resp.Tags,
	}, nil
}

func convertWASMMetadataFields(in []wasmrt.CatalogMetadataField, logger *slog.Logger, pluginID string) []store.MediaField {
	if len(in) == 0 {
		return nil
	}
	out := make([]store.MediaField, 0, len(in))
	for _, f := range in {
		name := strings.TrimSpace(f.Name)
		if name == "" {
			continue
		}
		typ := store.EntityFieldType(strings.ToLower(strings.TrimSpace(f.Type)))
		if typ == "" {
			typ = store.EntityFieldText
		}
		switch typ {
		case store.EntityFieldText, store.EntityFieldURL:
			out = append(out, store.MediaField{Name: name, Type: typ, Text: f.Text})
		case store.EntityFieldNumber:
			out = append(out, store.MediaField{Name: name, Type: typ, Number: f.Number})
		case store.EntityFieldFlag:
			out = append(out, store.MediaField{Name: name, Type: typ, Flag: f.Flag})
		case store.EntityFieldDate:
			parsed, ok := parseWASMMetadataDate(f)
			if !ok {
				if logger != nil {
					logger.Debug("skipping WASM metadata date field without valid timestamp", "plugin", pluginID, "field", name)
				}
				continue
			}
			out = append(out, store.MediaField{Name: name, Type: typ, Date: parsed})
		default:
			if logger != nil {
				logger.Debug("skipping WASM metadata field with unsupported type", "plugin", pluginID, "field", name, "type", string(typ))
			}
		}
	}
	return out
}

func parseWASMMetadataDate(f wasmrt.CatalogMetadataField) (time.Time, bool) {
	if f.Date != nil && !f.Date.IsZero() {
		return f.Date.UTC(), true
	}
	raw := strings.TrimSpace(f.Text)
	if raw == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

const (
	defaultWASMParserTimeout      = 10 * time.Second
	defaultWASMBatchParserTimeout = 30 * time.Second
	defaultWASMScorerThreshold    = 0.8
)

type wasmScanParser struct {
	host      *wasmrt.Host
	pluginID  sdk.ID
	libraryID store.LibraryID
	logger    *slog.Logger
}

func (p *wasmScanParser) Parse(path string, probe scanpkg.ParseProbe) (sdk.ParsedMedia, bool) {
	if p == nil || p.host == nil {
		return sdk.ParsedMedia{}, false
	}
	ctx, cancel := context.WithTimeout(wasmrt.WithLibraryID(context.Background(), string(p.libraryID)), defaultWASMParserTimeout)
	defer cancel()
	parsed, matched, err := p.host.ParseFilename(ctx, p.pluginID, string(p.libraryID), path, probe)
	if err != nil {
		if p.logger != nil {
			p.logger.Warn("WASM parser invocation failed", "plugin", p.pluginID, "library", p.libraryID, "error", err)
		}
		return sdk.ParsedMedia{}, false
	}
	return parsed, matched
}

func (p *wasmScanParser) ParseDirectory(_ string, probes map[string]scanpkg.ParseProbe, hasMediaSubdirs bool) (map[string]scanpkg.ParsedMedia, string, bool) {
	if p == nil || p.host == nil || hasMediaSubdirs || len(probes) == 0 {
		return nil, "", false
	}
	paths := make([]string, 0, len(probes))
	for path := range probes {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	items := make([]wasmrt.ParseFilenameRequest, len(paths))
	for i, path := range paths {
		items[i] = wasmrt.ParseFilenameRequest{
			Path:  path,
			Probe: probes[path],
		}
	}
	ctx, cancel := context.WithTimeout(wasmrt.WithLibraryID(context.Background(), string(p.libraryID)), defaultWASMBatchParserTimeout)
	defer cancel()
	results, err := p.host.ParseFilenameBatch(ctx, p.pluginID, string(p.libraryID), items)
	if err != nil {
		if p.logger != nil {
			p.logger.Warn("WASM batch parser invocation failed", "plugin", p.pluginID, "library", p.libraryID, "error", err)
		}
		return nil, "", false
	}
	parsed := make(map[string]scanpkg.ParsedMedia, len(results))
	for i, res := range results {
		if res.Matched {
			parsed[paths[i]] = res.Parsed
		}
	}
	return parsed, "", len(parsed) != 0
}

func wasmDynamicParserLookup(host *wasmrt.Host, logger *slog.Logger) func(string, store.LibraryID) (scanpkg.FilenameParser, bool) {
	if host == nil {
		return nil
	}
	return func(pluginID string, libraryID store.LibraryID) (scanpkg.FilenameParser, bool) {
		id := sdk.ID(pluginID)
		if !host.HasCapability(id, "parser") {
			return nil, false
		}
		return &wasmScanParser{
			host:      host,
			pluginID:  id,
			libraryID: libraryID,
			logger:    logger,
		}, true
	}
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
	return s.ScoreWithLibrary(context.Background(), "", candidate, parsed)
}

func (s *wasmMatchScorer) ScoreWithLibrary(ctx context.Context, libraryID store.LibraryID, candidate plugin.Candidate, parsed plugin.ParsedMedia) float64 {
	if s == nil || s.host == nil {
		return 0
	}
	callCtx := wasmrt.WithLibraryID(ctx, string(libraryID))
	score, err := s.host.ScoreCandidate(callCtx, s.pluginID, string(libraryID), candidate, parsed)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("WASM match scorer failed", "plugin", s.pluginID, "library", libraryID, "error", err)
		}
		return 0
	}
	return score
}

func (s *wasmMatchScorer) ScoreBatch(ctx context.Context, libraryID store.LibraryID, candidates []plugin.Candidate, parsed plugin.ParsedMedia) []float64 {
	if s == nil || s.host == nil || len(candidates) == 0 {
		return nil
	}
	items := make([]wasmrt.ScoreCandidateRequest, len(candidates))
	for i, candidate := range candidates {
		items[i] = wasmrt.ScoreCandidateRequest{
			Candidate: candidate,
			Parsed:    parsed,
		}
	}
	callCtx := wasmrt.WithLibraryID(ctx, string(libraryID))
	scores, err := s.host.ScoreCandidateBatch(callCtx, s.pluginID, string(libraryID), items)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("WASM batch match scorer failed", "plugin", s.pluginID, "library", libraryID, "error", err)
		}
		return nil
	}
	return scores
}

func wasmDynamicScorerLookup(host *wasmrt.Host, logger *slog.Logger) func(string) (identify.MatchScorer, float64, bool) {
	if host == nil {
		return nil
	}
	return func(pluginID string) (identify.MatchScorer, float64, bool) {
		id := sdk.ID(pluginID)
		if !host.HasCapability(id, "scorer") {
			return nil, 0, false
		}
		threshold := defaultWASMScorerThreshold
		if manifest, ok := host.ManifestFor(id); ok && manifest.ScorerThreshold > 0 {
			threshold = manifest.ScorerThreshold
		}
		return &wasmMatchScorer{
			host:     host,
			pluginID: id,
			logger:   logger,
		}, threshold, true
	}
}

type wasmWebhookFormatter struct {
	host     *wasmrt.Host
	pluginID sdk.ID
	format   webhook.Format
}

func wasmLegacyWebhookFormatSlug(id sdk.ID) webhook.Format {
	raw := wasmWebhookPrefix + strings.ToLower(strings.TrimSpace(string(id)))
	var b strings.Builder
	for i := 0; i < len(raw) && b.Len() < wasmWebhookMaxSlug; i++ {
		c := raw[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || (c == '-' && b.Len() > 0) {
			b.WriteByte(c)
		}
	}
	slug := strings.TrimRight(b.String(), "-")
	if slug == "" || slug == strings.TrimRight(wasmWebhookPrefix, "-") {
		return webhook.Format("wasm-addon")
	}
	return webhook.Format(slug)
}

func wasmWebhookFormatSlug(id sdk.ID) webhook.Format {
	return webhook.Format(wasmPrefixedSlug(wasmWebhookPrefix, id, wasmWebhookMaxSlug))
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
	var ids []sdk.ID
	reserved := map[webhook.Format]bool{}
	legacyCount := map[webhook.Format]int{}
	for _, id := range host.LoadedIDs() {
		if !host.HasCapability(id, "webhook") {
			continue
		}
		ids = append(ids, id)
		reserved[wasmWebhookFormatSlug(id)] = true
		legacyCount[wasmLegacyWebhookFormatSlug(id)]++
	}
	out := make([]webhook.Formatter, 0, len(ids)*2)
	for _, id := range ids {
		hashed := wasmWebhookFormatSlug(id)
		out = append(out, &wasmWebhookFormatter{
			host:     host,
			pluginID: id,
			format:   hashed,
		})
		// Preserve unambiguous unsuffixed legacy slugs so existing saved
		// endpoints keep running across upgrades without colliding with either
		// another legacy alias or any plugin's primary hash-suffixed slug.
		legacy := wasmLegacyWebhookFormatSlug(id)
		if legacy != hashed && !reserved[legacy] && legacyCount[legacy] == 1 {
			out = append(out, &wasmWebhookFormatter{
				host:     host,
				pluginID: id,
				format:   legacy,
			})
		}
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
