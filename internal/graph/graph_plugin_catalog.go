//go:build !beamfall_appstore

package graph

import (
	"context"
	"encoding/base64"
	"errors"
	"sort"
	"strconv"
	"strings"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// PluginRegistryKeyInfo exposes one configured registry key pin in the Admin GraphQL API.
type PluginRegistryKeyInfo struct {
	KID       string `json:"kid"`
	PublicKey string `json:"publicKey"`
}

// PluginRegistrySourceInfo describes one configured plugin registry source.
type PluginRegistrySourceInfo struct {
	ID              string                  `json:"id"`
	Name            string                  `json:"name"`
	BaseURL         string                  `json:"baseURL"`
	CatalogURL      string                  `json:"catalogURL,omitempty"`
	RevocationsURL  string                  `json:"revocationsURL,omitempty"`
	PublicKeys      []PluginRegistryKeyInfo `json:"publicKeys"`
	AuthorKeys      []PluginRegistryKeyInfo `json:"authorKeys"`
	ChecksVersion   string                  `json:"checksVersion,omitempty"`
	AllowThirdParty bool                    `json:"allowThirdParty"`
	AllowUnsigned   bool                    `json:"allowUnsigned"`
	AllowLocal      bool                    `json:"allowLocal"`
	Official        bool                    `json:"official"`
	Enabled         bool                    `json:"enabled"`
}

// PluginRegistryConfigInfo reports the persisted plugin registry configuration and staging state.
type PluginRegistryConfigInfo struct {
	OfflineMode    bool                       `json:"offlineMode"`
	Registries     []PluginRegistrySourceInfo `json:"registries"`
	HistoryCount   int                        `json:"historyCount"`
	PendingRestart bool                       `json:"pendingRestart"`
}

// PluginCatalogEntryInfo describes one catalog entry annotated with local install state.
type PluginCatalogEntryInfo struct {
	RegistryID       string `json:"registryID"`
	PluginID         string `json:"pluginID"`
	Version          string `json:"version"`
	SDKFloor         string `json:"sdkFloor"`
	SDKCeiling       string `json:"sdkCeiling"`
	DeliveryRef      string `json:"deliveryRef"`
	ArtifactSHA256   string `json:"artifactSHA256"`
	License          string `json:"license"`
	Official         bool   `json:"official"`
	Installed        bool   `json:"installed"`
	UpdateAvailable  bool   `json:"updateAvailable"`
	InstalledVersion string `json:"installedVersion,omitempty"`
	Staged           bool   `json:"staged"`
	Stale            bool   `json:"stale"`
}

// PluginCatalogResultInfo wraps catalog lookup results with offline/staleness metadata.
type PluginCatalogResultInfo struct {
	Stale       bool                     `json:"stale"`
	OfflineMode bool                     `json:"offlineMode"`
	Entries     []PluginCatalogEntryInfo `json:"entries"`
}

// PluginInstallResultInfo summarizes a staged install, sideload, removal, or rollback action.
type PluginInstallResultInfo struct {
	PluginID       string `json:"pluginID"`
	Version        string `json:"version"`
	ArtifactSHA256 string `json:"artifactSHA256"`
	Origin         string `json:"origin"`
	Provenance     string `json:"provenance"`
	TrustState     string `json:"trustState"`
	PendingRestart bool   `json:"pendingRestart"`
	HistoryCount   int    `json:"historyCount"`
}

func (h *Handler) requireAddonManager() (*plugin.AddonManager, error) {
	if h.addonManager == nil {
		return nil, clientError("plugin addon manager is unavailable on this server")
	}
	return h.addonManager, nil
}

func sortedRegistryKeyInfo(raw map[string]string) []PluginRegistryKeyInfo {
	keys := make([]PluginRegistryKeyInfo, 0, len(raw))
	for kid, pub := range raw {
		keys = append(keys, PluginRegistryKeyInfo{KID: kid, PublicKey: pub})
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].KID < keys[j].KID })
	return keys
}

func (h *Handler) registryConfigInfo(mgr *plugin.AddonManager, cfg plugin.RegistryConfig) (PluginRegistryConfigInfo, error) {
	historyCount, err := mgr.HistoryCount()
	if err != nil {
		return PluginRegistryConfigInfo{}, err
	}
	regs := make([]PluginRegistrySourceInfo, 0, len(cfg.Registries))
	for _, r := range cfg.Registries {
		regs = append(regs, PluginRegistrySourceInfo{
			ID:              r.ID,
			Name:            r.Name,
			BaseURL:         r.BaseURL,
			CatalogURL:      r.CatalogURL,
			RevocationsURL:  r.RevocationsURL,
			PublicKeys:      sortedRegistryKeyInfo(r.PublicKeys),
			AuthorKeys:      sortedRegistryKeyInfo(r.AuthorKeys),
			ChecksVersion:   r.ChecksVersion,
			AllowThirdParty: r.AllowThirdParty,
			AllowUnsigned:   r.AllowUnsigned,
			AllowLocal:      r.AllowLocal,
			Official:        mgr.IsOfficialRegistry(r),
			Enabled:         r.Enabled,
		})
	}
	return PluginRegistryConfigInfo{
		OfflineMode:    cfg.OfflineMode,
		Registries:     regs,
		HistoryCount:   historyCount,
		PendingRestart: mgr.HasPendingStaged(),
	}, nil
}

func (h *Handler) pluginRegistries(_ context.Context, _ request) (PluginRegistryConfigInfo, error) {
	mgr, err := h.requireAddonManager()
	if err != nil {
		return PluginRegistryConfigInfo{}, err
	}
	cfg, err := mgr.Config()
	if err != nil {
		return PluginRegistryConfigInfo{}, pluginCatalogClientError(err)
	}
	return h.registryConfigInfo(mgr, cfg)
}

func (h *Handler) fetchPluginRegistryKeys(ctx context.Context, req request) ([]PluginRegistryKeyInfo, error) {
	mgr, err := h.requireAddonManager()
	if err != nil {
		return nil, err
	}
	rawURL := trimmedVariable(req, "url")
	if rawURL == "" {
		return nil, clientError("url is required")
	}
	v := newVars(req)
	allowLocal, _ := v.Bool("allowLocal")
	if err := v.Err(); err != nil {
		return nil, err
	}
	keys, err := mgr.FetchRegistryKeysWithOptions(ctx, rawURL, allowLocal)
	if err != nil {
		return nil, pluginCatalogClientError(err)
	}
	return sortedRegistryKeyInfo(keys), nil
}

func (h *Handler) pluginCatalog(ctx context.Context, req request) (PluginCatalogResultInfo, error) {
	mgr, err := h.requireAddonManager()
	if err != nil {
		return PluginCatalogResultInfo{}, err
	}
	registryID := trimmedVariable(req, "registryID")
	v := newVars(req)
	refresh := true
	if flag, ok := v.Bool("refresh"); ok {
		refresh = flag
	}
	if err := v.Err(); err != nil {
		return PluginCatalogResultInfo{}, err
	}
	cfg, err := mgr.Config()
	if err != nil {
		return PluginCatalogResultInfo{}, pluginCatalogClientError(err)
	}
	entries, stale, err := mgr.Catalog(ctx, registryID, refresh)
	if err != nil && len(entries) == 0 {
		return PluginCatalogResultInfo{}, pluginCatalogClientError(err)
	}
	wireEntries := make([]PluginCatalogEntryInfo, 0, len(entries))
	for _, item := range entries {
		wireEntries = append(wireEntries, PluginCatalogEntryInfo{
			RegistryID:       item.RegistryID,
			PluginID:         item.Entry.PluginID,
			Version:          item.Entry.Version,
			SDKFloor:         item.Entry.SDKFloor,
			SDKCeiling:       item.Entry.SDKCeiling,
			DeliveryRef:      item.Entry.DeliveryRef,
			ArtifactSHA256:   item.Entry.ArtifactSHA256,
			License:          item.Entry.Legal.LicenseExpression,
			Official:         item.Official,
			Installed:        item.Installed,
			InstalledVersion: item.InstalledVersion,
			UpdateAvailable:  item.UpdateAvailable,
			Staged:           item.Staged,
			Stale:            item.Stale,
		})
	}
	return PluginCatalogResultInfo{
		Stale:       stale,
		OfflineMode: cfg.OfflineMode,
		Entries:     wireEntries,
	}, nil
}

func (h *Handler) setPluginRegistries(ctx context.Context, scope auth.Scope, req request) (PluginRegistryConfigInfo, error) {
	mgr, err := h.requireAddonManager()
	if err != nil {
		return PluginRegistryConfigInfo{}, err
	}
	cfg, err := mgr.Config()
	if err != nil {
		return PluginRegistryConfigInfo{}, pluginCatalogClientError(err)
	}
	v := newVars(req)
	if offline, ok := v.Bool("offlineMode"); ok {
		cfg.OfflineMode = offline
	}
	if err := v.Err(); err != nil {
		return PluginRegistryConfigInfo{}, err
	}
	if rawRegs, present := req.Variables["registries"]; present && rawRegs != nil {
		items, ok := rawRegs.([]any)
		if !ok {
			return PluginRegistryConfigInfo{}, clientError("registries must be a list")
		}
		existingAllowLocal := make(map[string]bool, len(cfg.Registries))
		for _, r := range cfg.Registries {
			existingAllowLocal[r.ID] = r.AllowLocal
		}
		parsedRegs := make([]plugin.RegistrySource, 0, len(items))
		for _, rawItem := range items {
			obj, ok := rawItem.(map[string]any)
			if !ok {
				return PluginRegistryConfigInfo{}, clientError("each registry entry must be an object")
			}
			src, err := parseRegistrySourceVar(obj, existingAllowLocal)
			if err != nil {
				return PluginRegistryConfigInfo{}, err
			}
			parsedRegs = append(parsedRegs, src)
		}
		cfg.Registries = parsedRegs
	}
	saved, err := mgr.SaveConfig(cfg)
	if err != nil {
		return PluginRegistryConfigInfo{}, pluginCatalogClientError(err)
	}
	if err := h.logActivity(ctx, scope, store.ActivityConfigUpdate, "plugin_registries", "", ""); err != nil {
		return PluginRegistryConfigInfo{}, err
	}
	return h.registryConfigInfo(mgr, saved)
}

func parseRegistryKeyVar(raw any, fieldName string) (map[string]string, error) {
	var keys map[string]string
	switch rawKeys := raw.(type) {
	case map[string]any:
		keys = make(map[string]string, len(rawKeys))
		for kid, rawVal := range rawKeys {
			val, _ := rawVal.(string)
			keys[kid] = val
		}
	case []any:
		keys = make(map[string]string, len(rawKeys))
		for _, item := range rawKeys {
			entry, ok := item.(map[string]any)
			if !ok {
				return nil, clientError(fieldName + " entries must be objects")
			}
			kid, _ := entry["kid"].(string)
			pub, _ := entry["publicKey"].(string)
			if kid != "" || pub != "" {
				keys[kid] = pub
			}
		}
	case nil:
	default:
		return nil, clientError(fieldName + " must be a map or list")
	}
	return keys, nil
}

func parseRegistrySourceVar(obj map[string]any, existingAllowLocal map[string]bool) (plugin.RegistrySource, error) {
	strField := func(key string) string {
		s, _ := obj[key].(string)
		return strings.TrimSpace(s)
	}
	boolField := func(key string, def bool) bool {
		b, ok := obj[key].(bool)
		if !ok {
			return def
		}
		return b
	}
	publicKeys, err := parseRegistryKeyVar(obj["publicKeys"], "publicKeys")
	if err != nil {
		return plugin.RegistrySource{}, err
	}
	authorKeys, err := parseRegistryKeyVar(obj["authorKeys"], "authorKeys")
	if err != nil {
		return plugin.RegistrySource{}, err
	}
	id := strField("id")
	allowLocal := existingAllowLocal[id]
	if raw, present := obj["allowLocal"]; present && raw != nil {
		b, ok := raw.(bool)
		if !ok {
			return plugin.RegistrySource{}, clientError("allowLocal must be a boolean")
		}
		allowLocal = b
	}
	return plugin.RegistrySource{
		ID:              id,
		Name:            strField("name"),
		BaseURL:         strField("baseURL"),
		CatalogURL:      strField("catalogURL"),
		RevocationsURL:  strField("revocationsURL"),
		PublicKeys:      publicKeys,
		AuthorKeys:      authorKeys,
		ChecksVersion:   strField("checksVersion"),
		AllowThirdParty: boolField("allowThirdParty", false),
		AllowUnsigned:   boolField("allowUnsigned", false),
		AllowLocal:      allowLocal,
		Enabled:         boolField("enabled", true),
	}, nil
}

func (h *Handler) installPluginFromCatalog(ctx context.Context, scope auth.Scope, req request) (PluginInstallResultInfo, error) {
	mgr, err := h.requireAddonManager()
	if err != nil {
		return PluginInstallResultInfo{}, err
	}
	pluginID := pluginIDVariable(req)
	if pluginID == "" {
		return PluginInstallResultInfo{}, clientError("pluginID is required")
	}
	registryID := trimmedVariable(req, "registryID")
	version := trimmedVariable(req, "version")
	confirm := boolVar(req, "confirm")

	entry, err := mgr.InstallFromCatalogWithOptions(ctx, plugin.CatalogInstallOptions{
		RegistryID: registryID,
		PluginID:   pluginID,
		Version:    version,
		Confirm:    confirm,
	})
	if err != nil {
		return PluginInstallResultInfo{}, pluginCatalogClientError(err)
	}
	if err := h.logActivity(ctx, scope, store.ActivityPluginUpdate, "plugin", pluginID, ""); err != nil {
		return PluginInstallResultInfo{}, err
	}
	histCount, err := mgr.HistoryCount()
	if err != nil {
		return PluginInstallResultInfo{}, err
	}
	ver := version
	if entry.Catalog != nil && entry.Catalog.Version != "" {
		ver = entry.Catalog.Version
	}
	return PluginInstallResultInfo{
		PluginID:       pluginID,
		Version:        ver,
		ArtifactSHA256: entry.ArtifactSHA256,
		Origin:         string(entry.Origin),
		Provenance:     string(entry.Provenance),
		TrustState:     string(entry.Trust.State),
		PendingRestart: mgr.HasPendingStaged(),
		HistoryCount:   histCount,
	}, nil
}

func (h *Handler) sideloadPlugin(ctx context.Context, scope auth.Scope, req request) (PluginInstallResultInfo, error) {
	mgr, err := h.requireAddonManager()
	if err != nil {
		return PluginInstallResultInfo{}, err
	}
	rawArtifact := strings.TrimSpace(stringVar(req, "artifact"))
	if rawArtifact == "" {
		return PluginInstallResultInfo{}, clientError("artifact is required")
	}
	if !boolVar(req, "confirm") {
		return PluginInstallResultInfo{}, clientError("sideload requires explicit confirmation (confirm: true)")
	}
	artifact, err := decodeArtifactPayload(rawArtifact)
	if err != nil {
		return PluginInstallResultInfo{}, clientError("invalid artifact encoding")
	}
	var envelope []byte
	if rawEnv := strings.TrimSpace(stringVar(req, "envelope")); rawEnv != "" {
		envelope, err = decodeArtifactPayload(rawEnv)
		if err != nil {
			return PluginInstallResultInfo{}, clientError("invalid envelope encoding")
		}
	}
	entry, err := mgr.Sideload(artifact, envelope, true)
	if err != nil {
		return PluginInstallResultInfo{}, pluginCatalogClientError(err)
	}
	var pluginID, ver string
	for _, item := range mustListInstalledIgnoringError(mgr) {
		if item.ArtifactSHA256 == entry.ArtifactSHA256 {
			pluginID = item.PluginID
			ver = item.Version
			break
		}
	}
	if err := h.logActivity(ctx, scope, store.ActivityPluginUpdate, "plugin", pluginID, ""); err != nil {
		return PluginInstallResultInfo{}, err
	}
	histCount, err := mgr.HistoryCount()
	if err != nil {
		return PluginInstallResultInfo{}, err
	}
	return PluginInstallResultInfo{
		PluginID:       pluginID,
		Version:        ver,
		ArtifactSHA256: entry.ArtifactSHA256,
		Origin:         string(entry.Origin),
		Provenance:     string(entry.Provenance),
		TrustState:     string(entry.Trust.State),
		PendingRestart: mgr.HasPendingStaged(),
		HistoryCount:   histCount,
	}, nil
}

func (h *Handler) removeInstalledPlugin(ctx context.Context, scope auth.Scope, req request) (PluginInstallResultInfo, error) {
	mgr, err := h.requireAddonManager()
	if err != nil {
		return PluginInstallResultInfo{}, err
	}
	pluginID := pluginIDVariable(req)
	if pluginID == "" {
		return PluginInstallResultInfo{}, clientError("pluginID is required")
	}
	if !boolVar(req, "confirm") {
		return PluginInstallResultInfo{}, clientError("plugin removal requires confirmation (confirm: true)")
	}
	if err := mgr.Remove(plugin.ID(pluginID)); err != nil {
		return PluginInstallResultInfo{}, pluginCatalogClientError(err)
	}
	if err := h.logActivity(ctx, scope, store.ActivityPluginUninstall, "0", pluginID, ""); err != nil {
		return PluginInstallResultInfo{}, err
	}
	histCount, err := mgr.HistoryCount()
	if err != nil {
		return PluginInstallResultInfo{}, err
	}
	return PluginInstallResultInfo{
		PluginID:       pluginID,
		PendingRestart: mgr.HasPendingStaged(),
		HistoryCount:   histCount,
	}, nil
}

func (h *Handler) rollbackPlugin(ctx context.Context, scope auth.Scope, req request) (PluginInstallResultInfo, error) {
	mgr, err := h.requireAddonManager()
	if err != nil {
		return PluginInstallResultInfo{}, err
	}
	if !boolVar(req, "confirm") {
		return PluginInstallResultInfo{}, clientError("rollback requires confirmation (confirm: true)")
	}
	count, err := mgr.Rollback()
	if err != nil {
		return PluginInstallResultInfo{}, pluginCatalogClientError(err)
	}
	if err := h.logActivity(ctx, scope, store.ActivityPluginUpdate, "plugin_rollback", strconv.Itoa(count), ""); err != nil {
		return PluginInstallResultInfo{}, err
	}
	histCount, err := mgr.HistoryCount()
	if err != nil {
		return PluginInstallResultInfo{}, err
	}
	return PluginInstallResultInfo{
		Version:        strconv.Itoa(count),
		PendingRestart: mgr.HasPendingStaged(),
		HistoryCount:   histCount,
	}, nil
}

func (h *Handler) applyStagedPlugins(ctx context.Context, scope auth.Scope, _ request) (PluginHotReloadResultInfo, error) {
	if h.pluginHotReloader == nil {
		return PluginHotReloadResultInfo{}, clientError("plugin hot reload is unavailable on this server")
	}
	res, err := h.pluginHotReloader.ApplyStagedPlugins(ctx)
	if err != nil {
		return PluginHotReloadResultInfo{}, pluginCatalogClientError(err)
	}
	if err := h.logActivity(ctx, scope, store.ActivityPluginUpdate, "plugin_hot_reload", "", ""); err != nil {
		return PluginHotReloadResultInfo{}, err
	}
	if res.Loaded == nil {
		res.Loaded = []string{}
	}
	if res.Unloaded == nil {
		res.Unloaded = []string{}
	}
	if res.Reloaded == nil {
		res.Reloaded = []string{}
	}
	return res, nil
}

func (h *Handler) pluginDiagnostics(ctx context.Context, req request) ([]PluginDiagnosticsInfo, error) {
	if h.pluginDiagnosticsProvider == nil {
		return []PluginDiagnosticsInfo{}, nil
	}
	pluginID := pluginIDVariable(req)
	if pluginID != "" && h.pluginSuppressed(plugin.ID(pluginID)) {
		return []PluginDiagnosticsInfo{}, nil
	}
	items, err := h.pluginDiagnosticsProvider.PluginDiagnostics(ctx, pluginID)
	if err != nil {
		return nil, pluginCatalogClientError(err)
	}
	out := make([]PluginDiagnosticsInfo, 0, len(items))
	for _, item := range items {
		if h.pluginSuppressed(plugin.ID(item.PluginID)) {
			continue
		}
		if item.Capabilities == nil {
			item.Capabilities = []string{}
		}
		if item.RecentLogs == nil {
			item.RecentLogs = []PluginDiagnosticLogEntry{}
		}
		out = append(out, item)
	}
	return out, nil
}

func decodeArtifactPayload(encoded string) ([]byte, error) {
	if strings.HasPrefix(encoded, "{") {
		return []byte(encoded), nil
	}
	if raw, err := base64.StdEncoding.DecodeString(encoded); err == nil {
		return raw, nil
	}
	if raw, err := base64.RawStdEncoding.DecodeString(encoded); err == nil {
		return raw, nil
	}
	return base64.RawURLEncoding.DecodeString(encoded)
}

func mustListInstalledIgnoringError(mgr *plugin.AddonManager) []plugin.InstalledAddonInfo {
	items, err := mgr.ListInstalled()
	if err != nil {
		return nil
	}
	return items
}

func pluginCatalogClientError(err error) error {
	switch {
	case errors.Is(err, plugin.ErrOfflineMode):
		return clientError("plugin remote operation is disabled in offline mode")
	case errors.Is(err, plugin.ErrRegistryNotFound):
		return clientError("plugin registry not found")
	case errors.Is(err, plugin.ErrCatalogEntryNotFound):
		return clientError("plugin not found in enabled registries")
	case errors.Is(err, plugin.ErrInventoryNotFound):
		return clientError("unknown plugin")
	case errors.Is(err, plugin.ErrInventoryNoHistory):
		return clientError("no prior plugin inventory snapshot available for rollback")
	case errors.Is(err, plugin.ErrInventoryConfirmation):
		return clientError("plugin installation requires explicit confirmation")
	case errors.Is(err, plugin.ErrInventoryIncompatible):
		return clientError("plugin does not support this server's plugin SDK")
	case errors.Is(err, plugin.ErrInventoryIdentity):
		return clientError("plugin artifact metadata does not match bundle")
	case errors.Is(err, plugin.ErrArtifactRejected):
		return clientError("plugin artifact failed verification")
	case errors.Is(err, plugin.ErrCatalogCorrupt), errors.Is(err, plugin.ErrCatalogRollback):
		return clientError("plugin catalog failed integrity verification")
	case errors.Is(err, plugin.ErrRevocationCorrupt), errors.Is(err, plugin.ErrRevocationRollback):
		return clientError("plugin revocation list failed integrity verification")
	case errors.Is(err, plugin.ErrInvalidBFP), errors.Is(err, plugin.ErrTamperedBFP), errors.Is(err, plugin.ErrOversizedBFP), errors.Is(err, plugin.ErrInvalidBFPCap):
		return clientError("invalid plugin package")
	case errors.Is(err, plugin.ErrInvalidRegistryConfig):
		return clientError("invalid plugin registry configuration")
	case errors.Is(err, plugin.ErrInvalidRegistryEndpoint):
		return clientError("invalid plugin registry URL")
	case errors.Is(err, plugin.ErrInvalidRegistryKeys):
		return clientError("invalid plugin registry public keys")
	case errors.Is(err, plugin.ErrCatalogUnavailable):
		return clientError("plugin catalog unavailable")
	case errors.Is(err, plugin.ErrRevocationUnavailable):
		return clientError("plugin revocation list unavailable")
	case errors.Is(err, plugin.ErrRegistryUnavailable):
		return clientError("plugin registry unavailable")
	default:
		return err
	}
}
