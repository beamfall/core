package graph

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	sdk "github.com/beamfall/plugin-sdk"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// LibraryTypeInfo is one plugin-declared library type offered by the Add
// Library flow (ADR-0248 D3). A plugin that declares none offers one folder
// type named after itself. Clients render the setup form from Setup alone.
type LibraryTypeInfo struct {
	PluginID    string              `json:"pluginID"`
	ID          string              `json:"id"`
	DisplayName plugin.LocaleString `json:"displayName"`
	Description plugin.LocaleString `json:"description,omitempty"`
	Icon        string              `json:"icon,omitempty"`
	Group       string              `json:"group,omitempty"`
	FamilyScope string              `json:"familyScope,omitempty"`
	Setup       LibrarySetupInfo    `json:"setup"`
}

// LibrarySetupInfo is a library type's setup form: its kind (folder, feed or
// provider), the folder bounds and the declared fields in order.
type LibrarySetupInfo struct {
	Kind        string                  `json:"kind"`
	Folders     LibraryFolderRangeInfo  `json:"folders"`
	FolderLabel plugin.LocaleString     `json:"folderLabel,omitempty"`
	FolderHelp  plugin.LocaleString     `json:"folderHelp,omitempty"`
	Fields      []LibrarySetupFieldInfo `json:"fields"`
}

// LibraryFolderRangeInfo bounds the folders a setup takes; Max 0 with Min 0
// means none, Max 0 with Min above 0 means no upper bound.
type LibraryFolderRangeInfo struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

// LibrarySetupFieldInfo is one declared setup field. A secret field never
// carries a default.
type LibrarySetupFieldInfo struct {
	Name        string                     `json:"name"`
	Type        string                     `json:"type"`
	Label       plugin.LocaleString        `json:"label"`
	Description plugin.LocaleString        `json:"description,omitempty"`
	Required    bool                       `json:"required"`
	Default     string                     `json:"default,omitempty"`
	Options     []LibrarySetupOptionInfo   `json:"options,omitempty"`
	Pattern     string                     `json:"pattern,omitempty"`
	MaxLength   int                        `json:"maxLength,omitempty"`
	MaxItems    int                        `json:"maxItems,omitempty"`
	Search      string                     `json:"search,omitempty"`
	Secret      bool                       `json:"secret"`
	Advanced    bool                       `json:"advanced"`
	VisibleWhen *LibrarySetupConditionInfo `json:"visibleWhen,omitempty"`
	// Credential presents a secret field the plugin declares as an API
	// credential (CORE-4277): where it is kept and whether it is set, never
	// its value.
	Credential *LibrarySetupCredentialInfo `json:"credential,omitempty"`
}

// LibrarySetupOptionInfo is one choice of a select field.
type LibrarySetupOptionInfo struct {
	Value string              `json:"value"`
	Label plugin.LocaleString `json:"label"`
}

// LibrarySetupConditionInfo shows a field only while another field equals a
// value.
type LibrarySetupConditionInfo struct {
	Field  string `json:"field"`
	Equals string `json:"equals"`
}

// LibrarySetupRefusalInfo names one refused setup field, or one item of a
// list field when Index is 0 or more (-1 is the field as a whole), and a code
// from the ADR-0248 refusal vocabulary. It never carries a value.
type LibrarySetupRefusalInfo struct {
	Field string `json:"field"`
	Index int    `json:"index"`
	Code  string `json:"code"`
}

// CreatedLibraryInfo is createLibrary's result: the Library, plus the setup
// values the Library kept but could not apply (for example a feed address
// that could not be followed), so the client can offer a retry.
type CreatedLibraryInfo struct {
	LibraryInfo
	SetupRefused []LibrarySetupRefusalInfo `json:"setupRefused,omitempty"`
}

// SetLibraryMediaDir wires the server folder under which a feed Library set
// up without folders gets its own folder (CORE-4017). Empty (the default)
// leaves such a Library without folders.
func (h *Handler) SetLibraryMediaDir(dir string) {
	h.libraryMediaDir = dir
}

// SetLibrarySetupHooks wires compiled plugin values keyed by plugin ID. Core
// finds a plugin's optional sdk.LibrarySetupValidator and
// sdk.LibrarySetupApplier by type assertion, as it finds LiveSourceProvider
// (ADR-0248 D3).
func (h *Handler) SetLibrarySetupHooks(hooks map[string]any) {
	h.librarySetupHooks = maps.Clone(hooks)
}

// libraryTypes lists the library types of every visible plugin, in plugin
// order then declaration order. On an App Store surface a plugin that
// declares a store sensitivity offers none.
func (h *Handler) libraryTypes(scope auth.Scope) []LibraryTypeInfo {
	infos := []LibraryTypeInfo{}
	storeSurface := isAppStoreSurfaceScope(scope)
	for _, id := range h.visiblePluginIDs() {
		bundle, ok := h.plugins.Bundle(id)
		if !ok {
			continue
		}
		if storeSurface && h.pluginStoreSensitive(id, bundle) {
			continue
		}
		for _, spec := range sdk.EffectiveLibraryTypes(bundle) {
			infos = append(infos, libraryTypeInfo(string(id), spec, h.setupCredentialInfo))
		}
	}
	return infos
}

// pluginStoreSensitive reports a plugin whose bundle, or whose shipped
// bundle, declares a store sensitivity.
func (h *Handler) pluginStoreSensitive(id plugin.ID, bundle plugin.Bundle) bool {
	if strings.TrimSpace(bundle.StoreSensitivity) != "" {
		return true
	}
	if h.shippedPlugins != nil {
		if shipped, ok := h.shippedPlugins.Bundle(id); ok {
			return strings.TrimSpace(shipped.StoreSensitivity) != ""
		}
	}
	return false
}

func libraryTypeInfo(pluginID string, spec sdk.LibraryTypeSpec, credential func(sdk.LibrarySetupField) *LibrarySetupCredentialInfo) LibraryTypeInfo {
	fields := make([]LibrarySetupFieldInfo, 0, len(spec.Setup.Fields))
	for _, field := range spec.Setup.Fields {
		info := LibrarySetupFieldInfo{
			Name:        field.Name,
			Type:        field.Type,
			Label:       field.Label,
			Description: field.Description,
			Required:    field.Required,
			Pattern:     field.Pattern,
			MaxLength:   field.MaxLength,
			MaxItems:    field.MaxItems,
			Search:      field.Search,
			Secret:      field.IsSecret(),
			Advanced:    field.Advanced,
			Credential:  credential(field),
		}
		if !info.Secret {
			info.Default = field.Default
		}
		for _, option := range field.Options {
			info.Options = append(info.Options, LibrarySetupOptionInfo{Value: option.Value, Label: option.Label})
		}
		if field.VisibleWhen != nil {
			info.VisibleWhen = &LibrarySetupConditionInfo{Field: field.VisibleWhen.Field, Equals: field.VisibleWhen.Equals}
		}
		fields = append(fields, info)
	}
	return LibraryTypeInfo{
		PluginID:    pluginID,
		ID:          spec.ID,
		DisplayName: spec.DisplayName,
		Description: spec.Description,
		Icon:        spec.Icon,
		Group:       spec.Group,
		FamilyScope: spec.FamilyScope,
		Setup: LibrarySetupInfo{
			Kind:        spec.Setup.Kind,
			Folders:     LibraryFolderRangeInfo{Min: spec.Setup.Folders.Min, Max: spec.Setup.Folders.Max},
			FolderLabel: spec.Setup.FolderLabel,
			FolderHelp:  spec.Setup.FolderHelp,
			Fields:      fields,
		},
	}
}

// maxLibrarySetupValues caps the setup list before the SDK validator sees it.
const maxLibrarySetupValues = 4 * sdk.MaxLibrarySetupFields

// Live source setup field names: the provider fields core maps onto a
// live-source plugin's LiveSourceConfig (ADR-0248 D5).
const (
	liveSetupPlaylist = "playlist"
	liveSetupGuide    = "guide"
	liveSetupHeaders  = "headers"
	liveSetupGroups   = "groups"
)

var liveSetupFieldOf = map[liveSourcePart]string{
	liveSourcePlaylist: liveSetupPlaylist,
	liveSourceGuide:    liveSetupGuide,
	liveSourceHeaders:  liveSetupHeaders,
	liveSourceGroups:   liveSetupGroups,
}

// librarySetupPlan is a validated library type setup, ready to apply once the
// Library exists. It holds setup values, so it redacts itself under fmt and
// slog.
type librarySetupPlan struct {
	spec        sdk.LibraryTypeSpec
	familyScope string
	// liveSource is the provider config for a live-source plugin, or nil.
	liveSource *LiveSourceConfig
	feeds      []librarySetupFeed
	// applyInput is the setup without its secret fields, for the plugin's
	// optional applier.
	applyInput sdk.LibrarySetupInput
	// serverCredentials are the server credentials the setup entered,
	// stored before the Library is created (CORE-4277).
	serverCredentials []librarySetupCredential
}

// librarySetupFeed is one address of a feed type's url-list field.
type librarySetupFeed struct {
	field string
	index int
	url   string
}

func (p *librarySetupPlan) String() string             { return "librarySetupPlan{[redacted]}" }
func (p *librarySetupPlan) GoString() string           { return p.String() }
func (p *librarySetupPlan) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(p.String())) }
func (p *librarySetupPlan) LogValue() slog.Value       { return slog.StringValue(p.String()) }

// setupRefusedError is the client error for refused setup input: it names
// each field, item and code and never a value.
func setupRefusedError(refusals []sdk.LibrarySetupRefusal) error {
	parts := make([]string, 0, len(refusals))
	for _, r := range refusals {
		if r.Index >= 0 {
			parts = append(parts, fmt.Sprintf("%s[%d]: %s", r.Field, r.Index, r.Code))
		} else {
			parts = append(parts, r.Field+": "+r.Code)
		}
	}
	return clientError("library setup refused: " + strings.Join(parts, ", "))
}

// planLibrarySetup resolves createLibrary's libraryType and validates its
// setup input before anything is created (ADR-0248 D4/D5), last through the
// plugin's optional validator. Refusals come back as one client error that
// names fields and codes only.
func (h *Handler) planLibrarySetup(ctx context.Context, scope auth.Scope, pluginID string, bundle plugin.Bundle, hasBundle bool, typeID, familyScope string, roots []string, req request) (*librarySetupPlan, error) {
	if typeID == "" {
		return nil, clientError("setup requires a libraryType")
	}
	if pluginID == "" || !hasBundle {
		return nil, clientError("libraryType requires a plugin-bound library")
	}
	spec, ok := sdk.LibraryTypeByID(bundle, typeID)
	if !ok || (isAppStoreSurfaceScope(scope) && h.pluginStoreSensitive(plugin.ID(pluginID), bundle)) {
		return nil, clientError("unknown library type")
	}
	if spec.FamilyScope != "" {
		if familyScope != "" && familyScope != spec.FamilyScope {
			return nil, clientError("familyScope must match the library type")
		}
		familyScope = spec.FamilyScope
	}
	values, err := parseLibrarySetupValues(req)
	if err != nil {
		return nil, err
	}
	input := sdk.LibrarySetupInput{Folders: roots, Values: values}
	// Validators see a blank server credential as the stored one (CORE-4277).
	checked, credentials, pairRefusals, err := h.resolveServerSetupCredentials(spec.Setup, input)
	if err != nil {
		return nil, err
	}
	if err := sdk.ValidateLibrarySetupInput(spec.Setup, checked); err != nil {
		var refused *sdk.LibrarySetupError
		if errors.As(err, &refused) {
			return nil, setupRefusedError(sdk.SanitizeLibrarySetupRefusals(spec.Setup, refused.Refusals))
		}
		return nil, err
	}
	plan := &librarySetupPlan{spec: spec, familyScope: familyScope}
	consumed := map[string]bool{}
	refusals := pairRefusals
	// A server credential is kept in the server credential store.
	for _, field := range spec.Setup.Fields {
		if serverSetupCredential(field) {
			consumed[field.Name] = true
		}
	}
	switch {
	case spec.Setup.Kind == sdk.LibrarySetupProvider && h.pluginDeclaresLiveSource(pluginID):
		if h.liveSourceConfigs == nil {
			return nil, clientError("live source configuration is unavailable on this server")
		}
		playlist, _ := input.Value(liveSetupPlaylist)
		guide, _ := input.Value(liveSetupGuide)
		headerValue, _ := input.Value(liveSetupHeaders)
		groups, _ := input.Value(liveSetupGroups)
		headers := make([]LiveSourceHeader, 0, len(headerValue.Headers))
		for _, header := range headerValue.Headers {
			headers = append(headers, LiveSourceHeader{Name: header.Name, Value: header.Value})
		}
		config, problem := validateLiveSourceConfig(playlist.Value, guide.Value, headers, groups.Values)
		if problem != nil {
			refusals = append(refusals, sdk.LibrarySetupRefusal{Field: liveSetupFieldOf[problem.part], Index: -1, Code: problem.code})
		} else {
			plan.liveSource = &config
		}
		for _, name := range liveSetupFieldOf {
			consumed[name] = true
		}
	case spec.Setup.Kind == sdk.LibrarySetupFeed:
		// Without a configured media folder a folderless feed Library could
		// never follow anything; refuse it before anything is created.
		if len(roots) == 0 && h.libraryMediaDir == "" {
			refusals = append(refusals, sdk.LibrarySetupRefusal{Field: sdk.SetupFieldFolders, Index: -1, Code: sdk.SetupRefusalFoldersMin})
		}
		for _, field := range spec.Setup.Fields {
			// A secret address would land in the catalogue as a plain feed
			// URL, so it stays unconsumed and is refused below.
			if field.Type != sdk.SetupFieldURLList || field.IsSecret() {
				continue
			}
			consumed[field.Name] = true
			value, _ := input.Value(field.Name)
			for i, address := range value.Values {
				address = strings.TrimSpace(address)
				if !publicFeedURL(address) {
					refusals = append(refusals, sdk.LibrarySetupRefusal{Field: field.Name, Index: i, Code: sdk.SetupRefusalInvalidURL})
					continue
				}
				plan.feeds = append(plan.feeds, librarySetupFeed{field: field.Name, index: i, url: address})
			}
		}
	}
	// A secret core has nowhere to keep is refused rather than dropped.
	for _, field := range spec.Setup.Fields {
		if !field.IsSecret() || consumed[field.Name] {
			continue
		}
		if _, given := input.Value(field.Name); given {
			refusals = append(refusals, sdk.LibrarySetupRefusal{Field: field.Name, Index: -1, Code: sdk.SetupRefusalRejected})
		}
	}
	if len(refusals) > 0 {
		return nil, setupRefusedError(sdk.SanitizeLibrarySetupRefusals(spec.Setup, refusals))
	}
	// The validator sees a blank server credential as the stored one
	// (CORE-4277), and runs before anything is stored.
	if validator, ok := h.librarySetupHooks[pluginID].(sdk.LibrarySetupValidator); ok {
		if refused := validator.ValidateLibrarySetup(ctx, spec.ID, checked); len(refused) > 0 {
			return nil, setupRefusedError(sdk.SanitizeLibrarySetupRefusals(spec.Setup, refused))
		}
	}
	plan.applyInput = input.NonSecret(spec.Setup)
	plan.serverCredentials = credentials
	return plan, nil
}

// parseLibrarySetupValues reads the setup variable: a list of {name, value,
// values, headers} objects. It checks only the shape; the SDK validator
// checks the values against the type.
func parseLibrarySetupValues(req request) ([]sdk.LibrarySetupValue, error) {
	raw, ok := req.Variables["setup"]
	if !ok || raw == nil {
		return nil, nil
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, clientError("setup must be a list of {name, value, values, headers}")
	}
	if len(items) > maxLibrarySetupValues {
		return nil, clientError("too many setup values")
	}
	values := make([]sdk.LibrarySetupValue, 0, len(items))
	for _, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, clientError("setup must be a list of {name, value, values, headers}")
		}
		value, ok := setupValueFrom(obj)
		if !ok {
			return nil, clientError("setup must be a list of {name, value, values, headers}")
		}
		values = append(values, value)
	}
	return values, nil
}

func setupValueFrom(obj map[string]any) (sdk.LibrarySetupValue, bool) {
	var value sdk.LibrarySetupValue
	name, ok := obj["name"].(string)
	if !ok {
		return sdk.LibrarySetupValue{}, false
	}
	value.Name = name
	if raw, present := obj["value"]; present && raw != nil {
		text, ok := raw.(string)
		if !ok {
			return sdk.LibrarySetupValue{}, false
		}
		value.Value = text
	}
	if raw, present := obj["values"]; present && raw != nil {
		list, ok := raw.([]any)
		if !ok {
			return sdk.LibrarySetupValue{}, false
		}
		for _, entry := range list {
			text, ok := entry.(string)
			if !ok {
				return sdk.LibrarySetupValue{}, false
			}
			value.Values = append(value.Values, text)
		}
	}
	if raw, present := obj["headers"]; present && raw != nil {
		list, ok := raw.([]any)
		if !ok {
			return sdk.LibrarySetupValue{}, false
		}
		for _, entry := range list {
			header, ok := entry.(map[string]any)
			if !ok {
				return sdk.LibrarySetupValue{}, false
			}
			headerName, nameOK := header["name"].(string)
			headerValue, valueOK := header["value"].(string)
			if !nameOK || !valueOK {
				return sdk.LibrarySetupValue{}, false
			}
			value.Headers = append(value.Headers, sdk.LibrarySetupHeader{Name: headerName, Value: headerValue})
		}
	}
	return value, true
}

// applyLibrarySetupBeforeAnnounce finishes a just-created Library before
// anyone hears of it: a feed Library with no folders gets its server folder
// (CORE-4017) and a live-source provider stores its config. If either fails
// the Library is soft-deleted and a fixed client error returned, so a
// half-made Library never stays behind.
func (h *Handler) applyLibrarySetupBeforeAnnounce(ctx context.Context, scope auth.Scope, library store.Library, pluginID string, plan *librarySetupPlan, roots []string) error {
	if plan.spec.Setup.Kind == sdk.LibrarySetupFeed && len(roots) == 0 && h.libraryMediaDir != "" {
		if err := h.assignLibraryMediaFolder(ctx, library.ID); err != nil {
			if discardErr := h.discardCreatedLibrary(ctx, scope, library.ID); discardErr != nil {
				slog.Error("library setup rollback failed", "library", library.ID, "error", discardErr)
			}
			return err
		}
	}
	if plan.liveSource != nil {
		if err := h.liveSourceConfigs.SetLiveSourceConfig(ctx, pluginID, library.ID, *plan.liveSource); err != nil {
			// The store error may come from the filesystem; keep it off the wire.
			if discardErr := h.discardCreatedLibrary(ctx, scope, library.ID); discardErr != nil {
				slog.Error("library setup rollback failed", "library", library.ID, "error", discardErr)
			}
			return clientError("live source configuration could not be saved")
		}
		if err := h.logActivity(ctx, scope, store.ActivityConfigUpdate, "live-source", string(library.ID), library.ID); err != nil {
			return err
		}
	}
	return nil
}

// assignLibraryMediaFolder creates <libraryMediaDir>/<libraryID> (0750) and
// saves it as the Library's one folder.
func (h *Handler) assignLibraryMediaFolder(ctx context.Context, id store.LibraryID) error {
	name := string(id)
	if name == "" || name != filepath.Base(name) || name == "." || name == ".." {
		return clientError("library folder could not be created")
	}
	dir := filepath.Join(h.libraryMediaDir, name)
	roots := []string{dir}
	if err := h.store.CheckLibraryRootsOverlap(ctx, id, nil, roots); err != nil {
		return localizeLibraryRootError(err)
	}
	_, statErr := os.Stat(dir)
	created := errors.Is(statErr, fs.ErrNotExist)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return clientError("library folder could not be created")
	}
	if err := h.store.SetLibraryRoots(ctx, id, roots); err != nil {
		if created {
			_ = os.Remove(dir) // empty only; a folder we did not make is left alone
		}
		return clientError("library folder could not be created")
	}
	return nil
}

// discardCreatedLibrary soft-deletes a Library whose setup could not be
// finished. It is recoverable from trash and audited like any deleted Library.
func (h *Handler) discardCreatedLibrary(ctx context.Context, scope auth.Scope, id store.LibraryID) error {
	if err := h.store.DeleteLibrary(ctx, id); err != nil {
		return err
	}
	return h.logActivity(ctx, scope, store.ActivityLibraryDelete, "library", string(id), id)
}

// followLibrarySetupFeeds follows a feed Library's setup addresses for the
// caller's Profile with the default download policy. An address that cannot
// be followed is refused and the Library kept (ADR-0248 D5).
func (h *Handler) followLibrarySetupFeeds(ctx context.Context, scope auth.Scope, library store.LibraryID, plan *librarySetupPlan) []LibrarySetupRefusalInfo {
	var refusals []sdk.LibrarySetupRefusal
	policy := store.SubscriptionPolicy{Policy: store.DownloadPolicyLatest, LatestN: store.DefaultDownloadLatestN}
	for _, feed := range plan.feeds {
		if canFollowFeeds(scope) {
			if _, err := h.followFeedAddress(ctx, scope, library, feed.url, policy, false); err == nil {
				continue
			}
		}
		refusals = append(refusals, sdk.LibrarySetupRefusal{Field: feed.field, Index: feed.index, Code: sdk.SetupRefusalRejected})
	}
	return setupRefusalInfos(sdk.SanitizeLibrarySetupRefusals(plan.spec.Setup, refusals))
}

// applyLibrarySetupHook hands a created Library's setup, without its secret
// fields, to the plugin's optional LibrarySetupApplier (ADR-0248 D3). What
// the applier refuses is reported and the Library kept. A failed call refuses
// every value it was given; its error stays out of the response and the log.
func (h *Handler) applyLibrarySetupHook(ctx context.Context, pluginID string, library store.LibraryID, plan *librarySetupPlan, roots []string) []LibrarySetupRefusalInfo {
	applier, ok := h.librarySetupHooks[pluginID].(sdk.LibrarySetupApplier)
	if !ok {
		return nil
	}
	input := plan.applyInput
	input.Folders = slices.Clone(roots)
	result, err := applier.ApplyLibrarySetup(ctx, string(library), plan.spec.ID, input)
	refused := result.Refused
	if err != nil {
		slog.Warn("library setup applier failed", "plugin", pluginID, "library", library, "type", plan.spec.ID)
		refused = make([]sdk.LibrarySetupRefusal, 0, len(input.Values)+1)
		for _, value := range input.Values {
			refused = append(refused, sdk.LibrarySetupRefusal{Field: value.Name, Index: -1, Code: sdk.SetupRefusalRejected})
		}
		if len(refused) == 0 {
			refused = append(refused, sdk.LibrarySetupRefusal{Field: sdk.SetupFieldFolders, Index: -1, Code: sdk.SetupRefusalRejected})
		}
	}
	return setupRefusalInfos(sdk.SanitizeLibrarySetupRefusals(plan.spec.Setup, refused))
}

func setupRefusalInfos(refusals []sdk.LibrarySetupRefusal) []LibrarySetupRefusalInfo {
	if len(refusals) == 0 {
		return nil
	}
	infos := make([]LibrarySetupRefusalInfo, 0, len(refusals))
	for _, r := range refusals {
		infos = append(infos, LibrarySetupRefusalInfo{Field: r.Field, Index: r.Index, Code: r.Code})
	}
	return infos
}
