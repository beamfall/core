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
	"slices"
	"sort"
	"strings"
	"time"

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

	// MaxBFPArchiveBytes caps the outer ZIP size accepted for install/sideload.
	MaxBFPArchiveBytes  = 32 << 20
	MaxBFPManifestBytes = 64 << 10
	MaxBFPBundleBytes   = 4 << 20
	MaxBFPWasmBytes     = 24 << 20
)

var (
	bfpZIPMagic      = []byte{'P', 'K', 0x03, 0x04}
	bfpWasmMagic     = []byte{0x00, 'a', 's', 'm'}
	bfpEpoch         = time.Unix(0, 0).UTC()
	allowedBFPCaps   = []string{"parser", "scorer", "action", "webhook"}
	ErrInvalidBFP    = errors.New("invalid plugin package (.bfp)")
	ErrTamperedBFP   = errors.New("plugin package checksum verification failed")
	ErrOversizedBFP  = errors.New("plugin package exceeds size limit")
	ErrInvalidBFPCap = errors.New("plugin package declares unsupported capability")
)

// BFPManifest is the canonical manifest.json header carried inside a .bfp archive.
type BFPManifest struct {
	FormatVersion   int      `json:"formatVersion"`
	PluginID        string   `json:"pluginID"`
	Version         string   `json:"version"`
	SDKFloor        string   `json:"sdkFloor,omitempty"`
	SDKCeiling      string   `json:"sdkCeiling,omitempty"`
	Runtime         string   `json:"runtime"`
	WasmEntry       string   `json:"wasmEntry,omitempty"`
	WasmSHA256      string   `json:"wasmSHA256,omitempty"`
	Capabilities    []string `json:"capabilities,omitempty"`
	ABIVersion      int      `json:"abiVersion,omitempty"`
	ScorerThreshold float64  `json:"scorer_threshold,omitempty"`
}

// Validate checks static BFPManifest invariants including runtime fields and
// ScorerThreshold bounds (0 when unset, or (0, 1] finite).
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
	switch m.Runtime {
	case BFPRuntimeDeclarative:
		if m.WasmEntry != "" || m.WasmSHA256 != "" || len(m.Capabilities) > 0 || m.ABIVersion != 0 || m.ScorerThreshold != 0 {
			return fmt.Errorf("%w: declarative package cannot declare WASM fields", ErrInvalidBFP)
		}
	case BFPRuntimeWasmWASIV1:
		if m.ABIVersion != BFPABIVersion {
			return fmt.Errorf("%w: unsupported WASM ABI version %d", ErrInvalidBFP, m.ABIVersion)
		}
		if m.WasmEntry != BFPWasmPath {
			return fmt.Errorf("%w: wasmEntry must be %q", ErrInvalidBFP, BFPWasmPath)
		}
		if _, err := normalizeBFPCapabilities(m.Capabilities, true); err != nil {
			return err
		}
	default:
		return fmt.Errorf("%w: unknown runtime %q", ErrInvalidBFP, m.Runtime)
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
// payload decoded from a .bfp ZIP archive.
type BFPPackage struct {
	Manifest  BFPManifest
	Bundle    Bundle
	WasmBytes []byte
	RawBytes  []byte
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

// BuildBFP packages a validated Bundle and optional compiled WASI module into
// a deterministic .bfp ZIP archive.
func BuildBFP(bundle Bundle, wasmBytes []byte, capabilities []string) ([]byte, error) {
	if err := sdk.ValidateBundle(bundle); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidBFP, err)
	}
	normalizedCaps, err := normalizeBFPCapabilities(capabilities, len(wasmBytes) > 0)
	if err != nil {
		return nil, err
	}
	manifest := BFPManifest{
		FormatVersion: BFPFormatVersion,
		PluginID:      string(bundle.ID),
		Version:       bundle.Version,
		SDKFloor:      bundle.SDKFloor,
		SDKCeiling:    bundle.SDKCeiling,
		Runtime:       BFPRuntimeDeclarative,
	}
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
		manifest.Capabilities = normalizedCaps
		manifest.ABIVersion = BFPABIVersion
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
	if len(wasmBytes) > 0 {
		if err := writeDeterministicZIPEntry(zw, BFPWasmPath, wasmBytes); err != nil {
			_ = zw.Close()
			return nil, err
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
	for _, f := range zr.File {
		if err := validateBFPArchiveEntry(f); err != nil {
			return BFPPackage{}, err
		}
		if _, dup := seen[f.Name]; dup {
			return BFPPackage{}, fmt.Errorf("%w: duplicate entry %q", ErrInvalidBFP, f.Name)
		}
		seen[f.Name] = struct{}{}
		switch f.Name {
		case BFPManifestPath:
			manifestBytes, err = readBoundedZIPEntry(f, MaxBFPManifestBytes)
		case BFPBundlePath:
			bundleBytes, err = readBoundedZIPEntry(f, MaxBFPBundleBytes)
		case BFPWasmPath:
			wasmBytes, err = readBoundedZIPEntry(f, MaxBFPWasmBytes)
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
	default:
		return BFPPackage{}, fmt.Errorf("%w: unknown runtime %q", ErrInvalidBFP, manifest.Runtime)
	}

	return BFPPackage{
		Manifest:  manifest,
		Bundle:    bundle,
		WasmBytes: wasmBytes,
		RawBytes:  append([]byte(nil), raw...),
	}, nil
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
	if f.UncompressedSize64 > uint64(limit) {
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
