package plugin

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"

	"github.com/beamfall/core/internal/capabilities"
	sdk "github.com/beamfall/plugin-sdk"
	"golang.org/x/mod/semver"
)

const (
	PackageSchemaVersion = 1
	TierDomain           = "domain"
	TierWorkflow         = "workflow"
	TierIntegration      = "integration"
	UpdatePinHash        = "hash"
	UpdatePinSigningKey  = "signing-key"

	// MaxExtensionPoints caps the extension points one package may declare.
	MaxExtensionPoints = 16
	// MaxExtensionChildren caps active children bound to one extension point.
	MaxExtensionChildren = 16
	// MaxExtensionPayloadBytes caps request and response payloads across an
	// extension boundary.
	MaxExtensionPayloadBytes = 256 << 10
	// MaxExtensionTimeoutSeconds caps one extension invocation wall timeout.
	MaxExtensionTimeoutSeconds = 60
	// MaxExtensionConcurrentCalls caps concurrent invocations per extension slot.
	MaxExtensionConcurrentCalls = 8
	// MaxExtensionInterfaceLength caps extension interface names in bytes.
	MaxExtensionInterfaceLength = 128

	// ViewerSurfacePlacementSearch renders an expandable search provider panel on Viewer /search.
	ViewerSurfacePlacementSearch = "search"
	// ViewerSurfacePlacementWorkflow renders a dedicated plugin workflow page at /plugin/:pluginID/:surfaceID.
	ViewerSurfacePlacementWorkflow = "workflow"
	// ViewerSurfacePlacementEntityDetail renders a host-sanitized panel on Viewer item/entity detail views.
	ViewerSurfacePlacementEntityDetail = "entity-detail"
	// MaxViewerSurfaces caps the Viewer surfaces one Integration package may declare.
	MaxViewerSurfaces = 8
)

var (
	extensionInterfacePattern = regexp.MustCompile(`^[a-z0-9]+(?:[.-][a-z0-9]+)*$`)
	viewerSurfaceTagPattern   = regexp.MustCompile(`<[a-zA-Z!/][^>]*>`)
)

// PackageManifest is the shared packaging envelope for Domain, Workflow, and
// Integration plugins. Tier-specific runtime payloads remain in their existing
// contracts; this envelope standardizes the artifacts every package declares.
type PackageManifest struct {
	SchemaVersion   uint                         `json:"schemaVersion"`
	ID              string                       `json:"id"`
	Tier            string                       `json:"tier"`
	Version         string                       `json:"version"`
	Capabilities    []capabilities.ManifestEntry `json:"capabilities"`
	Source          *SourceArtifact              `json:"source,omitempty"`
	UpdatePin       *UpdatePin                   `json:"updatePin,omitempty"`
	Permissions     []PermissionSpec             `json:"permissions,omitempty"`
	Outbound        []string                     `json:"outbound,omitempty"`
	Actions         []ActionSpec                 `json:"actions,omitempty"`
	ConfigFields    []ConfigFieldSpec            `json:"configFields,omitempty"`
	Status          []StatusFieldSpec            `json:"status,omitempty"`
	ExtensionPoints []ExtensionPointSpec         `json:"extensionPoints,omitempty"`
	Extends         []ExtensionBindingSpec       `json:"extends,omitempty"`
	ViewerSurfaces  []ViewerSurfaceSpec          `json:"viewerSurfaces,omitempty"`
}

// ViewerSurfaceSpec declares one host-rendered interactive UI surface exposed
// by an Integration Worker in the Viewer (ADR-0058 / ADR-0241).
type ViewerSurfaceSpec struct {
	ID                string       `json:"id"`
	Placement         string       `json:"placement"`
	Title             LocaleString `json:"title"`
	NavLabel          LocaleString `json:"navLabel,omitempty"`
	Description       LocaleString `json:"description,omitempty"`
	SearchPlaceholder LocaleString `json:"searchPlaceholder,omitempty"`
	Searchable        bool         `json:"searchable,omitempty"`
	AdminOnly         bool         `json:"adminOnly,omitempty"`
}

// ExtensionResourceSpec bounds one extension worker's compute footprint.
type ExtensionResourceSpec struct {
	CPUUnits        int    `json:"cpuUnits"`
	MemoryBytes     int64  `json:"memoryBytes"`
	ScratchBytes    int64  `json:"scratchBytes"`
	WallTimeSeconds int64  `json:"wallTimeSeconds"`
	GPU             string `json:"gpu,omitempty"`
}

// ExtensionPointSpec declares one typed, bounded extension slot a parent
// plugin exposes for child plugins to implement.
type ExtensionPointSpec struct {
	ID                 string                 `json:"id"`
	Interface          string                 `json:"interface"`
	APIFloor           string                 `json:"apiFloor"`
	APICeiling         string                 `json:"apiCeiling"`
	DisplayName        LocaleString           `json:"displayName"`
	Description        LocaleString           `json:"description,omitempty"`
	InputFields        []ConfigFieldSpec      `json:"inputFields,omitempty"`
	OutputFields       []ConfigFieldSpec      `json:"outputFields,omitempty"`
	PermissionCeiling  []string               `json:"permissionCeiling,omitempty"`
	MaxChildren        int                    `json:"maxChildren"`
	MaxPayloadBytes    int                    `json:"maxPayloadBytes"`
	CallTimeoutSeconds int                    `json:"callTimeoutSeconds"`
	MaxConcurrentCalls int                    `json:"maxConcurrentCalls"`
	ResourceCeiling    *ExtensionResourceSpec `json:"resourceCeiling,omitempty"`
}

// ExtensionBindingSpec declares a child plugin's binding to one extension
// point exposed by a parent plugin. A package declaring Extends must not
// declare ExtensionPoints (depth-1 composition).
type ExtensionBindingSpec struct {
	ParentPluginID       string                 `json:"parentPluginID"`
	ExtensionPointID     string                 `json:"extensionPointID"`
	Interface            string                 `json:"interface"`
	InterfaceVersion     string                 `json:"interfaceVersion"`
	RequestedPermissions []string               `json:"requestedPermissions,omitempty"`
	RequiredResources    *ExtensionResourceSpec `json:"requiredResources,omitempty"`
}

// SourceArtifact binds a conveyed package to its source.json sidecar.
type SourceArtifact struct {
	File     string `json:"file"`
	SHA256   string `json:"sha256"`
	OfferURL string `json:"offerURL"`
}

// UpdatePin binds a package update source by artifact hash or signing-key ID.
type UpdatePin struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// StatusFieldSpec is one typed field in the server-rendered plugin status.
type StatusFieldSpec struct {
	Name  string       `json:"name"`
	Type  string       `json:"type"`
	Label LocaleString `json:"label"`
}

// ParsePackageManifest decodes one strict JSON package artifact and validates it.
func ParsePackageManifest(data []byte) (PackageManifest, error) {
	if err := rejectDuplicateJSONKeys(data); err != nil {
		return PackageManifest{}, fmt.Errorf("plugin package: decode: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var manifest PackageManifest
	if err := decoder.Decode(&manifest); err != nil {
		return PackageManifest{}, fmt.Errorf("plugin package: decode: %w", err)
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return PackageManifest{}, err
	}
	if err := ValidatePackageManifest(manifest); err != nil {
		return PackageManifest{}, err
	}
	return manifest, nil
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return fmt.Errorf("plugin package: trailing JSON document")
		}
		return fmt.Errorf("plugin package: trailing data: %w", err)
	}
	return nil
}

// ValidatePackageManifest applies the same packaging rules to every plugin tier.
func ValidatePackageManifest(manifest PackageManifest) error {
	if manifest.SchemaVersion != PackageSchemaVersion {
		return fmt.Errorf("plugin package: schemaVersion %d, want %d", manifest.SchemaVersion, PackageSchemaVersion)
	}
	if !slugPattern.MatchString(manifest.ID) {
		return fmt.Errorf("plugin package: invalid ID %q", manifest.ID)
	}
	if !semver.IsValid(normalizeSemver(manifest.Version)) {
		return fmt.Errorf("plugin package %s: version %q must be semver", manifest.ID, manifest.Version)
	}
	if manifest.Tier != TierDomain && manifest.Tier != TierWorkflow && manifest.Tier != TierIntegration {
		return fmt.Errorf("plugin package %s: unknown tier %q", manifest.ID, manifest.Tier)
	}
	if err := validatePackageCapabilities(manifest); err != nil {
		return err
	}
	if err := validatePackageDescriptors(manifest); err != nil {
		return err
	}
	if err := validatePackageOutbound(manifest); err != nil {
		return err
	}
	if err := validatePackageExtensionsSelf(manifest); err != nil {
		return err
	}
	if err := validateSourceArtifact(manifest.Source); err != nil {
		return fmt.Errorf("plugin package %s: %w", manifest.ID, err)
	}
	if err := validateUpdatePin(manifest.UpdatePin); err != nil {
		return fmt.Errorf("plugin package %s: %w", manifest.ID, err)
	}
	if err := validatePackageViewerSurfaces(manifest); err != nil {
		return err
	}
	return validateStatus(manifest)
}

func validatePackageCapabilities(manifest PackageManifest) error {
	if len(manifest.Capabilities) == 0 {
		return fmt.Errorf("plugin package %s: at least one capability is required", manifest.ID)
	}
	if err := capabilities.ValidateManifestEntries(manifest.Capabilities); err != nil {
		return fmt.Errorf("plugin package %s: %w", manifest.ID, err)
	}
	return nil
}

func validatePackageDescriptors(manifest PackageManifest) error {
	bundle := Bundle{
		ID:           ID(manifest.ID),
		Version:      manifest.Version,
		SDKFloor:     sdk.Version,
		SDKCeiling:   sdk.Version,
		DisplayName:  L("Package"),
		MediaLabel:   L("Media"),
		MediaClasses: []string{"video"},
		Layouts:      []LayoutSpec{{ID: "home", Role: "browse"}},
		ConfigFields: manifest.ConfigFields,
		Permissions:  manifest.Permissions,
		Actions:      manifest.Actions,
	}
	if err := Validate(bundle); err != nil {
		return fmt.Errorf("plugin package %s descriptors: %w", manifest.ID, err)
	}
	declared := map[string]bool{}
	for _, permission := range manifest.Permissions {
		declared[permission.Kind] = true
	}
	for _, action := range manifest.Actions {
		for _, permission := range action.RequiredPermissions {
			if !declared[permission] {
				return fmt.Errorf("plugin package %s: action %q requires undeclared permission %q", manifest.ID, action.ID, permission)
			}
		}
	}
	return nil
}

func validatePermissions(pluginID, version string, perms []PermissionSpec) error {
	if len(perms) == 0 {
		return nil
	}
	bundleVersion := strings.TrimSpace(version)
	if bundleVersion == "" {
		bundleVersion = "1.0.0"
	}
	bundle := Bundle{
		ID:           ID(pluginID),
		Version:      bundleVersion,
		SDKFloor:     sdk.Version,
		SDKCeiling:   sdk.Version,
		DisplayName:  L("Package"),
		MediaLabel:   L("Media"),
		MediaClasses: []string{"video"},
		Layouts:      []LayoutSpec{{ID: "home", Role: "browse"}},
		Permissions:  perms,
	}
	if err := Validate(bundle); err != nil {
		return fmt.Errorf("plugin package %s permissions: %w", pluginID, err)
	}
	return nil
}

func validatePackageOutbound(manifest PackageManifest) error {
	if manifest.Tier == TierWorkflow && (len(manifest.Permissions) > 0 || len(manifest.Outbound) > 0) {
		return fmt.Errorf("plugin package %s: Workflow tier cannot declare Integration permissions or outbound endpoints", manifest.ID)
	}
	_, err := NewOutboundAllowlist([]OutboundDeclaration{{PluginID: ID(manifest.ID), Origins: manifest.Outbound}})
	return err
}

func validatePackageExtensionsSelf(manifest PackageManifest) error {
	if manifest.Tier == TierWorkflow && (len(manifest.ExtensionPoints) > 0 || len(manifest.Extends) > 0) {
		return fmt.Errorf("plugin package %s: Workflow tier cannot declare extensionPoints or extends", manifest.ID)
	}
	if len(manifest.ExtensionPoints) > 0 && len(manifest.Extends) > 0 {
		return fmt.Errorf("plugin package %s: cannot declare both extensionPoints and extends (depth-1 composition)", manifest.ID)
	}
	declaredPerms := map[string]bool{}
	for _, perm := range manifest.Permissions {
		declaredPerms[perm.Kind] = true
	}
	requireDeclared := manifest.Tier == TierIntegration
	if err := validateExtensionPoints(manifest.ID, manifest.Version, declaredPerms, requireDeclared, manifest.ExtensionPoints); err != nil {
		return err
	}
	return validateExtensionBindings(manifest.ID, declaredPerms, true, manifest.Extends)
}

func validateExtensionPoints(pluginID, version string, declaredPerms map[string]bool, requireDeclared bool, points []ExtensionPointSpec) error {
	if len(points) > MaxExtensionPoints {
		return fmt.Errorf("plugin package %s: at most %d extension points may be declared", pluginID, MaxExtensionPoints)
	}
	slotIDs := make(map[string]bool, len(points))
	for _, slot := range points {
		if !slugPattern.MatchString(slot.ID) {
			return fmt.Errorf("plugin package %s: extension point ID %q must be a lowercase slug", pluginID, slot.ID)
		}
		if slotIDs[slot.ID] {
			return fmt.Errorf("plugin package %s: duplicate extension point ID %q", pluginID, slot.ID)
		}
		slotIDs[slot.ID] = true
		if err := validateExtensionInterface(slot.Interface); err != nil {
			return fmt.Errorf("plugin package %s: extension point %q interface: %w", pluginID, slot.ID, err)
		}
		if err := validateExtensionAPIRange(slot.APIFloor, slot.APICeiling); err != nil {
			return fmt.Errorf("plugin package %s: extension point %q: %w", pluginID, slot.ID, err)
		}
		if len(slot.DisplayName) == 0 || strings.TrimSpace(slot.DisplayName.Resolve("")) == "" {
			return fmt.Errorf("plugin package %s: extension point %q displayName is required", pluginID, slot.ID)
		}
		if err := validateLocaleString(slot.DisplayName); err != nil {
			return fmt.Errorf("plugin package %s: extension point %q displayName: %w", pluginID, slot.ID, err)
		}
		if err := validateLocaleString(slot.Description); err != nil {
			return fmt.Errorf("plugin package %s: extension point %q description: %w", pluginID, slot.ID, err)
		}
		if err := validateExtensionFields(pluginID, version, slot.ID, "input", slot.InputFields); err != nil {
			return err
		}
		if err := validateExtensionFields(pluginID, version, slot.ID, "output", slot.OutputFields); err != nil {
			return err
		}
		if err := validateExtensionPermSet(pluginID, "extension point "+slot.ID+" permissionCeiling", slot.PermissionCeiling, declaredPerms, requireDeclared); err != nil {
			return err
		}
		if slot.MaxChildren <= 0 || slot.MaxChildren > MaxExtensionChildren {
			return fmt.Errorf("plugin package %s: extension point %q maxChildren %d must be between 1 and %d", pluginID, slot.ID, slot.MaxChildren, MaxExtensionChildren)
		}
		if slot.MaxPayloadBytes <= 0 || slot.MaxPayloadBytes > MaxExtensionPayloadBytes {
			return fmt.Errorf("plugin package %s: extension point %q maxPayloadBytes %d must be between 1 and %d", pluginID, slot.ID, slot.MaxPayloadBytes, MaxExtensionPayloadBytes)
		}
		if slot.CallTimeoutSeconds <= 0 || slot.CallTimeoutSeconds > MaxExtensionTimeoutSeconds {
			return fmt.Errorf("plugin package %s: extension point %q callTimeoutSeconds %d must be between 1 and %d", pluginID, slot.ID, slot.CallTimeoutSeconds, MaxExtensionTimeoutSeconds)
		}
		if slot.MaxConcurrentCalls <= 0 || slot.MaxConcurrentCalls > MaxExtensionConcurrentCalls {
			return fmt.Errorf("plugin package %s: extension point %q maxConcurrentCalls %d must be between 1 and %d", pluginID, slot.ID, slot.MaxConcurrentCalls, MaxExtensionConcurrentCalls)
		}
		if slot.ResourceCeiling != nil {
			if err := validateExtensionResource(*slot.ResourceCeiling); err != nil {
				return fmt.Errorf("plugin package %s: extension point %q resourceCeiling: %w", pluginID, slot.ID, err)
			}
		}
	}
	return nil
}

func validateExtensionBindings(pluginID string, declaredPerms map[string]bool, requireDeclared bool, bindings []ExtensionBindingSpec) error {
	seenBindings := make(map[string]bool, len(bindings))
	for _, binding := range bindings {
		if !slugPattern.MatchString(binding.ParentPluginID) {
			return fmt.Errorf("plugin package %s: extension parentPluginID %q must be a lowercase slug", pluginID, binding.ParentPluginID)
		}
		if binding.ParentPluginID == pluginID {
			return fmt.Errorf("plugin package %s: plugin cannot extend itself", pluginID)
		}
		if !slugPattern.MatchString(binding.ExtensionPointID) {
			return fmt.Errorf("plugin package %s: extensionPointID %q must be a lowercase slug", pluginID, binding.ExtensionPointID)
		}
		bindingKey := binding.ParentPluginID + "\x00" + binding.ExtensionPointID
		if seenBindings[bindingKey] {
			return fmt.Errorf("plugin package %s: duplicate extension binding (%s, %s)", pluginID, binding.ParentPluginID, binding.ExtensionPointID)
		}
		seenBindings[bindingKey] = true
		if err := validateExtensionInterface(binding.Interface); err != nil {
			return fmt.Errorf("plugin package %s: extension interface: %w", pluginID, err)
		}
		if !semver.IsValid(normalizeSemver(binding.InterfaceVersion)) {
			return fmt.Errorf("plugin package %s: extension interfaceVersion %q must be semver", pluginID, binding.InterfaceVersion)
		}
		if err := validateExtensionPermSet(pluginID, "extension requestedPermissions", binding.RequestedPermissions, declaredPerms, requireDeclared); err != nil {
			return err
		}
		if binding.RequiredResources != nil {
			if err := validateExtensionResource(*binding.RequiredResources); err != nil {
				return fmt.Errorf("plugin package %s: extension requiredResources: %w", pluginID, err)
			}
		}
	}
	return nil
}

func validateExtensionInterface(value string) error {
	if value == "" || len(value) > MaxExtensionInterfaceLength || !extensionInterfacePattern.MatchString(value) {
		return fmt.Errorf("%q must be 1-%d bytes matching %s", value, MaxExtensionInterfaceLength, extensionInterfacePattern.String())
	}
	return nil
}

func validateExtensionAPIRange(floor, ceiling string) error {
	if !semver.IsValid(normalizeSemver(floor)) {
		return fmt.Errorf("apiFloor %q must be semver", floor)
	}
	if !semver.IsValid(normalizeSemver(ceiling)) {
		return fmt.Errorf("apiCeiling %q must be semver", ceiling)
	}
	if semver.Compare(normalizeSemver(floor), normalizeSemver(ceiling)) > 0 {
		return fmt.Errorf("apiFloor %q exceeds apiCeiling %q", floor, ceiling)
	}
	return nil
}

func validateExtensionFields(pluginID, version, slotID, role string, fields []ConfigFieldSpec) error {
	if len(fields) == 0 {
		return nil
	}
	bundleVersion := strings.TrimSpace(version)
	if bundleVersion == "" {
		bundleVersion = "1.0.0"
	}
	synthetic := Bundle{
		ID:           ID(pluginID),
		Version:      bundleVersion,
		SDKFloor:     sdk.Version,
		SDKCeiling:   sdk.Version,
		DisplayName:  L("Package"),
		MediaLabel:   L("Media"),
		MediaClasses: []string{"video"},
		Layouts:      []LayoutSpec{{ID: "home", Role: "browse"}},
		ConfigFields: fields,
	}
	if err := Validate(synthetic); err != nil {
		return fmt.Errorf("plugin package %s: extension point %q %s fields: %w", pluginID, slotID, role, err)
	}
	return nil
}

func validateExtensionPermSet(pluginID, label string, perms []string, declared map[string]bool, requireDeclared bool) error {
	known := PermissionKinds()
	seen := make(map[string]bool, len(perms))
	for _, perm := range perms {
		if !contains(known, perm) {
			return fmt.Errorf("plugin package %s: %s references unknown permission %q", pluginID, label, perm)
		}
		if seen[perm] {
			return fmt.Errorf("plugin package %s: %s contains duplicate permission %q", pluginID, label, perm)
		}
		seen[perm] = true
		if requireDeclared && !declared[perm] {
			return fmt.Errorf("plugin package %s: %s requires undeclared permission %q", pluginID, label, perm)
		}
	}
	return nil
}

func validateExtensionResource(res ExtensionResourceSpec) error {
	if res.CPUUnits <= 0 {
		return fmt.Errorf("cpuUnits must be positive")
	}
	if res.MemoryBytes <= 0 {
		return fmt.Errorf("memoryBytes must be positive")
	}
	if res.ScratchBytes < 0 {
		return fmt.Errorf("scratchBytes must be non-negative")
	}
	if res.WallTimeSeconds <= 0 {
		return fmt.Errorf("wallTimeSeconds must be positive")
	}
	if _, ok := gpuRank(res.GPU); !ok {
		return fmt.Errorf("gpu %q must be empty, none, optional, or required", res.GPU)
	}
	return nil
}

func gpuRank(gpu string) (int, bool) {
	switch gpu {
	case "", "none":
		return 0, true
	case "optional":
		return 1, true
	case "required":
		return 2, true
	default:
		return 0, false
	}
}

// ValidatePackageExtensions verifies all cross-manifest extension bindings:
// depth-1 composition, acyclic bindings, existing parent slots, interface and
// semver range match, permission and resource ceilings, and per-slot child caps.
func ValidatePackageExtensions(manifests []PackageManifest) error {
	byID := make(map[string]PackageManifest, len(manifests))
	slotsByKey := make(map[string]ExtensionPointSpec)
	for _, m := range manifests {
		if err := ValidatePackageManifest(m); err != nil {
			return err
		}
		if _, exists := byID[m.ID]; exists {
			return fmt.Errorf("plugin package: duplicate manifest ID %q", m.ID)
		}
		byID[m.ID] = m
		for _, slot := range m.ExtensionPoints {
			slotsByKey[m.ID+"\x00"+slot.ID] = slot
		}
	}

	childCounts := make(map[string]int)
	edges := make(map[string][]string, len(manifests))
	for _, m := range manifests {
		for _, ext := range m.Extends {
			parent, ok := byID[ext.ParentPluginID]
			if !ok {
				return fmt.Errorf("plugin package %s: extension references unknown parent %q", m.ID, ext.ParentPluginID)
			}
			if len(parent.Extends) > 0 {
				return fmt.Errorf("plugin package %s: parent %q extends another plugin (depth-1 exceeded)", m.ID, parent.ID)
			}
			edges[m.ID] = append(edges[m.ID], parent.ID)
			slotKey := ext.ParentPluginID + "\x00" + ext.ExtensionPointID
			slot, ok := slotsByKey[slotKey]
			if !ok {
				return fmt.Errorf("plugin package %s: parent %q declares no extension point %q", m.ID, ext.ParentPluginID, ext.ExtensionPointID)
			}
			if ext.Interface != slot.Interface {
				return fmt.Errorf("plugin package %s: extension interface %q does not match parent slot %q interface %q", m.ID, ext.Interface, slot.ID, slot.Interface)
			}
			ver := normalizeSemver(ext.InterfaceVersion)
			floor := normalizeSemver(slot.APIFloor)
			ceil := normalizeSemver(slot.APICeiling)
			if semver.Compare(ver, floor) < 0 || semver.Compare(ver, ceil) > 0 {
				return fmt.Errorf("plugin package %s: interfaceVersion %q outside parent range [%s, %s]", m.ID, ext.InterfaceVersion, slot.APIFloor, slot.APICeiling)
			}
			ceilPerms := make(map[string]bool, len(slot.PermissionCeiling))
			for _, perm := range slot.PermissionCeiling {
				ceilPerms[perm] = true
			}
			for _, perm := range ext.RequestedPermissions {
				if !ceilPerms[perm] {
					return fmt.Errorf("plugin package %s: requested permission %q exceeds parent permissionCeiling", m.ID, perm)
				}
			}
			if ext.RequiredResources != nil {
				if slot.ResourceCeiling == nil {
					return fmt.Errorf("plugin package %s: extension declares requiredResources without parent resourceCeiling", m.ID)
				}
				if err := checkExtensionResourcesWithinCeiling(*ext.RequiredResources, *slot.ResourceCeiling); err != nil {
					return fmt.Errorf("plugin package %s: %w", m.ID, err)
				}
			}
			childCounts[slotKey]++
			if childCounts[slotKey] > slot.MaxChildren || childCounts[slotKey] > MaxExtensionChildren {
				return fmt.Errorf("plugin package %s: extension point %s/%s exceeds maxChildren %d", m.ID, ext.ParentPluginID, ext.ExtensionPointID, slot.MaxChildren)
			}
		}
	}

	visitState := make(map[string]int, len(manifests))
	var visit func(id string) error
	visit = func(id string) error {
		switch visitState[id] {
		case 1:
			return fmt.Errorf("plugin package: extension cycle involving %q", id)
		case 2:
			return nil
		}
		visitState[id] = 1
		for _, next := range edges[id] {
			if err := visit(next); err != nil {
				return err
			}
		}
		visitState[id] = 2
		return nil
	}
	for _, m := range manifests {
		if err := visit(m.ID); err != nil {
			return err
		}
	}
	return nil
}

func checkExtensionResourcesWithinCeiling(req, ceil ExtensionResourceSpec) error {
	if req.CPUUnits > ceil.CPUUnits {
		return fmt.Errorf("required cpuUnits %d exceeds ceiling %d", req.CPUUnits, ceil.CPUUnits)
	}
	if req.MemoryBytes > ceil.MemoryBytes {
		return fmt.Errorf("required memoryBytes %d exceeds ceiling %d", req.MemoryBytes, ceil.MemoryBytes)
	}
	if req.ScratchBytes > ceil.ScratchBytes {
		return fmt.Errorf("required scratchBytes %d exceeds ceiling %d", req.ScratchBytes, ceil.ScratchBytes)
	}
	if req.WallTimeSeconds > ceil.WallTimeSeconds {
		return fmt.Errorf("required wallTimeSeconds %d exceeds ceiling %d", req.WallTimeSeconds, ceil.WallTimeSeconds)
	}
	reqGPU, _ := gpuRank(req.GPU)
	ceilGPU, _ := gpuRank(ceil.GPU)
	if reqGPU > ceilGPU {
		return fmt.Errorf("required gpu %q exceeds ceiling %q", req.GPU, ceil.GPU)
	}
	return nil
}

func validateSourceArtifact(source *SourceArtifact) error {
	if source == nil {
		return nil
	}
	if source.File != "source.json" {
		return fmt.Errorf("source artifact file %q, want source.json", source.File)
	}
	if !validSHA256(source.SHA256) {
		return fmt.Errorf("source artifact sha256 must be lowercase hex")
	}
	parsed, err := url.Parse(source.OfferURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return fmt.Errorf("source artifact offerURL must be https")
	}
	return nil
}

func validateUpdatePin(pin *UpdatePin) error {
	if pin == nil {
		return nil
	}
	switch pin.Kind {
	case UpdatePinHash:
		if !validSHA256(pin.Value) {
			return fmt.Errorf("update hash pin must be lowercase sha256")
		}
	case UpdatePinSigningKey:
		if strings.TrimSpace(pin.Value) == "" {
			return fmt.Errorf("update signing-key pin is blank")
		}
	default:
		return fmt.Errorf("unknown update pin kind %q", pin.Kind)
	}
	return nil
}

func validSHA256(value string) bool {
	if len(value) != 64 || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func validateStatus(manifest PackageManifest) error {
	seen := map[string]bool{}
	for _, field := range manifest.Status {
		if !slugPattern.MatchString(field.Name) {
			return fmt.Errorf("plugin package %s: invalid status field %q", manifest.ID, field.Name)
		}
		if !contains(FieldTypes(), field.Type) {
			return fmt.Errorf("plugin package %s: status field %q has unknown type %q", manifest.ID, field.Name, field.Type)
		}
		if strings.TrimSpace(field.Label.Resolve("")) == "" {
			return fmt.Errorf("plugin package %s: status field %q label is required", manifest.ID, field.Name)
		}
		if seen[field.Name] {
			return fmt.Errorf("plugin package %s: duplicate status field %q", manifest.ID, field.Name)
		}
		seen[field.Name] = true
	}
	return nil
}

func validatePackageViewerSurfaces(manifest PackageManifest) error {
	if len(manifest.ViewerSurfaces) == 0 {
		return nil
	}
	if manifest.Tier != TierIntegration {
		return fmt.Errorf("plugin package %s: viewerSurfaces requires integration tier", manifest.ID)
	}
	return validateViewerSurfaces(manifest.ID, manifest.ViewerSurfaces)
}

func validateViewerSurfaces(pluginID string, surfaces []ViewerSurfaceSpec) error {
	if len(surfaces) == 0 {
		return nil
	}
	if len(surfaces) > MaxViewerSurfaces {
		return fmt.Errorf("plugin package %s: viewerSurfaces count %d exceeds %d", pluginID, len(surfaces), MaxViewerSurfaces)
	}
	seen := make(map[string]bool, len(surfaces))
	for _, spec := range surfaces {
		if !slugPattern.MatchString(spec.ID) {
			return fmt.Errorf("plugin package %s: viewerSurface ID %q must be a lowercase slug", pluginID, spec.ID)
		}
		if seen[spec.ID] {
			return fmt.Errorf("plugin package %s: duplicate viewerSurface ID %q", pluginID, spec.ID)
		}
		seen[spec.ID] = true
		switch spec.Placement {
		case ViewerSurfacePlacementSearch, ViewerSurfacePlacementWorkflow, ViewerSurfacePlacementEntityDetail:
		default:
			return fmt.Errorf("plugin package %s: viewerSurface %q unknown placement %q", pluginID, spec.ID, spec.Placement)
		}
		if len(spec.Title) == 0 || strings.TrimSpace(spec.Title.Resolve("")) == "" {
			return fmt.Errorf("plugin package %s: viewerSurface %q title is required", pluginID, spec.ID)
		}
		for field, value := range map[string]LocaleString{
			"title":             spec.Title,
			"navLabel":          spec.NavLabel,
			"description":       spec.Description,
			"searchPlaceholder": spec.SearchPlaceholder,
		} {
			if err := validateLocaleString(value); err != nil {
				return fmt.Errorf("plugin package %s: viewerSurface %q %s: %w", pluginID, spec.ID, field, err)
			}
			for tag, text := range value {
				if viewerSurfaceTagPattern.MatchString(text) {
					return fmt.Errorf("plugin package %s: viewerSurface %q %s[%s] contains forbidden markup", pluginID, spec.ID, field, tag)
				}
			}
		}
	}
	return nil
}

// ValidateExtensionBinding verifies that one child binding matches a parent's
// declared ExtensionPointSpec (interface, semver range, permissions, and resources).
func ValidateExtensionBinding(slot ExtensionPointSpec, ext ExtensionBindingSpec) error {
	if ext.ExtensionPointID != slot.ID {
		return fmt.Errorf("extension point %q does not match %q", ext.ExtensionPointID, slot.ID)
	}
	if ext.Interface != slot.Interface {
		return fmt.Errorf("extension interface %q does not match parent slot %q interface %q", ext.Interface, slot.ID, slot.Interface)
	}
	ver := normalizeSemver(ext.InterfaceVersion)
	floor := normalizeSemver(slot.APIFloor)
	ceil := normalizeSemver(slot.APICeiling)
	if semver.Compare(ver, floor) < 0 || semver.Compare(ver, ceil) > 0 {
		return fmt.Errorf("interfaceVersion %q outside parent range [%s, %s]", ext.InterfaceVersion, slot.APIFloor, slot.APICeiling)
	}
	ceilPerms := make(map[string]bool, len(slot.PermissionCeiling))
	for _, perm := range slot.PermissionCeiling {
		ceilPerms[perm] = true
	}
	for _, perm := range ext.RequestedPermissions {
		if !ceilPerms[perm] {
			return fmt.Errorf("requested permission %q exceeds parent permissionCeiling", perm)
		}
	}
	if ext.RequiredResources != nil {
		if slot.ResourceCeiling == nil {
			return errors.New("extension declares requiredResources without parent resourceCeiling")
		}
		if err := checkExtensionResourcesWithinCeiling(*ext.RequiredResources, *slot.ResourceCeiling); err != nil {
			return err
		}
	}
	return nil
}
