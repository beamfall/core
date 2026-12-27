package graph

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// Console server config (ADR-0007 §4 Console enumeration, ADR-0013 §5). The
// graph half of the console-config feature: a manager-gated resolver that reads
// the server's runtime configuration and the per-plugin activation state, plus
// mutations to update config values and activate/deactivate plugins. All fields
// here are manager-gated in execute() (Console operations). The bootstrap,
// file/env-shaped config (internal/config) is intentionally NOT exposed or
// mutated here — only the database-owned operational state.

// ConsoleConfigInfo is the wire shape for the console runtime config plus the
// plugin-activation state. It carries operational settings only — never the
// bootstrap infra config (ports, data dir, secrets).
type ConsoleConfigInfo struct {
	// BackgroundWorkers is the resource-governor background worker-pool size
	//.
	BackgroundWorkers int `json:"backgroundWorkers"`
	// UpdateCheckEnabled is the opt-in version-check switch.
	// Default false: the check is inert (no outbound request, no telemetry —
	// invariant #5) until the operator opts in, typically in the setup wizard's
	// final step.
	UpdateCheckEnabled bool `json:"updateCheckEnabled"`
	// UpdateCheckChannel is the release channel the check reads ("stable" or
	// "beta").
	UpdateCheckChannel string `json:"updateCheckChannel"`
	// RemoteEnrollmentEnabled gates pairing-code and demo-grant enrollment from
	// off-LAN clients. Default false (no override → remote enrollment is
	// refused). When false, only local-network enrollments are accepted.
	RemoteEnrollmentEnabled bool `json:"remoteEnrollmentEnabled"`
	// ViewerPairingCodesDisabled refuses Viewer-role pairing codes (CORE-0393):
	// none can be minted and any already minted is refused at redemption.
	// Default false. Manager pairing and the demo Viewer enrollment stay on.
	ViewerPairingCodesDisabled bool `json:"viewerPairingCodesDisabled"`
	// LANViewerAutoJoin lets a device on the local network that asks to join
	// as a Viewer enroll on the owner Profile without an admin's Approve
	// (CORE-2067). Default false. When enabled, anyone on the Wi-Fi, guests included, can
	// then connect as a Viewer. It never grants manager, never applies to
	// relay or off-LAN requests, and is refused while Viewer pairing codes
	// are disabled.
	LANViewerAutoJoin   bool   `json:"lanViewerAutoJoin"`
	LANViewerSetupUntil string `json:"lanViewerSetupUntil"`
	// EventsRetentionDays is the operator-owned events.db compaction window.
	EventsRetentionDays int `json:"eventsRetentionDays"`
	// DeviceExpiryDays is the idle pairing lifetime. Zero disables revocation.
	DeviceExpiryDays int `json:"deviceExpiryDays"`
	// SessionLifetimeDays and AdminSessionMinutes are the owner-set lifetimes of
	// a sign-in session and of an Admin Session; 0 means it never expires.
	SessionLifetimeDays int `json:"sessionLifetimeDays"`
	AdminSessionMinutes int `json:"adminSessionMinutes"`
	// ObservabilityEnabled is ADR-0146's default-off OTel metrics toggle.
	ObservabilityEnabled bool `json:"observabilityEnabled"`
	// RemoteMaxBitrate is the server-wide playback bitrate cap, in bits per
	// second, for requests that do not come from the LAN (CORE-1717). 0
	// means no server-wide remote cap.
	RemoteMaxBitrate int `json:"remoteMaxBitrate"`
	// StripPhotoMetadata serves image-class Media direct bytes without EXIF,
	// XMP and IPTC location and device metadata (CORE-3805). Default true.
	StripPhotoMetadata bool `json:"stripPhotoMetadata"`
	// Plugins lists every available plugin (loaded at boot) with its current
	// Console activation state.
	Plugins []PluginActivationInfo `json:"plugins"`
}

type ObservabilityController interface {
	SetEnabled(context.Context, bool) error
}

func (h *Handler) SetObservabilityController(controller ObservabilityController) {
	h.observability = controller
}

// UninstallPluginDataResult returns the refreshed console config plus the
// irreversible purge count from the confirmed Uninstall.
type UninstallPluginDataResult struct {
	ConsoleConfigInfo
	Purged int `json:"purged"`
}

// PluginActivationInfo pairs an available plugin with its activation state. The
// id and display name come from the registry (what is AVAILABLE); active comes
// from the Console override in the database (default true when no override).
type PluginActivationInfo struct {
	ID            string                   `json:"id"`
	DisplayName   plugin.LocaleString      `json:"displayName"`
	Provenance    plugin.PluginProvenance  `json:"provenance"`
	TrustState    plugin.PluginTrustState  `json:"trustState"`
	Active        bool                     `json:"active"`
	ControlPolicy string                   `json:"controlPolicy,omitempty"`
	Config        []PluginConfigFieldInfo  `json:"config"`
	Permissions   []PluginPermissionInfo   `json:"permissions"`
	Status        []PluginStatusInfo       `json:"status"`
	Actions       []PluginActionDescriptor `json:"actions"`
	Scrapers      []PluginScraperInfo      `json:"scrapers"`
}

// PluginScraperInfo exposes plugin-declared scraper endpoints and the current
// secure-store state for the scraper's shared AuthRef. It never carries secret
// bytes or host-local secure-store errors.
type PluginScraperInfo struct {
	PluginID             string `json:"pluginID"`
	ScraperID            string `json:"scraperID"`
	DisplayName          string `json:"displayName"`
	Kind                 string `json:"kind"`
	Endpoint             string `json:"endpoint"`
	AuthRef              string `json:"authRef"`
	AuthStyle            string `json:"authStyle"`
	CredentialRequired   bool   `json:"credentialRequired"`
	CredentialConfigured bool   `json:"credentialConfigured"`
	CredentialStatus     string `json:"credentialStatus"`
	CredentialError      string `json:"credentialError,omitempty"`
	// Attribution is the credit the scraper's data source requires, as the
	// plugin declares it (CORE-1126).
	Attribution *MetadataAttributionInfo `json:"attribution,omitempty"`
	// CredentialHelp names what the owner enters for AuthRef and where to
	// get it, as the plugin declares it (CORE-1127). Never a secret value.
	CredentialHelp *PluginCredentialHelpInfo `json:"credentialHelp,omitempty"`
	// ClientAuth is the scraper's optional personal key, sent beside the
	// project key (CORE-4265, CORE-4277). Never a secret value.
	ClientAuth *PluginClientAuthInfo `json:"clientAuth,omitempty"`
}

// PluginCredentialHelpInfo presents a scraper credential that is not a plain
// API key: its label ("Subscriber PIN") and an optional https link to where
// the owner obtains it.
type PluginCredentialHelpInfo struct {
	Label     plugin.LocaleString `json:"label"`
	HelpURL   string              `json:"helpURL,omitempty"`
	HelpLabel plugin.LocaleString `json:"helpLabel,omitempty"`
	// SignupURL is where the owner signs up for a key, the same link a
	// setup credential field presents (CORE-4277).
	SignupURL string `json:"signupURL,omitempty"`
}

// PluginConfigConditionInfo declares when a config field is active based on
// another field's effective value.
type PluginConfigConditionInfo struct {
	Field  string `json:"field"`
	Equals string `json:"equals"`
}

// PluginScopedConfigInfo returns effective and override state for a plugin at a
// single requested config scope (server, library, or profile).
type PluginScopedConfigInfo struct {
	PluginID string                  `json:"pluginID"`
	Scope    string                  `json:"scope"`
	ScopeID  string                  `json:"scopeID,omitempty"`
	Fields   []PluginConfigFieldInfo `json:"fields"`
}

// PluginConfigFieldInfo is one typed, non-secret plugin setting plus its
// persisted value. Secrets stay behind AuthRef/secure-store seams.
type PluginConfigFieldInfo struct {
	Name            string                     `json:"name"`
	Type            string                     `json:"type"`
	Label           plugin.LocaleString        `json:"label"`
	Required        bool                       `json:"required"`
	Default         string                     `json:"default,omitempty"`
	Value           string                     `json:"value,omitempty"`
	Configured      bool                       `json:"configured"`
	Options         []PluginConfigOptionInfo   `json:"options,omitempty"`
	Description     plugin.LocaleString        `json:"description,omitempty"`
	Group           string                     `json:"group,omitempty"`
	Scopes          []string                   `json:"scopes,omitempty"`
	Advanced        bool                       `json:"advanced,omitempty"`
	Min             *float64                   `json:"min,omitempty"`
	Max             *float64                   `json:"max,omitempty"`
	Pattern         string                     `json:"pattern,omitempty"`
	MaxLength       int                        `json:"maxLength,omitempty"`
	VisibleWhen     *PluginConfigConditionInfo `json:"visibleWhen,omitempty"`
	EffectiveSource string                     `json:"effectiveSource,omitempty"`
	InheritedValue  string                     `json:"inheritedValue,omitempty"`
	Overridden      bool                       `json:"overridden,omitempty"`
}

type PluginConfigOptionInfo struct {
	Value string              `json:"value"`
	Label plugin.LocaleString `json:"label"`
}

type PluginPermissionInfo struct {
	Kind        string              `json:"kind"`
	Label       plugin.LocaleString `json:"label"`
	Description plugin.LocaleString `json:"description,omitempty"`
	HighRisk    bool                `json:"highRisk"`
}

type PluginStatusInfo struct {
	ID     string              `json:"id"`
	Label  plugin.LocaleString `json:"label"`
	State  string              `json:"state"`
	Detail string              `json:"detail,omitempty"`
}

type PluginActionDescriptor struct {
	ID                  string                  `json:"id"`
	Label               plugin.LocaleString     `json:"label"`
	Icon                string                  `json:"icon,omitempty"`
	Risk                string                  `json:"risk"`
	RequiredPermissions []string                `json:"requiredPermissions,omitempty"`
	InputFields         []PluginConfigFieldInfo `json:"inputFields,omitempty"`
	Confirmation        plugin.LocaleString     `json:"confirmation,omitempty"`
}

// ScraperCredentialInfo is the plugin-and-AuthRef-scoped credential state
// returned by credential mutations. Scrapers and importers within one plugin
// may share an AuthRef; activated bundles isolate the same local ref across
// different plugins.
type ScraperCredentialInfo struct {
	AuthRef              string   `json:"authRef"`
	CredentialConfigured bool     `json:"credentialConfigured"`
	CredentialStatus     string   `json:"credentialStatus"`
	CredentialError      string   `json:"credentialError,omitempty"`
	ScraperIDs           []string `json:"scraperIDs"`
}

// consoleConfig reads the console runtime config and the plugin-activation
// state. Plugin availability is the registry's boot-time set; activation is the
// database override (default-active for plugins with no row).
func (h *Handler) consoleConfig(ctx context.Context, _ auth.Scope, _ request) (ConsoleConfigInfo, error) {
	cfg, err := h.store.ConsoleConfig(ctx)
	if err != nil {
		return ConsoleConfigInfo{}, err
	}
	info := ConsoleConfigInfo{
		BackgroundWorkers:          cfg.BackgroundWorkers,
		UpdateCheckEnabled:         cfg.UpdateCheckEnabled,
		UpdateCheckChannel:         cfg.UpdateCheckChannel,
		RemoteEnrollmentEnabled:    cfg.RemoteEnrollmentEnabled,
		ViewerPairingCodesDisabled: cfg.ViewerPairingCodesDisabled,
		LANViewerAutoJoin:          cfg.LANViewerAutoJoin,
		LANViewerSetupUntil:        h.store.LANViewerSetupUntil(time.Now()),
		EventsRetentionDays:        cfg.EventsRetentionDays,
		DeviceExpiryDays:           cfg.DeviceExpiryDays,
		SessionLifetimeDays:        cfg.SessionLifetimeDays,
		AdminSessionMinutes:        cfg.AdminSessionMinutes,
		ObservabilityEnabled:       cfg.ObservabilityEnabled,
		RemoteMaxBitrate:           cfg.RemoteMaxBitrate,
		StripPhotoMetadata:         cfg.StripPhotoMetadata,
		Plugins:                    []PluginActivationInfo{},
	}
	overrides, err := h.store.PluginActivations(ctx)
	if err != nil {
		return ConsoleConfigInfo{}, err
	}
	if plugins := h.consolePlugins(); plugins != nil {
		for _, id := range h.unsuppressedPluginIDs(plugins) {
			bundle, ok := plugins.Bundle(id)
			if !ok {
				continue
			}
			active := true
			if state, has := overrides[string(id)]; has {
				active = state
			}
			standing, ok := plugins.Standing(id)
			if !ok {
				return ConsoleConfigInfo{}, fmt.Errorf("plugin %q has no loader standing", id)
			}
			pluginInfo, err := h.pluginActivationInfo(ctx, string(id), bundle, standing, active)
			if err != nil {
				return ConsoleConfigInfo{}, err
			}
			info.Plugins = append(info.Plugins, pluginInfo)
		}
	}
	for _, incompatible := range h.incompatiblePlugins {
		if h.pluginSuppressed(incompatible.Bundle.ID) {
			continue
		}
		pluginInfo, err := h.incompatiblePluginInfo(ctx, incompatible)
		if err != nil {
			return ConsoleConfigInfo{}, err
		}
		info.Plugins = append(info.Plugins, pluginInfo)
	}
	return info, nil
}

// incompatiblePluginInfo lists a stored plugin Core did not load because its SDK
// range excludes the embedded plugin SDK: inactive, with the reason as a status
// row, and with no runnable actions or scrapers.
func (h *Handler) incompatiblePluginInfo(ctx context.Context, incompatible plugin.IncompatiblePlugin) (PluginActivationInfo, error) {
	bundle := incompatible.Bundle
	pluginInfo, err := h.pluginActivationInfo(ctx, string(bundle.ID), bundle, incompatible.Standing, false)
	if err != nil {
		return PluginActivationInfo{}, err
	}
	pluginInfo.Status = []PluginStatusInfo{
		{ID: "activation", Label: plugin.L("Activation"), State: "disabled"},
		{ID: "sdk-compatibility", Label: plugin.L("Plugin SDK"), State: "incompatible", Detail: incompatible.Reason()},
	}
	pluginInfo.Actions = []PluginActionDescriptor{}
	pluginInfo.Scrapers = []PluginScraperInfo{}
	return pluginInfo, nil
}

// consoleManagedBundle resolves a plugin the Console can configure or uninstall:
// one this server ships, loaded or deactivated, or a stored plugin left
// unloaded because its SDK range excludes the embedded plugin SDK. Suppressed
// plugins are unknown.
func (h *Handler) consoleManagedBundle(id plugin.ID) (plugin.Bundle, bool) {
	if incompatible, found := h.incompatiblePlugin(id); found {
		return incompatible.Bundle, true
	}
	plugins := h.consolePlugins()
	if plugins == nil || h.pluginSuppressed(id) {
		return plugin.Bundle{}, false
	}
	return plugins.Bundle(id)
}

func (h *Handler) incompatiblePlugin(id plugin.ID) (plugin.IncompatiblePlugin, bool) {
	for _, incompatible := range h.incompatiblePlugins {
		if incompatible.Bundle.ID == id && !h.pluginSuppressed(id) {
			return incompatible, true
		}
	}
	return plugin.IncompatiblePlugin{}, false
}

func (h *Handler) pluginActivationInfo(ctx context.Context, pluginID string, bundle plugin.Bundle, standing plugin.PluginStanding, active bool) (PluginActivationInfo, error) {
	cfg, err := h.store.PluginConfigValues(ctx, pluginID)
	if err != nil {
		return PluginActivationInfo{}, err
	}
	controlPolicy := bundle.ControlPolicy
	if controlPolicy == "" {
		controlPolicy = "manager-enabled"
	}
	return PluginActivationInfo{
		ID:            pluginID,
		DisplayName:   bundle.DisplayName,
		Provenance:    standing.Provenance,
		TrustState:    standing.TrustState,
		Active:        active,
		ControlPolicy: controlPolicy,
		Config:        pluginConfigFieldInfo(bundle.ConfigFields, cfg),
		Permissions:   pluginPermissionInfo(bundle.Permissions),
		Status:        h.pluginStatusInfo(active, bundle),
		Actions:       pluginActionInfo(bundle.Actions),
		Scrapers:      h.pluginScraperInfo(pluginID, bundle),
	}, nil
}

// setConsoleConfig applies a partial console-config write and returns the
// resolved config (manager-gated in execute). Absent variables leave the stored
// value unchanged. A libraryIcon variable, with libraryID, instead sets or
// clears that Library's owner-chosen icon.
func (h *Handler) setConsoleConfig(ctx context.Context, scope auth.Scope, req request) (ConsoleConfigInfo, error) {
	v := newVars(req)
	var patch store.ConsoleConfigPatch
	has := false
	if number, ok := v.Number("backgroundWorkers"); ok {
		workers := int(number)
		patch.BackgroundWorkers = &workers
		has = true
	}
	if enabled, ok := v.Bool("updateCheckEnabled"); ok {
		patch.UpdateCheckEnabled = &enabled
		has = true
	}
	if channel, ok := v.String("updateCheckChannel"); ok {
		patch.UpdateCheckChannel = &channel
		has = true
	}
	if enabled, ok := v.Bool("remoteEnrollmentEnabled"); ok {
		patch.RemoteEnrollmentEnabled = &enabled
		has = true
	}
	if disabled, ok := v.Bool("viewerPairingCodesDisabled"); ok {
		patch.ViewerPairingCodesDisabled = &disabled
		has = true
	}
	if enabled, ok := v.Bool("lanViewerAutoJoin"); ok {
		patch.LANViewerAutoJoin = &enabled
		has = true
	}
	if number, ok := v.Number("eventsRetentionDays"); ok {
		days := int(number)
		patch.EventsRetentionDays = &days
		has = true
	}
	if number, ok := v.Number("deviceExpiryDays"); ok {
		days := int(number)
		if number != float64(days) {
			return ConsoleConfigInfo{}, store.ValidationError("whole days required")
		}
		patch.DeviceExpiryDays = &days
		has = true
	}
	if number, ok := v.Number("sessionLifetimeDays"); ok {
		days := int(number)
		patch.SessionLifetimeDays = &days
		has = true
	}
	if number, ok := v.Number("adminSessionMinutes"); ok {
		minutes := int(number)
		patch.AdminSessionMinutes = &minutes
		has = true
	}
	if enabled, ok := v.Bool("observabilityEnabled"); ok {
		patch.ObservabilityEnabled = &enabled
		has = true
	}
	if number, ok := v.Number("remoteMaxBitrate"); ok {
		limit := remoteMaxBitrateVariable(number)
		patch.RemoteMaxBitrate = &limit
		has = true
	}
	if enabled, ok := v.Bool("stripPhotoMetadata"); ok {
		patch.StripPhotoMetadata = &enabled
		has = true
	}
	start, setSetup := v.Bool("lanViewerSetup")
	libraryIcon, setLibraryIcon := v.String("libraryIcon")
	if err := v.Err(); err != nil {
		return ConsoleConfigInfo{}, err
	}
	if setLibraryIcon {
		// A Library icon is its own audited write (CORE-1200): it never rides
		// along with other settings, so one call cannot half-apply.
		if has || setSetup {
			return ConsoleConfigInfo{}, clientError("libraryIcon cannot be combined with other console config")
		}
		if err := h.setLibraryIcon(ctx, scope, trimmedVariable(req, "libraryID"), libraryIcon); err != nil {
			return ConsoleConfigInfo{}, err
		}
		return h.consoleConfig(ctx, scope, req)
	}
	if setSetup {
		if has {
			return ConsoleConfigInfo{}, clientError("change local setup separately")
		}
		if err := h.store.SetLANViewerSetup(ctx, start, time.Now()); err != nil {
			return ConsoleConfigInfo{}, err
		}
		if err := h.logActivity(ctx, scope, store.ActivityConfigUpdate, "console", "", ""); err != nil {
			return ConsoleConfigInfo{}, err
		}
		return h.consoleConfig(ctx, scope, req)
	}
	if !has {
		return ConsoleConfigInfo{}, clientError("no console config to update")
	}
	if _, err := h.store.SetConsoleConfig(ctx, patch, time.Now().UTC()); err != nil {
		return ConsoleConfigInfo{}, err
	}
	if patch.ObservabilityEnabled != nil && h.observability != nil {
		if err := h.observability.SetEnabled(ctx, *patch.ObservabilityEnabled); err != nil {
			return ConsoleConfigInfo{}, err
		}
	}
	if err := h.logActivity(ctx, scope, store.ActivityConfigUpdate, "console", "", ""); err != nil {
		return ConsoleConfigInfo{}, err
	}
	return h.consoleConfig(ctx, scope, req)
}

func (h *Handler) pluginScraperInfo(pluginID string, bundle plugin.Bundle) []PluginScraperInfo {
	items := make([]PluginScraperInfo, 0, len(bundle.Scrapers))
	for _, scraper := range bundle.Scrapers {
		status := h.scraperCredentialStatus(scraper.AuthRef)
		authStyle := scraper.AuthStyle
		if scraper.AuthRef != "" && authStyle == "" {
			authStyle = "bearer"
		}
		items = append(items, PluginScraperInfo{
			PluginID:             pluginID,
			ScraperID:            scraper.ID,
			DisplayName:          scraper.DisplayName.Resolve(""),
			Kind:                 scraper.Kind,
			Endpoint:             scraper.Endpoint,
			AuthRef:              scraper.AuthRef,
			AuthStyle:            authStyle,
			CredentialRequired:   h.scraperCredentialRequired(bundle, scraper),
			CredentialConfigured: status.configured,
			CredentialStatus:     status.status,
			CredentialError:      status.err,
			Attribution:          scraperAttributionInfo(scraper),
			CredentialHelp:       h.scraperCredentialHelp(scraper),
			ClientAuth:           h.clientAuthInfo(scraper),
		})
	}
	return items
}

// scraperCredentialRequired reports whether identification needs scraper's
// key (CORE-2311). A key is optional when the plugin marks it OptionalAuth, or
// when another searchable scraper of the same plugin and implied class works
// without a key or with one already usable (a saved key or a build's default
// key): the TV class matches through the default TMDB key, so a TheTVDB PIN is
// never "needed".
func (h *Handler) scraperCredentialRequired(bundle plugin.Bundle, scraper plugin.ScraperSpec) bool {
	if scraper.AuthRef == "" || scraper.OptionalAuth {
		return false
	}
	class := scraperImpliedClass(scraper)
	for _, other := range bundle.Scrapers {
		if other.ID == scraper.ID || other.AuthRef == scraper.AuthRef {
			continue
		}
		if other.SearchTemplate == "" || other.CandidateIDPath == "" || scraperImpliedClass(other) != class {
			continue
		}
		if other.AuthRef == "" || h.scraperCredentialStatus(other.AuthRef).configured {
			return false
		}
	}
	return true
}

// scraperImpliedClass is the media class a scraper identifies, as the
// identification pipeline reads it.
func scraperImpliedClass(scraper plugin.ScraperSpec) string {
	if class, ok := scraper.ImpliedMediaFields["media.class"]; ok {
		return class
	}
	return scraper.ImpliedMediaFields["class"]
}

// scraperCredentialHelp returns the plugin's presentation for scraper's
// AuthRef, or nil when it declares none or has no AuthRef.
func (h *Handler) scraperCredentialHelp(scraper plugin.ScraperSpec) *PluginCredentialHelpInfo {
	extensions := plugin.ScraperExtensionsOf
	if h.scraperExtensions != nil {
		extensions = h.scraperExtensions
	}
	if scraper.AuthRef == "" {
		return nil
	}
	return credentialHelpInfo(extensions(scraper).CredentialHelp)
}

func pluginConfigFieldInfo(fields []plugin.ConfigFieldSpec, values map[string]string) []PluginConfigFieldInfo {
	items := make([]PluginConfigFieldInfo, 0, len(fields))
	for _, field := range fields {
		value, configured := values[field.Name]
		effectiveSource := ""
		if configured {
			effectiveSource = string(plugin.ConfigScopeServer)
		} else {
			value = field.Default
			if value != "" {
				effectiveSource = "default"
			}
		}
		items = append(items, pluginConfigFieldItem(field, value, configured, effectiveSource, field.Default, configured))
	}
	return items
}

func pluginScopedConfigFieldInfo(resolved []plugin.ResolvedConfigField) []PluginConfigFieldInfo {
	items := make([]PluginConfigFieldInfo, 0, len(resolved))
	for _, entry := range resolved {
		items = append(items, pluginConfigFieldItem(
			entry.Spec,
			entry.EffectiveValue,
			entry.ScopeConfigured,
			entry.EffectiveSource,
			entry.InheritedValue,
			entry.Overridden,
		))
	}
	return items
}

func pluginConfigFieldItem(
	field plugin.ConfigFieldSpec,
	value string,
	configured bool,
	effectiveSource string,
	inheritedValue string,
	overridden bool,
) PluginConfigFieldInfo {
	var visibleWhen *PluginConfigConditionInfo
	if field.VisibleWhen != nil {
		visibleWhen = &PluginConfigConditionInfo{
			Field:  field.VisibleWhen.Field,
			Equals: field.VisibleWhen.Equals,
		}
	}
	return PluginConfigFieldInfo{
		Name:            field.Name,
		Type:            field.Type,
		Label:           field.Label,
		Required:        field.Required,
		Default:         field.Default,
		Value:           value,
		Configured:      configured,
		Options:         pluginConfigOptionInfo(field.Options),
		Description:     field.Description,
		Group:           field.Group,
		Scopes:          plugin.EffectiveConfigScopes(field),
		Advanced:        field.Advanced,
		Min:             field.Min,
		Max:             field.Max,
		Pattern:         field.Pattern,
		MaxLength:       field.MaxLength,
		VisibleWhen:     visibleWhen,
		EffectiveSource: effectiveSource,
		InheritedValue:  inheritedValue,
		Overridden:      overridden,
	}
}

func pluginConfigOptionInfo(options []plugin.ConfigOption) []PluginConfigOptionInfo {
	items := make([]PluginConfigOptionInfo, 0, len(options))
	for _, option := range options {
		items = append(items, PluginConfigOptionInfo{Value: option.Value, Label: option.Label})
	}
	return items
}

func pluginPermissionInfo(permissions []plugin.PermissionSpec) []PluginPermissionInfo {
	items := make([]PluginPermissionInfo, 0, len(permissions))
	for _, permission := range permissions {
		items = append(items, PluginPermissionInfo{
			Kind:        permission.Kind,
			Label:       permission.Label,
			Description: permission.Description,
			HighRisk:    permission.HighRisk,
		})
	}
	return items
}

func (h *Handler) pluginStatusInfo(active bool, bundle plugin.Bundle) []PluginStatusInfo {
	state := "enabled"
	if !active {
		state = "disabled"
	}
	items := []PluginStatusInfo{{ID: "activation", Label: plugin.L("Activation"), State: state}}
	seenCredentials := map[string]bool{}
	for _, scraper := range bundle.Scrapers {
		if scraper.Endpoint != "" {
			items = append(items, PluginStatusInfo{
				ID:     "endpoint-" + scraper.ID,
				Label:  scraper.DisplayName,
				State:  "declared",
				Detail: scraper.Endpoint,
			})
		}
		if scraper.AuthRef != "" && !seenCredentials[scraper.AuthRef] {
			seenCredentials[scraper.AuthRef] = true
			status := h.scraperCredentialStatus(scraper.AuthRef)
			items = append(items, PluginStatusInfo{
				ID:     "credential-" + scraper.AuthRef,
				Label:  plugin.L("Credential"),
				State:  status.status,
				Detail: h.credentialDisplayLabel(bundle, scraper),
			})
		}
	}
	if noticer, ok := h.feedSearcher.(FeedDirectoryNoticer); ok && active {
		for _, notice := range noticer.DirectoryNotices() {
			if notice.PluginID == string(bundle.ID) {
				items = append(items, PluginStatusInfo{ID: notice.ID, Label: notice.Label, State: notice.State, Detail: notice.Detail})
			}
		}
	}
	return items
}

// credentialDisplayLabel names a scraper credential for the Credential status
// row by plugin and label (CORE-2190), never by its internal ref.
func (h *Handler) credentialDisplayLabel(bundle plugin.Bundle, scraper plugin.ScraperSpec) string {
	var help *plugin.CredentialHelp
	if info := h.scraperCredentialHelp(scraper); info != nil {
		help = &plugin.CredentialHelp{Label: info.Label}
	}
	return plugin.CredentialDisplayLabel(bundle, help)
}

func pluginActionInfo(actions []plugin.ActionSpec) []PluginActionDescriptor {
	items := make([]PluginActionDescriptor, 0, len(actions))
	for _, action := range actions {
		risk := action.Risk
		if risk == "" {
			risk = "low"
		}
		items = append(items, PluginActionDescriptor{
			ID:                  action.ID,
			Label:               action.Label,
			Icon:                action.Icon,
			Risk:                risk,
			RequiredPermissions: append([]string(nil), action.RequiredPermissions...),
			InputFields:         pluginConfigFieldInfo(action.InputFields, nil),
			Confirmation:        action.Confirmation,
		})
	}
	return items
}

type scraperCredentialStatus struct {
	configured bool
	status     string
	err        string
}

func (h *Handler) scraperCredentialStatus(authRef string) scraperCredentialStatus {
	if authRef == "" {
		return scraperCredentialStatus{status: "not-required"}
	}
	if h.scraperCredentials == nil {
		return scraperCredentialStatus{status: "unavailable", err: "unavailable"}
	}
	if _, err := h.scraperCredentials.Secret(authRef); err != nil {
		if disabler, ok := h.scraperCredentials.(ScraperCredentialDisabler); ok && disabler.SecretDisabled(authRef) {
			return scraperCredentialStatus{status: "disabled", err: "disabled"}
		}
		return safeScraperCredentialError(err)
	}
	return scraperCredentialStatus{configured: true, status: "configured"}
}

func safeScraperCredentialError(err error) scraperCredentialStatus {
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "unavailable"), strings.Contains(text, "no such file"):
		return scraperCredentialStatus{status: "missing", err: "missing"}
	case strings.Contains(text, "empty"), strings.Contains(text, "mode 0600"), strings.Contains(text, "invalid credential ref"):
		return scraperCredentialStatus{status: "invalid", err: "invalid"}
	default:
		return scraperCredentialStatus{status: "unreadable", err: "unreadable"}
	}
}

func (h *Handler) scraperCredentialInfo(authRef string) (ScraperCredentialInfo, error) {
	scrapers, ok := h.declaredScrapersForAuthRef(authRef)
	if !ok {
		return ScraperCredentialInfo{}, clientError("unknown scraper credential")
	}
	status := h.scraperCredentialStatus(authRef)
	return ScraperCredentialInfo{
		AuthRef:              authRef,
		CredentialConfigured: status.configured,
		CredentialStatus:     status.status,
		CredentialError:      status.err,
		ScraperIDs:           scrapers,
	}, nil
}

func (h *Handler) declaredScrapersForAuthRef(authRef string) ([]string, bool) {
	authRef = strings.TrimSpace(authRef)
	if authRef == "" || h.plugins == nil {
		return nil, false
	}
	var refs []string
	for _, id := range h.visiblePluginIDs() {
		bundle, ok := h.plugins.Bundle(id)
		if !ok {
			continue
		}
		for _, scraper := range bundle.Scrapers {
			// A scraper's personal key (ClientAuth) is its own credential
			// target, set the same way as the project key (CORE-4265).
			if scraper.AuthRef == authRef || (scraper.ClientAuth != nil && scraper.ClientAuth.AuthRef == authRef) {
				refs = append(refs, string(id)+":"+scraper.ID)
			}
		}
		// A Migration Wizard "credentials" importer also names a
		// secret-store ref. The wizard reuses the same credential-set surface as
		// scrapers, so an importer-declared ref is an accepted credential target
		// — without it, the wizard could surface a credential it could never save.
		for _, importer := range bundle.Importers {
			if importer.CredentialRef == authRef {
				refs = append(refs, string(id)+":"+importer.ID)
			}
		}
		// A library type's server setup credential is kept in the same
		// store, so it is set, checked and disabled the same way (CORE-4277).
		refs = append(refs, setupCredentialScrapers(id, bundle, authRef)...)
	}
	return refs, len(refs) > 0
}

func (h *Handler) setScraperCredential(ctx context.Context, scope auth.Scope, req request) (ScraperCredentialInfo, error) {
	authRef := trimmedVariable(req, "authRef")
	secret := stringVar(req, "secret")
	if authRef == "" {
		return ScraperCredentialInfo{}, clientError("authRef is required")
	}
	if strings.TrimSpace(secret) == "" {
		return ScraperCredentialInfo{}, clientError("secret is required")
	}
	if _, ok := h.declaredScrapersForAuthRef(authRef); !ok {
		return ScraperCredentialInfo{}, clientError("unknown scraper credential")
	}
	if h.scraperCredentials == nil {
		return ScraperCredentialInfo{}, clientError("scraper credentials are unavailable on this server")
	}
	if err := h.scraperCredentials.SetSecret(authRef, secret); err != nil {
		return ScraperCredentialInfo{}, clientError("scraper credential could not be saved")
	}
	if h.scraperCredentialInvalidator != nil {
		h.scraperCredentialInvalidator.InvalidateCredential(authRef)
	}
	if err := h.logActivity(ctx, scope, store.ActivityConfigUpdate, "scraper-credential", authRef, ""); err != nil {
		return ScraperCredentialInfo{}, err
	}
	return h.scraperCredentialInfo(authRef)
}

func (h *Handler) validateScraperCredential(_ context.Context, req request) (ScraperCredentialInfo, error) {
	authRef := trimmedVariable(req, "authRef")
	if authRef == "" {
		return ScraperCredentialInfo{}, clientError("authRef is required")
	}
	return h.scraperCredentialInfo(authRef)
}

func (h *Handler) disableScraperCredential(ctx context.Context, scope auth.Scope, req request) (ScraperCredentialInfo, error) {
	authRef := trimmedVariable(req, "authRef")
	if authRef == "" {
		return ScraperCredentialInfo{}, clientError("authRef is required")
	}
	if _, ok := h.declaredScrapersForAuthRef(authRef); !ok {
		return ScraperCredentialInfo{}, clientError("unknown scraper credential")
	}
	if h.scraperCredentials == nil {
		return ScraperCredentialInfo{}, clientError("scraper credentials are unavailable on this server")
	}
	// Disable means stop: on a store with a bundled default the opt-out keeps
	// the scraper from falling back to the built-in key (CORE-1540).
	var err error
	if disabler, ok := h.scraperCredentials.(ScraperCredentialDisabler); ok {
		err = disabler.DisableSecret(authRef)
	} else {
		err = h.scraperCredentials.SetSecret(authRef, "")
	}
	if err != nil {
		return ScraperCredentialInfo{}, clientError("scraper credential could not be disabled")
	}
	if h.scraperCredentialInvalidator != nil {
		h.scraperCredentialInvalidator.InvalidateCredential(authRef)
	}
	if err := h.logActivity(ctx, scope, store.ActivityConfigUpdate, "scraper-credential", authRef, ""); err != nil {
		return ScraperCredentialInfo{}, err
	}
	return h.scraperCredentialInfo(authRef)
}

// setPluginActive activates or deactivates one available plugin and returns the
// refreshed console config (manager-gated in execute). The pluginID must name a
// plugin this server ships, loaded or deactivated — an unknown id is a client error, so the
// override table can never carry a phantom plugin.
func (h *Handler) setPluginActive(ctx context.Context, scope auth.Scope, req request) (ConsoleConfigInfo, error) {
	pluginID := pluginIDVariable(req)
	if pluginID == "" {
		return ConsoleConfigInfo{}, clientError("pluginID is required")
	}
	v := newVars(req)
	active, ok := v.Bool("active")
	if err := v.Err(); err != nil {
		return ConsoleConfigInfo{}, err
	}
	if !ok {
		return ConsoleConfigInfo{}, clientError("active is required")
	}
	if incompatible, found := h.incompatiblePlugin(plugin.ID(pluginID)); found {
		return ConsoleConfigInfo{}, clientError("plugin does not support this server's plugin SDK: " + incompatible.Reason())
	}
	plugins := h.consolePlugins()
	if plugins == nil {
		return ConsoleConfigInfo{}, clientError("unknown plugin")
	}
	if _, found := plugins.Bundle(plugin.ID(pluginID)); !found {
		return ConsoleConfigInfo{}, clientError("unknown plugin")
	}
	if h.pluginSuppressed(plugin.ID(pluginID)) {
		return ConsoleConfigInfo{}, clientError("unknown plugin")
	}
	if err := h.store.SetPluginActivation(ctx, pluginID, active, time.Now().UTC()); err != nil {
		return ConsoleConfigInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityPluginActivation, "plugin", pluginID, ""); err != nil {
		return ConsoleConfigInfo{}, err
	}
	return h.consoleConfig(ctx, scope, req)
}

// uninstallPluginData purges ALL stored Entity data for a plugin across the
// Libraries bound to it (PANEL-8 / ADR-0104 Uninstall) and deactivates the
// plugin so a compiled-in first-party plugin does not reload and recreate the
// data. It is the explicit, operator-confirmed purge — distinct from
// deactivation, which leaves data inert and reversible — so it
// requires `confirm: true` (invariant #6: destructive ops are confirmed). The
// plugin must be one this server ships, or a stored plugin left unloaded by an
// SDK mismatch, so its declared Entity Kinds are resolvable; it may already be
// deactivated. Admin-Session-gated in execute.
func (h *Handler) uninstallPluginData(ctx context.Context, scope auth.Scope, req request) (UninstallPluginDataResult, error) {
	pluginID := pluginIDVariable(req)
	if pluginID == "" {
		return UninstallPluginDataResult{}, clientError("pluginID is required")
	}
	if !boolVar(req, "confirm") {
		return UninstallPluginDataResult{}, clientError("uninstall is destructive and must be confirmed (confirm: true)")
	}
	bundle, found := h.consoleManagedBundle(plugin.ID(pluginID))
	if !found {
		return UninstallPluginDataResult{}, clientError("unknown plugin")
	}
	kinds := make([]string, 0, len(bundle.EntityKinds))
	for _, k := range bundle.EntityKinds {
		kinds = append(kinds, k.Name)
	}
	// Purge every Library bound to this plugin (a Library binds exactly one
	// Plugin, ADR-0003 §6, so PurgePluginData's (library, kind) scope is exact).
	libraries, err := h.store.Libraries(ctx, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		return UninstallPluginDataResult{}, err
	}
	var bound []store.LibraryID
	for _, lib := range libraries {
		if lib.PluginID == nil || *lib.PluginID != pluginID {
			continue
		}
		bound = append(bound, lib.ID)
	}
	purged, err := h.store.PurgePlugin(ctx, pluginID, bound, kinds)
	if err != nil {
		return UninstallPluginDataResult{}, err
	}
	// Deactivate so the purged plugin does not reload + recreate its Entities.
	if err := h.store.SetPluginActivation(ctx, pluginID, false, time.Now().UTC()); err != nil {
		return UninstallPluginDataResult{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityPluginActivation, "plugin", pluginID, ""); err != nil {
		return UninstallPluginDataResult{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityPluginUninstall, strconv.FormatInt(purged, 10), pluginID, ""); err != nil {
		return UninstallPluginDataResult{}, err
	}
	if h.scraperCredentials != nil {
		for _, scraper := range bundle.Scrapers {
			if scraper.AuthRef != "" {
				_ = h.scraperCredentials.SetSecret(scraper.AuthRef, "")
			}
		}
		for _, imp := range bundle.Importers {
			if imp.CredentialRef != "" {
				_ = h.scraperCredentials.SetSecret(imp.CredentialRef, "")
			}
		}
		if cleaner, ok := h.scraperCredentials.(interface{ ClearPluginSecrets(string) error }); ok {
			_ = cleaner.ClearPluginSecrets(pluginID)
		}
	}
	if h.addonManager != nil {
		if err := h.addonManager.Remove(plugin.ID(pluginID)); err != nil && !errors.Is(err, plugin.ErrInventoryNotFound) {
			return UninstallPluginDataResult{}, err
		}
	}
	cfg, err := h.consoleConfig(ctx, scope, req)
	if err != nil {
		return UninstallPluginDataResult{}, err
	}
	return UninstallPluginDataResult{ConsoleConfigInfo: cfg, Purged: int(purged)}, nil
}

func (h *Handler) pluginConfig(ctx context.Context, req request) (PluginScopedConfigInfo, error) {
	pluginID := pluginIDVariable(req)
	if pluginID == "" {
		return PluginScopedConfigInfo{}, clientError("pluginID is required")
	}
	bundle, found := h.consoleManagedBundle(plugin.ID(pluginID))
	if !found {
		return PluginScopedConfigInfo{}, clientError("unknown plugin")
	}
	targetScope, err := plugin.ParseConfigScope(trimmedVariable(req, "scope"))
	if err != nil {
		return PluginScopedConfigInfo{}, clientError(err.Error())
	}
	scopeID := trimmedVariable(req, "scopeID")
	var libID, profID string
	switch targetScope {
	case plugin.ConfigScopeServer:
		if scopeID != "" {
			return PluginScopedConfigInfo{}, clientError("scopeID must be empty for server scope")
		}
	case plugin.ConfigScopeLibrary:
		if scopeID == "" {
			return PluginScopedConfigInfo{}, clientError("scopeID is required for library scope")
		}
		libID = scopeID
	case plugin.ConfigScopeProfile:
		if scopeID == "" {
			return PluginScopedConfigInfo{}, clientError("scopeID is required for profile scope")
		}
		profID = scopeID
	}
	serverVals, libraryVals, profileVals, err := h.store.EffectivePluginConfigValues(ctx, pluginID, libID, profID)
	if err != nil {
		return PluginScopedConfigInfo{}, err
	}
	resolved := plugin.ResolveEffectiveConfig(bundle.ConfigFields, serverVals, libraryVals, profileVals, targetScope)
	return PluginScopedConfigInfo{
		PluginID: pluginID,
		Scope:    string(targetScope),
		ScopeID:  scopeID,
		Fields:   pluginScopedConfigFieldInfo(resolved),
	}, nil
}

func (h *Handler) setPluginConfig(ctx context.Context, scope auth.Scope, req request) (ConsoleConfigInfo, error) {
	pluginID := pluginIDVariable(req)
	if pluginID == "" {
		return ConsoleConfigInfo{}, clientError("pluginID is required")
	}
	bundle, found := h.consoleManagedBundle(plugin.ID(pluginID))
	if !found {
		return ConsoleConfigInfo{}, clientError("unknown plugin")
	}
	targetScope, err := plugin.ParseConfigScope(trimmedVariable(req, "scope"))
	if err != nil {
		return ConsoleConfigInfo{}, clientError(err.Error())
	}
	scopeID := trimmedVariable(req, "scopeID")
	if targetScope == plugin.ConfigScopeServer && scopeID != "" {
		return ConsoleConfigInfo{}, clientError("scopeID must be empty for server scope")
	}
	if (targetScope == plugin.ConfigScopeLibrary || targetScope == plugin.ConfigScopeProfile) && scopeID == "" {
		return ConsoleConfigInfo{}, clientError("scopeID is required for " + string(targetScope) + " scope")
	}
	rawValues := anyMapVar(req, "values")
	clears := stringSliceVar(req, "clear")
	if len(rawValues) == 0 && len(clears) == 0 {
		return ConsoleConfigInfo{}, clientError("values or clear is required")
	}
	writes, validatedClears, err := plugin.ValidateScopedConfigPatch(bundle.ConfigFields, targetScope, rawValues, clears)
	if err != nil {
		return ConsoleConfigInfo{}, clientError(err.Error())
	}
	now := time.Now().UTC()
	if err := h.store.SetPluginScopedConfigValues(ctx, pluginID, store.PluginConfigScope(targetScope), scopeID, writes, validatedClears, now); err != nil {
		return ConsoleConfigInfo{}, err
	}
	if h.configChangeBus != nil {
		updated := make([]string, 0, len(writes))
		for k := range writes {
			updated = append(updated, k)
		}
		sort.Strings(updated)
		h.configChangeBus.Publish(plugin.ConfigChangeEvent{
			PluginID:    plugin.ID(pluginID),
			Scope:       targetScope,
			ScopeID:     scopeID,
			UpdatedKeys: updated,
			ClearedKeys: append([]string(nil), validatedClears...),
			At:          now,
		})
	}
	if err := h.logActivity(ctx, scope, store.ActivityConfigUpdate, "plugin-config", pluginID, ""); err != nil {
		return ConsoleConfigInfo{}, err
	}
	return h.consoleConfig(ctx, scope, req)
}

func encodePluginConfigValue(spec plugin.ConfigFieldSpec, raw any) (string, error) {
	var value string
	switch spec.Type {
	case "flag":
		flag, ok := raw.(bool)
		if !ok {
			return "", clientError(spec.Name + " must be a boolean")
		}
		if flag {
			value = "1"
		} else {
			value = "0"
		}
	case "number":
		number, ok := raw.(float64)
		if !ok {
			return "", clientError(spec.Name + " must be a number")
		}
		value = strconv.FormatFloat(number, 'f', -1, 64)
	default:
		text, ok := raw.(string)
		if !ok {
			return "", clientError(spec.Name + " must be a string")
		}
		value = strings.TrimSpace(text)
	}
	if spec.Required && value == "" {
		return "", clientError(spec.Name + " is required")
	}
	if len(spec.Options) > 0 {
		allowed := false
		for _, option := range spec.Options {
			if option.Value == value {
				allowed = true
				break
			}
		}
		if !allowed {
			return "", clientError(fmt.Sprintf("%s must be one of the declared options", spec.Name))
		}
	}
	return value, nil
}

// remoteMaxBitrateVariable converts a remoteMaxBitrate JSON number to bits per
// second. A fractional or out-of-range number maps to -1 so the store's
// range validation refuses it instead of the float conversion wrapping.
func remoteMaxBitrateVariable(number float64) int {
	if number < 0 || number > store.MaxRemoteBitrate || number != math.Trunc(number) {
		return -1
	}
	return int(number)
}
