package plugin

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/beamfall/core/internal/skins"
	sdk "github.com/beamfall/plugin-sdk"
)

const (
	// BFPFormatVersion is the archive container schema version for .bfp bundles.
	BFPFormatVersion = 1
	// BFPABIVersion is the stdin/stdout JSON envelope ABI version for WASI addons.
	BFPABIVersion = 1

	BFPManifestPath = "manifest.json"
	BFPBundlePath   = "bundle.json"
	BFPWasmPath     = "plugin.wasm"

	BFPRuntimeDeclarative = "declarative"
	BFPRuntimeWasmWASIV1  = "wasm-wasi-v1"
	BFPRuntimeWorker      = "worker"

	// MaxBFPArchiveBytes caps the outer ZIP size accepted for install/sideload.
	MaxBFPArchiveBytes     = 32 << 20
	MaxBFPManifestBytes    = 64 << 10
	MaxBFPBundleBytes      = 4 << 20
	MaxBFPWasmBytes        = 24 << 20
	MaxBFPWorkerBytes      = 24 << 20
	MaxBFPWorkerEntries    = 16
	MaxBFPWorkerTotalBytes = 48 << 20

	// MaxBFPSchedules caps scheduled task declarations per .bfp package.
	MaxBFPSchedules = 16
	// MaxBFPSkins caps color skin presets declared by one .bfp package.
	MaxBFPSkins = 16
	// MaxBFPSkinTokens caps semantic color tokens per skin preset.
	MaxBFPSkinTokens = 64
	// MaxBFPInterval caps recurring schedule intervals (1 week in minutes).
	MaxBFPInterval = 10080
)

var (
	bfpZIPMagic      = []byte{'P', 'K', 0x03, 0x04}
	bfpWasmMagic     = []byte{0x00, 'a', 's', 'm'}
	bfpEpoch         = time.Unix(0, 0).UTC()
	bfpSkinTokenRe   = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,63}$`)
	bfpHexColorRe    = regexp.MustCompile(`^#([0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)
	bfpWorkerEntryRe = regexp.MustCompile(`^workers/[a-z0-9]+-[a-z0-9]+/worker$`)
	allowedBFPCaps   = []string{
		"action",
		"event",
		"extension",
		"importer",
		"library-setup",
		"live-source",
		"metadata",
		"outbound",
		"parser",
		"plugin-secret",
		"read-catalog",
		"read-playback-state",
		"schedule",
		"scorer",
		"scrobble",
		"state",
		"subtitle",
		"surface",
		"webhook",
		"write-artwork",
		"write-collections",
		"write-markers",
		"write-metadata",
		"write-watch-state",
	}
	allowedBFPEvents = []string{
		"library.scanned",
		"media.added",
		"media.removed",
		"media.updated",
		"playback.started",
		"playback.stopped",
		"playback.watched",
	}
	ErrInvalidBFP    = errors.New("invalid plugin package (.bfp)")
	ErrTamperedBFP   = errors.New("plugin package checksum verification failed")
	ErrOversizedBFP  = errors.New("plugin package exceeds size limit")
	ErrInvalidBFPCap = errors.New("plugin package declares unsupported capability")
)

// BFPManifestSchedule declares one background task triggered by Core's durable scheduler.
type BFPManifestSchedule struct {
	ID              string `json:"id"`
	DisplayName     string `json:"displayName,omitempty"`
	TriggerKind     string `json:"triggerKind"`
	Interval        int    `json:"interval,omitempty"`
	Unit            string `json:"unit,omitempty"`
	Hour            int    `json:"hour,omitempty"`
	Minute          int    `json:"minute,omitempty"`
	Weekday         int    `json:"weekday,omitempty"`
	DefaultDisabled bool   `json:"defaultDisabled,omitempty"`
}

// BFPManifestSkin declares one color-only theme preset validated against WCAG 2.2 AA contrast.
type BFPManifestSkin struct {
	ID     string            `json:"id"`
	Name   string            `json:"name"`
	Mode   string            `json:"mode"`
	Tokens map[string]string `json:"tokens"`
}

// BFPManifest is the canonical manifest.json header carried inside a .bfp archive.
type BFPManifest struct {
	FormatVersion      int                    `json:"formatVersion"`
	PluginID           string                 `json:"pluginID"`
	Version            string                 `json:"version"`
	SDKFloor           string                 `json:"sdkFloor,omitempty"`
	SDKCeiling         string                 `json:"sdkCeiling,omitempty"`
	Runtime            string                 `json:"runtime"`
	WasmEntry          string                 `json:"wasmEntry,omitempty"`
	WasmSHA256         string                 `json:"wasmSHA256,omitempty"`
	Capabilities       []string               `json:"capabilities,omitempty"`
	ABIVersion         int                    `json:"abiVersion,omitempty"`
	ScorerThreshold    float64                `json:"scorer_threshold,omitempty"`
	ViewerSurfaces     []ViewerSurfaceSpec    `json:"viewerSurfaces,omitempty"`
	Outbound           []string               `json:"outbound,omitempty"`
	ExtensionPoints    []ExtensionPointSpec   `json:"extensionPoints,omitempty"`
	Extends            []ExtensionBindingSpec `json:"extends,omitempty"`
	Permissions        []PermissionSpec       `json:"permissions,omitempty"`
	Schedules          []BFPManifestSchedule  `json:"schedules,omitempty"`
	EventSubscriptions []string               `json:"eventSubscriptions,omitempty"`
	Skins              []BFPManifestSkin      `json:"skins,omitempty"`
}

// Validate checks static BFPManifest invariants including runtime fields,
// ScorerThreshold bounds (0 when unset, or (0, 1] finite), capability-gated
// surfaces/outbound/extensions/schedules/events, depth-1 extension mutual
// exclusion, and WCAG-2.2 AA contrast on any declared skins.
func (m BFPManifest) Validate() error {
	if m.FormatVersion != BFPFormatVersion {
		return fmt.Errorf("%w: unsupported format version %d", ErrInvalidBFP, m.FormatVersion)
	}
	if strings.TrimSpace(m.PluginID) == "" {
		return fmt.Errorf("%w: pluginID is required", ErrInvalidBFP)
	}
	if strings.TrimSpace(m.Version) == "" {
		return fmt.Errorf("%w: version is required", ErrInvalidBFP)
	}
	if err := validateScorerThreshold(m.ScorerThreshold); err != nil {
		return err
	}
	if err := validatePermissions(m.PluginID, m.Version, m.Permissions); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidBFP, err)
	}
	if err := validateBFPSkins(m.PluginID, m.Skins); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidBFP, err)
	}
	switch m.Runtime {
	case BFPRuntimeDeclarative:
		if m.WasmEntry != "" || m.WasmSHA256 != "" || len(m.Capabilities) > 0 || m.ABIVersion != 0 || m.ScorerThreshold != 0 ||
			len(m.ViewerSurfaces) > 0 || len(m.Outbound) > 0 || len(m.ExtensionPoints) > 0 || len(m.Extends) > 0 ||
			len(m.Schedules) > 0 || len(m.EventSubscriptions) > 0 {
			return fmt.Errorf("%w: declarative package cannot declare WASM fields", ErrInvalidBFP)
		}
	case BFPRuntimeWasmWASIV1:
		if m.ABIVersion != BFPABIVersion {
			return fmt.Errorf("%w: unsupported WASM ABI version %d", ErrInvalidBFP, m.ABIVersion)
		}
		if m.WasmEntry != BFPWasmPath {
			return fmt.Errorf("%w: wasmEntry must be %q", ErrInvalidBFP, BFPWasmPath)
		}
		return m.validateExecutableFields()
	case BFPRuntimeWorker:
		if m.ABIVersion != BFPABIVersion {
			return fmt.Errorf("%w: unsupported worker ABI version %d", ErrInvalidBFP, m.ABIVersion)
		}
		if m.WasmEntry != "" || m.WasmSHA256 != "" {
			return fmt.Errorf("%w: worker package cannot declare WASM entry or digest", ErrInvalidBFP)
		}
		return m.validateExecutableFields()
	default:
		return fmt.Errorf("%w: unknown runtime %q", ErrInvalidBFP, m.Runtime)
	}
	return nil
}

func (m BFPManifest) validateExecutableFields() error {
	caps, err := normalizeBFPCapabilities(m.Capabilities, true)
	if err != nil {
		return err
	}
	hasCap := make(map[string]bool, len(caps))
	for _, capName := range caps {
		hasCap[capName] = true
	}
	if len(m.ViewerSurfaces) > 0 {
		if !hasCap["surface"] {
			return fmt.Errorf("%w: viewerSurfaces requires %q capability", ErrInvalidBFP, "surface")
		}
		if err := validateViewerSurfaces(m.PluginID, m.ViewerSurfaces); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidBFP, err)
		}
	}
	if len(m.Outbound) > 0 {
		if !hasCap["outbound"] {
			return fmt.Errorf("%w: outbound requires %q capability", ErrInvalidBFP, "outbound")
		}
		for _, rawOrigin := range m.Outbound {
			if _, err := NormalizeOutboundOrigin(rawOrigin); err != nil {
				return fmt.Errorf("%w: invalid outbound origin %q: %v", ErrInvalidBFP, rawOrigin, err)
			}
		}
	}
	if len(m.ExtensionPoints) > 0 && len(m.Extends) > 0 {
		return fmt.Errorf("%w: extensionPoints and extends are mutually exclusive (depth-1 invariant)", ErrInvalidBFP)
	}
	if len(m.ExtensionPoints) > 0 || len(m.Extends) > 0 {
		if !hasCap["extension"] {
			return fmt.Errorf("%w: extensions require %q capability", ErrInvalidBFP, "extension")
		}
	}
	declaredPerms := make(map[string]bool, len(m.Permissions))
	for _, perm := range m.Permissions {
		declaredPerms[perm.Kind] = true
	}
	requireDeclared := len(m.Permissions) > 0
	if err := validateExtensionPoints(m.PluginID, m.Version, declaredPerms, requireDeclared, m.ExtensionPoints); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidBFP, err)
	}
	if err := validateExtensionBindings(m.PluginID, declaredPerms, requireDeclared, m.Extends); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidBFP, err)
	}
	if len(m.Schedules) > 0 {
		if !hasCap["schedule"] {
			return fmt.Errorf("%w: schedules require %q capability", ErrInvalidBFP, "schedule")
		}
		if err := validateBFPSchedules(m.PluginID, m.Schedules); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidBFP, err)
		}
	}
	if len(m.EventSubscriptions) > 0 {
		if !hasCap["event"] {
			return fmt.Errorf("%w: eventSubscriptions require %q capability", ErrInvalidBFP, "event")
		}
		if _, err := normalizeBFPEventSubscriptions(m.EventSubscriptions); err != nil {
			return err
		}
	}
	return nil
}

func validateScorerThreshold(threshold float64) error {
	if math.IsNaN(threshold) || math.IsInf(threshold, 0) {
		return fmt.Errorf("%w: scorer_threshold must be a finite number", ErrInvalidBFP)
	}
	if threshold == 0 {
		return nil
	}
	if threshold < 0 || threshold > 1 {
		return fmt.Errorf("%w: scorer_threshold must be in (0, 1] or 0 (unset), got %v", ErrInvalidBFP, threshold)
	}
	return nil
}

// BFPPackage holds the validated manifest, Bundle declaration, and optional WASM
// or worker payload decoded from a .bfp ZIP archive.
type BFPPackage struct {
	Manifest    BFPManifest
	Bundle      Bundle
	WasmBytes   []byte
	WorkerBytes map[string][]byte
	RawBytes    []byte
}

// BFPBuildOptions configures optional capability-gated manifest metadata inside a .bfp archive.
type BFPBuildOptions struct {
	ScorerThreshold    float64
	ViewerSurfaces     []ViewerSurfaceSpec
	Outbound           []string
	ExtensionPoints    []ExtensionPointSpec
	Extends            []ExtensionBindingSpec
	Permissions        []PermissionSpec
	Schedules          []BFPManifestSchedule
	EventSubscriptions []string
	Skins              []BFPManifestSkin
}

// IsBFP reports whether raw carries a ZIP local-file-header signature.
func IsBFP(raw []byte) bool {
	return len(raw) >= len(bfpZIPMagic) && bytes.Equal(raw[:len(bfpZIPMagic)], bfpZIPMagic)
}

// AllowedBFPCapabilities returns the closed capability vocabulary permitted for
// sandboxed WASM addons.
func AllowedBFPCapabilities() []string {
	return append([]string(nil), allowedBFPCaps...)
}

// AllowedBFPEvents returns the closed event subscription vocabulary permitted
// for event-capable WASM addons.
func AllowedBFPEvents() []string {
	return append([]string(nil), allowedBFPEvents...)
}

// BuildBFP packages a validated Bundle and optional compiled WASI module into
// a deterministic .bfp ZIP archive.
func BuildBFP(bundle Bundle, wasmBytes []byte, capabilities []string) ([]byte, error) {
	return BuildBFPWithOptions(bundle, wasmBytes, capabilities, BFPBuildOptions{})
}

// BuildBFPWithOptions packages a validated Bundle, optional compiled WASI module,
// and optional capability-gated manifest metadata into a deterministic .bfp ZIP archive.
func BuildBFPWithOptions(bundle Bundle, wasmBytes []byte, capabilities []string, opts BFPBuildOptions) ([]byte, error) {
	manifest, err := newBaseBFPManifest(bundle, capabilities, len(wasmBytes) > 0, opts)
	if err != nil {
		return nil, err
	}
	var extra map[string][]byte
	if len(wasmBytes) > 0 {
		if len(wasmBytes) > MaxBFPWasmBytes {
			return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrOversizedBFP, BFPWasmPath, MaxBFPWasmBytes)
		}
		if len(wasmBytes) < len(bfpWasmMagic) || !bytes.Equal(wasmBytes[:len(bfpWasmMagic)], bfpWasmMagic) {
			return nil, fmt.Errorf("%w: %s lacks WASM magic header", ErrInvalidBFP, BFPWasmPath)
		}
		sum := sha256.Sum256(wasmBytes)
		manifest.Runtime = BFPRuntimeWasmWASIV1
		manifest.WasmEntry = BFPWasmPath
		manifest.WasmSHA256 = hex.EncodeToString(sum[:])
		manifest.ABIVersion = BFPABIVersion
		extra = map[string][]byte{BFPWasmPath: wasmBytes}
	}
	return encodeBFPArchive(bundle, manifest, extra)
}

// BuildBFPWorker packages a validated Bundle, one or more per-platform worker
// executables (keyed by "workers/<goos>-<goarch>/worker"), and optional
// capability-gated manifest metadata into a deterministic .bfp ZIP archive.
func BuildBFPWorker(bundle Bundle, workers map[string][]byte, capabilities []string, opts BFPBuildOptions) ([]byte, error) {
	if len(workers) == 0 {
		return nil, fmt.Errorf("%w: worker package requires at least one workers/<goos>-<goarch>/worker entry", ErrInvalidBFP)
	}
	if len(workers) > MaxBFPWorkerEntries {
		return nil, fmt.Errorf("%w: worker entries exceed max %d", ErrOversizedBFP, MaxBFPWorkerEntries)
	}
	var totalBytes int64
	for path, data := range workers {
		if !isBFPWorkerEntry(path) {
			return nil, fmt.Errorf("%w: invalid worker entry path %q", ErrInvalidBFP, path)
		}
		if len(data) == 0 {
			return nil, fmt.Errorf("%w: worker entry %s is empty", ErrInvalidBFP, path)
		}
		if len(data) > MaxBFPWorkerBytes {
			return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrOversizedBFP, path, MaxBFPWorkerBytes)
		}
		totalBytes += int64(len(data))
		if totalBytes > MaxBFPWorkerTotalBytes {
			return nil, fmt.Errorf("%w: combined worker entries exceed %d bytes", ErrOversizedBFP, MaxBFPWorkerTotalBytes)
		}
	}
	manifest, err := newBaseBFPManifest(bundle, capabilities, true, opts)
	if err != nil {
		return nil, err
	}
	manifest.Runtime = BFPRuntimeWorker
	manifest.ABIVersion = BFPABIVersion
	return encodeBFPArchive(bundle, manifest, workers)
}

func isBFPWorkerEntry(name string) bool {
	return bfpWorkerEntryRe.MatchString(name)
}

func newBaseBFPManifest(bundle Bundle, capabilities []string, isExecutable bool, opts BFPBuildOptions) (BFPManifest, error) {
	if err := sdk.ValidateBundle(bundle); err != nil {
		return BFPManifest{}, fmt.Errorf("%w: %v", ErrInvalidBFP, err)
	}
	normalizedCaps, err := normalizeBFPCapabilities(capabilities, isExecutable)
	if err != nil {
		return BFPManifest{}, err
	}
	normalizedOutbound, err := normalizeBFPOutbound(opts.Outbound)
	if err != nil {
		return BFPManifest{}, err
	}
	normalizedEvents, err := normalizeBFPEventSubscriptions(opts.EventSubscriptions)
	if err != nil {
		return BFPManifest{}, err
	}
	manifest := BFPManifest{
		FormatVersion:      BFPFormatVersion,
		PluginID:           string(bundle.ID),
		Version:            bundle.Version,
		SDKFloor:           bundle.SDKFloor,
		SDKCeiling:         bundle.SDKCeiling,
		Runtime:            BFPRuntimeDeclarative,
		ScorerThreshold:    opts.ScorerThreshold,
		ViewerSurfaces:     slices.Clone(opts.ViewerSurfaces),
		Outbound:           normalizedOutbound,
		ExtensionPoints:    slices.Clone(opts.ExtensionPoints),
		Extends:            slices.Clone(opts.Extends),
		Permissions:        slices.Clone(opts.Permissions),
		Schedules:          slices.Clone(opts.Schedules),
		EventSubscriptions: normalizedEvents,
		Skins:              cloneBFPSkins(opts.Skins),
	}
	if isExecutable {
		manifest.Capabilities = normalizedCaps
	}
	return manifest, nil
}

func encodeBFPArchive(bundle Bundle, manifest BFPManifest, extraEntries map[string][]byte) ([]byte, error) {
	if err := manifest.Validate(); err != nil {
		return nil, err
	}
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	manifestJSON = append(manifestJSON, '\n')
	if len(manifestJSON) > MaxBFPManifestBytes {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrOversizedBFP, BFPManifestPath, MaxBFPManifestBytes)
	}
	bundleJSON, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return nil, err
	}
	bundleJSON = append(bundleJSON, '\n')
	if len(bundleJSON) > MaxBFPBundleBytes {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrOversizedBFP, BFPBundlePath, MaxBFPBundleBytes)
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if err := writeDeterministicZIPEntry(zw, BFPManifestPath, manifestJSON); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := writeDeterministicZIPEntry(zw, BFPBundlePath, bundleJSON); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if len(extraEntries) > 0 {
		paths := make([]string, 0, len(extraEntries))
		for p := range extraEntries {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		for _, p := range paths {
			if err := writeDeterministicZIPEntry(zw, p, extraEntries[p]); err != nil {
				_ = zw.Close()
				return nil, err
			}
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	if buf.Len() > MaxBFPArchiveBytes {
		return nil, fmt.Errorf("%w: archive size %d exceeds %d bytes", ErrOversizedBFP, buf.Len(), MaxBFPArchiveBytes)
	}
	return buf.Bytes(), nil
}

// ParseBFP validates and decodes a .bfp archive using strict entry allowlists,
// bounded decompression, bundle validation, and constant-time digest checks.
func ParseBFP(raw []byte) (BFPPackage, error) {
	if !IsBFP(raw) {
		return BFPPackage{}, fmt.Errorf("%w: missing ZIP header", ErrInvalidBFP)
	}
	if len(raw) > MaxBFPArchiveBytes {
		return BFPPackage{}, fmt.Errorf("%w: archive size %d exceeds %d bytes", ErrOversizedBFP, len(raw), MaxBFPArchiveBytes)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return BFPPackage{}, fmt.Errorf("%w: %v", ErrInvalidBFP, err)
	}

	seen := make(map[string]struct{}, len(zr.File))
	var manifestBytes, bundleBytes, wasmBytes []byte
	var workerBytes map[string][]byte
	var workerCount int
	var workerTotalBytes int64
	for _, f := range zr.File {
		if err := validateBFPArchiveEntry(f); err != nil {
			return BFPPackage{}, err
		}
		if _, dup := seen[f.Name]; dup {
			return BFPPackage{}, fmt.Errorf("%w: duplicate entry %q", ErrInvalidBFP, f.Name)
		}
		seen[f.Name] = struct{}{}
		switch {
		case f.Name == BFPManifestPath:
			manifestBytes, err = readBoundedZIPEntry(f, MaxBFPManifestBytes)
		case f.Name == BFPBundlePath:
			bundleBytes, err = readBoundedZIPEntry(f, MaxBFPBundleBytes)
		case f.Name == BFPWasmPath:
			wasmBytes, err = readBoundedZIPEntry(f, MaxBFPWasmBytes)
		case isBFPWorkerEntry(f.Name):
			workerCount++
			if workerCount > MaxBFPWorkerEntries {
				return BFPPackage{}, fmt.Errorf("%w: worker entries exceed max %d", ErrOversizedBFP, MaxBFPWorkerEntries)
			}
			remaining := MaxBFPWorkerTotalBytes - workerTotalBytes
			limit := int64(MaxBFPWorkerBytes)
			if remaining < limit {
				limit = remaining
			}
			var data []byte
			data, err = readBoundedZIPEntry(f, limit)
			if err == nil {
				workerTotalBytes += int64(len(data))
				if workerBytes == nil {
					workerBytes = make(map[string][]byte)
				}
				workerBytes[f.Name] = data
			}
		default:
			return BFPPackage{}, fmt.Errorf("%w: unexpected archive entry %q", ErrInvalidBFP, f.Name)
		}
		if err != nil {
			return BFPPackage{}, err
		}
	}
	if len(manifestBytes) == 0 {
		return BFPPackage{}, fmt.Errorf("%w: missing %s", ErrInvalidBFP, BFPManifestPath)
	}
	if len(bundleBytes) == 0 {
		return BFPPackage{}, fmt.Errorf("%w: missing %s", ErrInvalidBFP, BFPBundlePath)
	}

	var manifest BFPManifest
	if err := decodeStrictJSON(manifestBytes, &manifest); err != nil {
		return BFPPackage{}, fmt.Errorf("%w: decode %s: %v", ErrInvalidBFP, BFPManifestPath, err)
	}
	var bundle Bundle
	if err := decodeStrictJSON(bundleBytes, &bundle); err != nil {
		return BFPPackage{}, fmt.Errorf("%w: decode %s: %v", ErrInvalidBFP, BFPBundlePath, err)
	}
	if err := sdk.ValidateBundle(bundle); err != nil {
		return BFPPackage{}, fmt.Errorf("%w: validate %s: %v", ErrInvalidBFP, BFPBundlePath, err)
	}
	if err := manifest.Validate(); err != nil {
		return BFPPackage{}, err
	}
	if manifest.PluginID != string(bundle.ID) || manifest.Version != bundle.Version ||
		manifest.SDKFloor != bundle.SDKFloor || manifest.SDKCeiling != bundle.SDKCeiling {
		return BFPPackage{}, fmt.Errorf("%w: manifest and bundle metadata differ", ErrInvalidBFP)
	}

	switch manifest.Runtime {
	case BFPRuntimeDeclarative:
		if len(wasmBytes) > 0 {
			return BFPPackage{}, fmt.Errorf("%w: declarative package cannot include %s", ErrInvalidBFP, BFPWasmPath)
		}
		if len(workerBytes) > 0 {
			return BFPPackage{}, fmt.Errorf("%w: declarative package cannot include worker entries", ErrInvalidBFP)
		}
	case BFPRuntimeWasmWASIV1:
		if manifest.ABIVersion != BFPABIVersion {
			return BFPPackage{}, fmt.Errorf("%w: unsupported WASM ABI version %d", ErrInvalidBFP, manifest.ABIVersion)
		}
		if manifest.WasmEntry != BFPWasmPath {
			return BFPPackage{}, fmt.Errorf("%w: wasmEntry must be %q", ErrInvalidBFP, BFPWasmPath)
		}
		if len(wasmBytes) == 0 {
			return BFPPackage{}, fmt.Errorf("%w: missing %s", ErrInvalidBFP, BFPWasmPath)
		}
		if len(workerBytes) > 0 {
			return BFPPackage{}, fmt.Errorf("%w: WASM package cannot include worker entries", ErrInvalidBFP)
		}
		if len(wasmBytes) < len(bfpWasmMagic) || !bytes.Equal(wasmBytes[:len(bfpWasmMagic)], bfpWasmMagic) {
			return BFPPackage{}, fmt.Errorf("%w: %s lacks WASM magic header", ErrInvalidBFP, BFPWasmPath)
		}
		if _, err := normalizeBFPCapabilities(manifest.Capabilities, true); err != nil {
			return BFPPackage{}, err
		}
		actualSum := sha256.Sum256(wasmBytes)
		actualHex := hex.EncodeToString(actualSum[:])
		declaredHex := strings.ToLower(strings.TrimSpace(manifest.WasmSHA256))
		if len(declaredHex) != len(actualHex) || subtle.ConstantTimeCompare([]byte(actualHex), []byte(declaredHex)) != 1 {
			return BFPPackage{}, fmt.Errorf("%w: %s digest mismatch", ErrTamperedBFP, BFPWasmPath)
		}
	case BFPRuntimeWorker:
		if manifest.ABIVersion != BFPABIVersion {
			return BFPPackage{}, fmt.Errorf("%w: unsupported worker ABI version %d", ErrInvalidBFP, manifest.ABIVersion)
		}
		if len(wasmBytes) > 0 {
			return BFPPackage{}, fmt.Errorf("%w: worker package cannot include %s", ErrInvalidBFP, BFPWasmPath)
		}
		if len(workerBytes) == 0 {
			return BFPPackage{}, fmt.Errorf("%w: worker package missing workers/<goos>-<goarch>/worker entry", ErrInvalidBFP)
		}
		for path, data := range workerBytes {
			if len(data) == 0 {
				return BFPPackage{}, fmt.Errorf("%w: worker entry %s is empty", ErrInvalidBFP, path)
			}
		}
		if _, err := normalizeBFPCapabilities(manifest.Capabilities, true); err != nil {
			return BFPPackage{}, err
		}
	default:
		return BFPPackage{}, fmt.Errorf("%w: unknown runtime %q", ErrInvalidBFP, manifest.Runtime)
	}

	if len(manifest.Outbound) > 0 {
		manifest.Outbound, err = normalizeBFPOutbound(manifest.Outbound)
		if err != nil {
			return BFPPackage{}, err
		}
	}
	if len(manifest.EventSubscriptions) > 0 {
		manifest.EventSubscriptions, err = normalizeBFPEventSubscriptions(manifest.EventSubscriptions)
		if err != nil {
			return BFPPackage{}, err
		}
	}

	return BFPPackage{
		Manifest:    manifest,
		Bundle:      bundle,
		WasmBytes:   wasmBytes,
		WorkerBytes: workerBytes,
		RawBytes:    append([]byte(nil), raw...),
	}, nil
}

func validateBFPSchedules(pluginID string, schedules []BFPManifestSchedule) error {
	if len(schedules) > MaxBFPSchedules {
		return fmt.Errorf("plugin %s: schedules count %d exceeds %d", pluginID, len(schedules), MaxBFPSchedules)
	}
	seen := make(map[string]bool, len(schedules))
	for _, s := range schedules {
		if !slugPattern.MatchString(s.ID) {
			return fmt.Errorf("plugin %s: schedule ID %q must be a lowercase slug", pluginID, s.ID)
		}
		if seen[s.ID] {
			return fmt.Errorf("plugin %s: duplicate schedule ID %q", pluginID, s.ID)
		}
		seen[s.ID] = true
		name := strings.TrimSpace(s.DisplayName)
		if name == "" || len([]rune(name)) > 120 || viewerSurfaceTagPattern.MatchString(name) {
			return fmt.Errorf("plugin %s: schedule %q requires a plain displayName (1-120 chars)", pluginID, s.ID)
		}
		switch s.TriggerKind {
		case "every":
			if s.Interval <= 0 || s.Interval > MaxBFPInterval {
				return fmt.Errorf("plugin %s: schedule %q every interval %d must be 1..%d", pluginID, s.ID, s.Interval, MaxBFPInterval)
			}
			if s.Unit != "minutes" && s.Unit != "hours" {
				return fmt.Errorf("plugin %s: schedule %q every unit %q must be minutes or hours", pluginID, s.ID, s.Unit)
			}
		case "daily":
			if s.Hour < 0 || s.Hour > 23 {
				return fmt.Errorf("plugin %s: schedule %q daily hour %d must be 0..23", pluginID, s.ID, s.Hour)
			}
			if s.Minute < 0 || s.Minute > 59 {
				return fmt.Errorf("plugin %s: schedule %q daily minute %d must be 0..59", pluginID, s.ID, s.Minute)
			}
		case "weekly":
			if s.Weekday < 0 || s.Weekday > 6 {
				return fmt.Errorf("plugin %s: schedule %q weekly weekday %d must be 0..6", pluginID, s.ID, s.Weekday)
			}
			if s.Hour < 0 || s.Hour > 23 {
				return fmt.Errorf("plugin %s: schedule %q weekly hour %d must be 0..23", pluginID, s.ID, s.Hour)
			}
			if s.Minute < 0 || s.Minute > 59 {
				return fmt.Errorf("plugin %s: schedule %q weekly minute %d must be 0..59", pluginID, s.ID, s.Minute)
			}
		default:
			return fmt.Errorf("plugin %s: schedule %q triggerKind %q must be every, daily, or weekly", pluginID, s.ID, s.TriggerKind)
		}
	}
	return nil
}

func normalizeBFPEventSubscriptions(events []string) ([]string, error) {
	if len(events) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(events))
	out := make([]string, 0, len(events))
	for _, rawEvent := range events {
		ev := strings.TrimSpace(rawEvent)
		if !slices.Contains(allowedBFPEvents, ev) {
			return nil, fmt.Errorf("%w: unsupported event subscription %q", ErrInvalidBFP, rawEvent)
		}
		if _, dup := seen[ev]; dup {
			continue
		}
		seen[ev] = struct{}{}
		out = append(out, ev)
	}
	sort.Strings(out)
	return out, nil
}

func validateBFPSkins(pluginID string, skinSpecs []BFPManifestSkin) error {
	if len(skinSpecs) == 0 {
		return nil
	}
	if len(skinSpecs) > MaxBFPSkins {
		return fmt.Errorf("plugin %s: skins count %d exceeds %d", pluginID, len(skinSpecs), MaxBFPSkins)
	}
	seen := make(map[string]bool, len(skinSpecs))
	for _, sk := range skinSpecs {
		if !slugPattern.MatchString(sk.ID) {
			return fmt.Errorf("plugin %s: skin ID %q must be a lowercase slug", pluginID, sk.ID)
		}
		if seen[sk.ID] {
			return fmt.Errorf("plugin %s: duplicate skin ID %q", pluginID, sk.ID)
		}
		seen[sk.ID] = true
		name := strings.TrimSpace(sk.Name)
		if name == "" || len([]rune(name)) > 120 || viewerSurfaceTagPattern.MatchString(name) {
			return fmt.Errorf("plugin %s: skin %q requires a plain name (1-120 chars)", pluginID, sk.ID)
		}
		if sk.Mode != "dark" && sk.Mode != "light" {
			return fmt.Errorf("plugin %s: skin %q mode %q must be dark or light", pluginID, sk.ID, sk.Mode)
		}
		if len(sk.Tokens) == 0 || len(sk.Tokens) > MaxBFPSkinTokens {
			return fmt.Errorf("plugin %s: skin %q tokens count %d must be 1..%d", pluginID, sk.ID, len(sk.Tokens), MaxBFPSkinTokens)
		}
		for k, v := range sk.Tokens {
			if !bfpSkinTokenRe.MatchString(k) {
				return fmt.Errorf("plugin %s: skin %q invalid token name %q", pluginID, sk.ID, k)
			}
			val := strings.TrimSpace(v)
			if !bfpHexColorRe.MatchString(val) {
				return fmt.Errorf("plugin %s: skin %q token %q color %q must be #rrggbb or #rrggbbaa", pluginID, sk.ID, k, v)
			}
			if _, err := skins.Luminance(val); err != nil {
				return fmt.Errorf("plugin %s: skin %q token %q: %v", pluginID, sk.ID, k, err)
			}
		}
		for _, required := range []string{"bgRoot", "bgSurface", "text", "accent"} {
			if strings.TrimSpace(sk.Tokens[required]) == "" {
				return fmt.Errorf("plugin %s: skin %q missing required color token %q", pluginID, sk.ID, required)
			}
		}
		okTextRoot, err := skins.MeetsContrast(sk.Tokens["text"], sk.Tokens["bgRoot"], skins.WCAGAANormal)
		if err != nil {
			return fmt.Errorf("plugin %s: skin %q text/bgRoot contrast: %v", pluginID, sk.ID, err)
		}
		if !okTextRoot {
			ratio, _ := skins.ContrastRatio(sk.Tokens["text"], sk.Tokens["bgRoot"])
			return fmt.Errorf("plugin %s: skin %q text on bgRoot contrast %.2f is below WCAG AA %.1f", pluginID, sk.ID, ratio, skins.WCAGAANormal)
		}
		okTextSurface, err := skins.MeetsContrast(sk.Tokens["text"], sk.Tokens["bgSurface"], skins.WCAGAANormal)
		if err != nil {
			return fmt.Errorf("plugin %s: skin %q text/bgSurface contrast: %v", pluginID, sk.ID, err)
		}
		if !okTextSurface {
			ratio, _ := skins.ContrastRatio(sk.Tokens["text"], sk.Tokens["bgSurface"])
			return fmt.Errorf("plugin %s: skin %q text on bgSurface contrast %.2f is below WCAG AA %.1f", pluginID, sk.ID, ratio, skins.WCAGAANormal)
		}
		okAccentRoot, err := skins.MeetsContrast(sk.Tokens["accent"], sk.Tokens["bgRoot"], skins.WCAGAALarge)
		if err != nil {
			return fmt.Errorf("plugin %s: skin %q accent/bgRoot contrast: %v", pluginID, sk.ID, err)
		}
		if !okAccentRoot {
			ratio, _ := skins.ContrastRatio(sk.Tokens["accent"], sk.Tokens["bgRoot"])
			return fmt.Errorf("plugin %s: skin %q accent on bgRoot contrast %.2f is below WCAG AA %.1f", pluginID, sk.ID, ratio, skins.WCAGAALarge)
		}
	}
	return nil
}

func cloneBFPSkins(in []BFPManifestSkin) []BFPManifestSkin {
	if len(in) == 0 {
		return nil
	}
	out := make([]BFPManifestSkin, len(in))
	for i, sk := range in {
		var tok map[string]string
		if len(sk.Tokens) > 0 {
			tok = make(map[string]string, len(sk.Tokens))
			for k, v := range sk.Tokens {
				tok[k] = v
			}
		}
		out[i] = BFPManifestSkin{
			ID:     sk.ID,
			Name:   sk.Name,
			Mode:   sk.Mode,
			Tokens: tok,
		}
	}
	return out
}

func normalizeBFPOutbound(origins []string) ([]string, error) {
	if len(origins) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(origins))
	out := make([]string, 0, len(origins))
	for _, rawOrigin := range origins {
		origin, err := NormalizeOutboundOrigin(rawOrigin)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid outbound origin %q: %v", ErrInvalidBFP, rawOrigin, err)
		}
		if _, dup := seen[origin]; dup {
			continue
		}
		seen[origin] = struct{}{}
		out = append(out, origin)
	}
	sort.Strings(out)
	return out, nil
}

func normalizeBFPCapabilities(capabilities []string, allowWasm bool) ([]string, error) {
	if !allowWasm && len(capabilities) > 0 {
		return nil, fmt.Errorf("%w: capabilities require %s", ErrInvalidBFP, BFPWasmPath)
	}
	if len(capabilities) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(capabilities))
	out := make([]string, 0, len(capabilities))
	for _, capName := range capabilities {
		trimmed := strings.TrimSpace(capName)
		if !slices.Contains(allowedBFPCaps, trimmed) {
			return nil, fmt.Errorf("%w: %q", ErrInvalidBFPCap, capName)
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out, nil
}

func validateBFPArchiveEntry(f *zip.File) error {
	name := f.Name
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") || strings.Contains(name, "..") {
		return fmt.Errorf("%w: unsafe entry path %q", ErrInvalidBFP, name)
	}
	if f.FileInfo().IsDir() || f.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: non-regular entry %q", ErrInvalidBFP, name)
	}
	return nil
}

func readBoundedZIPEntry(f *zip.File, limit int64) ([]byte, error) {
	if limit < 0 || f.UncompressedSize64 > uint64(limit) { // #nosec G115 -- limit >= 0 checked above
		return nil, fmt.Errorf("%w: %s uncompressed header size exceeds %d bytes", ErrOversizedBFP, f.Name, limit)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("%w: open %s: %v", ErrInvalidBFP, f.Name, err)
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %v", ErrInvalidBFP, f.Name, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrOversizedBFP, f.Name, limit)
	}
	return data, nil
}

func writeDeterministicZIPEntry(zw *zip.Writer, name string, data []byte) error {
	hdr := &zip.FileHeader{
		Name:   name,
		Method: zip.Deflate,
	}
	hdr.Modified = bfpEpoch
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

func decodeStrictJSON(raw []byte, dst any) error {
	if err := RejectDuplicateJSONKeys(raw); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("trailing JSON data")
	}
	return nil
}
