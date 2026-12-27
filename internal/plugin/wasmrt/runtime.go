package wasmrt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/pluginsurface"
	sdk "github.com/beamfall/plugin-sdk"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"
)

const (
	defaultTimeout            = 15 * time.Second
	defaultMaxMemoryPages     = 1024 // 64 MiB
	defaultMaxInputBytes      = 1 << 20
	defaultMaxOutputBytes     = 1 << 20
	defaultMaxConcurrentCalls = 8
	maxStderrBytes            = 16 << 10
)

var (
	ErrModuleNotLoaded     = errors.New("WASM plugin module is not loaded")
	ErrCapabilityDenied    = errors.New("WASM plugin lacks declared capability")
	ErrOutputLimitExceeded = errors.New("WASM plugin stdout exceeded byte limit")
	ErrInputLimitExceeded  = errors.New("WASM plugin stdin exceeded byte limit")
	ErrExecutionTimeout    = errors.New("WASM plugin execution timed out")
)

type profileIDContextKey struct{}
type libraryIDContextKey struct{}

// WithProfileID attaches profileID to ctx so ConfigLookup and catalog hostcalls
// can resolve profile-scoped overrides and Reveal filters for WASM invocations.
func WithProfileID(ctx context.Context, profileID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, profileIDContextKey{}, profileID)
}

// ProfileIDFromContext returns the profile ID attached via WithProfileID, or "".
func ProfileIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(profileIDContextKey{}).(string)
	return id
}

// WithLibraryID attaches libraryID to ctx so callers without an explicit library
// parameter can propagate library-scoped config resolution into WASM invocations.
func WithLibraryID(ctx context.Context, libraryID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, libraryIDContextKey{}, libraryID)
}

// LibraryIDFromContext returns the library ID attached via WithLibraryID, or "".
func LibraryIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(libraryIDContextKey{}).(string)
	return id
}

// ConfigLookup resolves current non-secret effective config for one WASM addon
// (default < server < library < profile) so console saves propagate without restarting.
type ConfigLookup func(ctx context.Context, pluginID sdk.ID, libraryID string) (map[string]string, error)

// HostOptions configures resource bounds, capability-mediated host seams, and config lookup.
type HostOptions struct {
	Timeout            time.Duration
	MaxMemoryPages     uint32
	MaxOutputBytes     int
	MaxInputBytes      int
	MaxConcurrentCalls int
	ConfigLookup       ConfigLookup
	OutboundHTTP       WASMOutboundProxy
	Secrets            WASMSecretStore
	State              WASMStateStore
	ExternalIDLookup   WASMExternalIDLookup
	Catalog            WASMCatalogBridge
	Playback           WASMPlaybackBridge
	Extensions         WASMExtensionBroker
	Logger             *slog.Logger
}

type loadedModule struct {
	compiled     wazero.CompiledModule
	manifest     plugin.BFPManifest
	caps         map[string]bool
	wasmHash     [32]byte
	manifestHash [32]byte
}

// Host compiles and executes WASI addon modules in a strict zero-FS,
// zero-env, zero-raw-socket wazero sandbox backed by capability-mediated hostcalls.
type Host struct {
	rt        wazero.Runtime
	opts      HostOptions
	sem       chan struct{}
	telemetry *telemetryStore

	mu         sync.RWMutex
	closed     bool
	modules    map[sdk.ID]loadedModule
	stateUsers map[sdk.ID]chan struct{}
}

// NewHost initializes a sandboxed wazero runtime with memory caps, context
// cancellation, WASI preview 1, and the beamfall_host capability bridge.
func NewHost(ctx context.Context, opts HostOptions) (*Host, error) {
	if opts.Timeout <= 0 {
		opts.Timeout = defaultTimeout
	}
	if opts.MaxMemoryPages == 0 {
		opts.MaxMemoryPages = defaultMaxMemoryPages
	}
	if opts.MaxOutputBytes <= 0 {
		opts.MaxOutputBytes = defaultMaxOutputBytes
	}
	if opts.MaxInputBytes <= 0 {
		opts.MaxInputBytes = defaultMaxInputBytes
	}
	if opts.MaxConcurrentCalls <= 0 {
		opts.MaxConcurrentCalls = defaultMaxConcurrentCalls
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}

	rtCfg := wazero.NewRuntimeConfig().
		WithCloseOnContextDone(true).
		WithMemoryLimitPages(opts.MaxMemoryPages)
	rt := wazero.NewRuntimeWithConfig(ctx, rtCfg)
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, rt); err != nil {
		_ = rt.Close(context.Background())
		return nil, fmt.Errorf("instantiate WASI for addon sandbox: %w", err)
	}
	if err := registerBeamfallHostModule(ctx, rt); err != nil {
		_ = rt.Close(context.Background())
		return nil, fmt.Errorf("instantiate beamfall_host for addon sandbox: %w", err)
	}
	return &Host{
		rt:         rt,
		opts:       opts,
		sem:        make(chan struct{}, opts.MaxConcurrentCalls),
		telemetry:  newTelemetryStore(),
		modules:    map[sdk.ID]loadedModule{},
		stateUsers: make(map[sdk.ID]chan struct{}),
	}, nil
}

func validateModuleSpec(pluginID sdk.ID, manifest plugin.BFPManifest, wasmBytes []byte) (map[string]bool, error) {
	if pluginID == "" {
		return nil, errors.New("plugin ID is required")
	}
	if manifest.PluginID != "" && manifest.PluginID != string(pluginID) {
		return nil, fmt.Errorf("WASM manifest plugin ID %q differs from %q", manifest.PluginID, pluginID)
	}
	if manifest.Runtime != plugin.BFPRuntimeWasmWASIV1 {
		return nil, fmt.Errorf("unsupported WASM runtime %q", manifest.Runtime)
	}
	if manifest.ABIVersion != plugin.BFPABIVersion {
		return nil, fmt.Errorf("unsupported WASM ABI version %d", manifest.ABIVersion)
	}
	if math.IsNaN(manifest.ScorerThreshold) || math.IsInf(manifest.ScorerThreshold, 0) ||
		manifest.ScorerThreshold < 0 || manifest.ScorerThreshold > 1 {
		return nil, fmt.Errorf("WASM manifest scorer_threshold must be in (0, 1] or 0, got %v", manifest.ScorerThreshold)
	}
	if len(wasmBytes) == 0 {
		return nil, errors.New("WASM binary is empty")
	}
	caps := make(map[string]bool, len(manifest.Capabilities))
	for _, capName := range manifest.Capabilities {
		caps[capName] = true
	}
	return caps, nil
}

func manifestDigest(manifest plugin.BFPManifest) [32]byte {
	raw, _ := json.Marshal(manifest)
	return sha256.Sum256(raw)
}

// LoadModule verifies manifest metadata and precompiles wasmBytes for pluginID.
func (h *Host) LoadModule(ctx context.Context, pluginID sdk.ID, manifest plugin.BFPManifest, wasmBytes []byte) error {
	caps, err := validateModuleSpec(pluginID, manifest, wasmBytes)
	if err != nil {
		return err
	}

	h.mu.RLock()
	closed := h.closed
	h.mu.RUnlock()
	if closed {
		return errors.New("WASM runtime host is closed")
	}

	compiled, err := h.rt.CompileModule(ctx, wasmBytes)
	if err != nil {
		return fmt.Errorf("compile WASM module %s: %w", pluginID, err)
	}

	wHash := sha256.Sum256(wasmBytes)
	mHash := manifestDigest(manifest)

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		_ = compiled.Close(context.Background())
		return errors.New("WASM runtime host is closed")
	}
	prev, hadPrev := h.modules[pluginID]
	h.modules[pluginID] = loadedModule{
		compiled:     compiled,
		manifest:     manifest,
		caps:         caps,
		wasmHash:     wHash,
		manifestHash: mHash,
	}
	h.mu.Unlock()

	if hadPrev && prev.compiled != nil {
		_ = prev.compiled.Close(context.Background())
	}
	return nil
}

// SyncModules atomically reconciles the runtime module table to match modules.
// All new or modified modules are validated and compiled BEFORE h.modules is
// mutated; any compilation failure rolls back newly compiled modules cleanly and
// preserves the previous active set.
func (h *Host) SyncModules(ctx context.Context, modules []plugin.ActiveWASMModule) error {
	if h == nil {
		return ErrModuleNotLoaded
	}
	h.mu.RLock()
	if h.closed {
		h.mu.RUnlock()
		return errors.New("WASM runtime host is closed")
	}
	prevSnapshot := make(map[sdk.ID]loadedModule, len(h.modules))
	for id, entry := range h.modules {
		prevSnapshot[id] = entry
	}
	h.mu.RUnlock()

	next := make(map[sdk.ID]loadedModule, len(modules))
	var newlyCompiled []wazero.CompiledModule
	cleanupNew := func() {
		for _, c := range newlyCompiled {
			if c != nil {
				_ = c.Close(context.Background())
			}
		}
	}

	for _, mod := range modules {
		id := mod.Bundle.ID
		if _, dup := next[id]; dup {
			cleanupNew()
			return fmt.Errorf("duplicate WASM module ID %q in sync set", id)
		}
		caps, err := validateModuleSpec(id, mod.Manifest, mod.WasmBytes)
		if err != nil {
			cleanupNew()
			return fmt.Errorf("validate WASM module %s: %w", id, err)
		}
		wHash := sha256.Sum256(mod.WasmBytes)
		mHash := manifestDigest(mod.Manifest)
		if prev, ok := prevSnapshot[id]; ok && prev.compiled != nil && prev.wasmHash == wHash && prev.manifestHash == mHash {
			next[id] = prev
			continue
		}
		compiled, err := h.rt.CompileModule(ctx, mod.WasmBytes)
		if err != nil {
			cleanupNew()
			return fmt.Errorf("compile WASM module %s: %w", id, err)
		}
		newlyCompiled = append(newlyCompiled, compiled)
		next[id] = loadedModule{
			compiled:     compiled,
			manifest:     mod.Manifest,
			caps:         caps,
			wasmHash:     wHash,
			manifestHash: mHash,
		}
	}

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		cleanupNew()
		return errors.New("WASM runtime host is closed")
	}
	old := h.modules
	h.modules = next
	h.mu.Unlock()

	kept := make(map[wazero.CompiledModule]bool, len(next))
	for _, entry := range next {
		if entry.compiled != nil {
			kept[entry.compiled] = true
		}
	}
	for _, entry := range old {
		if entry.compiled != nil && !kept[entry.compiled] {
			_ = entry.compiled.Close(context.Background())
		}
	}
	return nil
}

// UnloadModule removes a compiled WASM module and releases its compiled code.
func (h *Host) UnloadModule(ctx context.Context, pluginID sdk.ID) error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	prev, ok := h.modules[pluginID]
	delete(h.modules, pluginID)
	h.mu.Unlock()
	if ok && prev.compiled != nil {
		return prev.compiled.Close(ctx)
	}
	return nil
}

// HasCapability reports whether pluginID is loaded and declares capability.
func (h *Host) HasCapability(pluginID sdk.ID, capability string) bool {
	if h == nil {
		return false
	}
	h.mu.RLock()
	entry, ok := h.modules[pluginID]
	h.mu.RUnlock()
	return ok && entry.caps[capability]
}

// LoadedIDs returns a sorted list of loaded WASM plugin IDs.
func (h *Host) LoadedIDs() []sdk.ID {
	if h == nil {
		return nil
	}
	h.mu.RLock()
	ids := make([]sdk.ID, 0, len(h.modules))
	for id := range h.modules {
		ids = append(ids, id)
	}
	h.mu.RUnlock()
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// ManifestFor returns the BFPManifest associated with a loaded WASM module.
func (h *Host) ManifestFor(pluginID sdk.ID) (plugin.BFPManifest, bool) {
	if h == nil {
		return plugin.BFPManifest{}, false
	}
	h.mu.RLock()
	entry, ok := h.modules[pluginID]
	h.mu.RUnlock()
	if !ok {
		return plugin.BFPManifest{}, false
	}
	return entry.manifest, true
}

// Close releases all compiled modules and shuts down the underlying runtime.
func (h *Host) Close(ctx context.Context) error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	modules := h.modules
	h.modules = map[sdk.ID]loadedModule{}
	h.mu.Unlock()

	var errs []error
	for _, entry := range modules {
		if entry.compiled != nil {
			if err := entry.compiled.Close(ctx); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if err := h.rt.Close(ctx); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// Invoke runs one capability-gated ABI v1 operation against pluginID in a fresh
// stateless WASI instance with zero FS, env, or raw network access.
func (h *Host) Invoke(
	ctx context.Context,
	pluginID sdk.ID,
	operation string,
	libraryID string,
	payload any,
	out any,
) error {
	return h.invokeWithOutputLimit(ctx, pluginID, operation, libraryID, payload, out, 0)
}

// admit coordinates fresh guest instances sharing a plugin's state. Any
// operation can use the state hostcalls, including a query or an event.
// Acquire a global slot before reserving the plugin: an admitted parent
// may need to invoke that same child using its own slot.
func (h *Host) admit(ctx context.Context, id sdk.ID, stateful, nested bool) (func(), error) {
	releaseSlot := func() {
		if !nested {
			<-h.sem
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !nested {
			select {
			case h.sem <- struct{}{}:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if !stateful {
			return releaseSlot, nil
		}
		h.mu.Lock()
		busy := h.stateUsers[id]
		if busy == nil {
			done := make(chan struct{})
			h.stateUsers[id] = done
			h.mu.Unlock()
			return func() {
				h.mu.Lock()
				delete(h.stateUsers, id)
				close(done)
				h.mu.Unlock()
				releaseSlot()
			}, nil
		}
		h.mu.Unlock()
		// A busy plugin must not starve other plugins of execution slots.
		releaseSlot()
		select {
		case <-busy:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (h *Host) invokeWithOutputLimit(
	ctx context.Context,
	pluginID sdk.ID,
	operation string,
	libraryID string,
	payload any,
	out any,
	maxOutputBytes int,
) (invokeErr error) {
	return h.invokeWithLimits(ctx, pluginID, operation, libraryID, payload, out, 0, maxOutputBytes)
}

func (h *Host) invokeWithLimits(
	ctx context.Context,
	pluginID sdk.ID,
	operation string,
	libraryID string,
	payload any,
	out any,
	maxInputBytes int,
	maxOutputBytes int,
) (invokeErr error) {
	if h == nil {
		return ErrModuleNotLoaded
	}
	requiredCap, err := CapabilityForOperation(operation)
	if err != nil {
		return err
	}

	h.mu.RLock()
	closed := h.closed
	entry, ok := h.modules[pluginID]
	h.mu.RUnlock()
	if closed {
		return errors.New("WASM runtime host is closed")
	}
	if !ok || entry.compiled == nil {
		return fmt.Errorf("%w: %s", ErrModuleNotLoaded, pluginID)
	}

	start := time.Now()
	defer func() {
		h.telemetry.recordInvocation(pluginID, time.Since(start), invokeErr)
	}()

	if !entry.caps[requiredCap] {
		return fmt.Errorf("%w: %s requires %q for %s", ErrCapabilityDenied, pluginID, requiredCap, operation)
	}

	if libraryID == "" {
		libraryID = LibraryIDFromContext(ctx)
	}

	callCtx, cancel := context.WithTimeout(ctx, h.opts.Timeout)
	defer cancel()

	extDepth := extensionDepthFromContext(ctx)
	release, err := h.admit(callCtx, pluginID, entry.caps["state"], extDepth > 0)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("%w: %s %s after %s", ErrExecutionTimeout, pluginID, operation, h.opts.Timeout)
		}
		return err
	}
	defer release()

	var configVals map[string]string
	if h.opts.ConfigLookup != nil {
		configVals, err = h.opts.ConfigLookup(callCtx, pluginID, libraryID)
		if err != nil {
			return fmt.Errorf("resolve config for WASM addon %s: %w", pluginID, err)
		}
	}

	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode WASM payload: %w", err)
	}
	reqBytes, err := json.Marshal(ABIRequest{
		ABIVersion: ABIVersion,
		Operation:  operation,
		Config:     configVals,
		Payload:    payloadJSON,
	})
	if err != nil {
		return fmt.Errorf("encode WASM request: %w", err)
	}
	inLimit := h.opts.MaxInputBytes
	if maxInputBytes > inLimit {
		inLimit = maxInputBytes
	}
	if len(reqBytes) > inLimit {
		return fmt.Errorf("%w: %d bytes", ErrInputLimitExceeded, len(reqBytes))
	}

	inv := &invocationContext{
		host:           h,
		pluginID:       pluginID,
		profileID:      ProfileIDFromContext(ctx),
		caps:           entry.caps,
		manifest:       entry.manifest,
		extensionDepth: extDepth,
	}
	callCtx = withInvocationContext(callCtx, inv)

	outLimit := h.opts.MaxOutputBytes
	if maxOutputBytes > outLimit {
		outLimit = maxOutputBytes
	}
	stdout := &boundedBuffer{max: outLimit}
	stderr := &boundedBuffer{max: maxStderrBytes}
	// WithName("") instantiates anonymously so concurrent calls never collide,
	// and omits FS, environment variables, listeners, or sockets entirely.
	modCfg := wazero.NewModuleConfig().
		WithName("").
		WithArgs(plugin.BFPWasmPath).
		WithStdin(bytes.NewReader(reqBytes)).
		WithStdout(stdout).
		WithStderr(stderr)

	mod, instErr := h.rt.InstantiateModule(callCtx, entry.compiled, modCfg)
	if mod != nil {
		_ = mod.Close(context.Background())
	}

	if stdout.overflow {
		return fmt.Errorf("%w: %s output > %d bytes", ErrOutputLimitExceeded, pluginID, outLimit)
	}
	if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("%w: %s %s after %s", ErrExecutionTimeout, pluginID, operation, h.opts.Timeout)
	}
	if callCtx.Err() != nil {
		return callCtx.Err()
	}

	var exitErr *sys.ExitError
	if errors.As(instErr, &exitErr) && exitErr.ExitCode() == 0 {
		instErr = nil
	}
	if instErr != nil {
		errText := stringsTrimSpaceBounded(stderr.buf.String())
		if errText != "" {
			return fmt.Errorf("WASM plugin %s (%s) failed: %w (%s)", pluginID, operation, instErr, errText)
		}
		return fmt.Errorf("WASM plugin %s (%s) failed: %w", pluginID, operation, instErr)
	}

	var resp ABIResponse
	if err := json.Unmarshal(stdout.buf.Bytes(), &resp); err != nil {
		return fmt.Errorf("decode WASM plugin %s (%s) response: %w", pluginID, operation, err)
	}
	if !resp.OK {
		msg := resp.Error
		if msg == "" {
			msg = "plugin returned ok=false"
		}
		return fmt.Errorf("WASM plugin %s (%s): %s", pluginID, operation, msg)
	}
	if out != nil && len(resp.Data) > 0 {
		if err := json.Unmarshal(resp.Data, out); err != nil {
			return fmt.Errorf("decode WASM plugin %s (%s) data: %w", pluginID, operation, err)
		}
	}
	return nil
}

// ParseFilename invokes the WASM parser operation.
func (h *Host) ParseFilename(ctx context.Context, pluginID sdk.ID, libraryID, path string, probe sdk.ParseProbe) (sdk.ParsedMedia, bool, error) {
	var resp ParseFilenameResponse
	if err := h.Invoke(ctx, pluginID, OpParseFilename, libraryID, ParseFilenameRequest{
		Path:  path,
		Probe: probe,
	}, &resp); err != nil {
		return sdk.ParsedMedia{}, false, err
	}
	return resp.Parsed, resp.Matched, nil
}

// ParseFilenameBatch invokes the WASM batch parser operation.
func (h *Host) ParseFilenameBatch(ctx context.Context, pluginID sdk.ID, libraryID string, items []ParseFilenameRequest) ([]ParseFilenameResponse, error) {
	if len(items) == 0 {
		if !h.HasCapability(pluginID, "parser") {
			if _, ok := h.ManifestFor(pluginID); !ok {
				return nil, fmt.Errorf("%w: %s", ErrModuleNotLoaded, pluginID)
			}
			return nil, fmt.Errorf("%w: %s requires %q for %s", ErrCapabilityDenied, pluginID, "parser", OpParseFilenameBatch)
		}
		return []ParseFilenameResponse{}, nil
	}
	var resp ParseFilenameBatchResponse
	if err := h.Invoke(ctx, pluginID, OpParseFilenameBatch, libraryID, ParseFilenameBatchRequest{Items: items}, &resp); err != nil {
		return nil, err
	}
	if len(resp.Results) != len(items) {
		return nil, fmt.Errorf("WASM plugin %s (%s): returned %d results for %d items", pluginID, OpParseFilenameBatch, len(resp.Results), len(items))
	}
	return resp.Results, nil
}

// ScoreCandidate invokes the WASM match scorer operation and clamps to [0, 1].
func (h *Host) ScoreCandidate(ctx context.Context, pluginID sdk.ID, libraryID string, candidate sdk.Candidate, parsed sdk.ParsedMedia) (float64, error) {
	var resp ScoreCandidateResponse
	if err := h.Invoke(ctx, pluginID, OpScoreCandidate, libraryID, ScoreCandidateRequest{
		Candidate: candidate,
		Parsed:    parsed,
	}, &resp); err != nil {
		return 0, err
	}
	return clampScore(resp.Score), nil
}

// ScoreCandidateBatch invokes the WASM batch scorer operation and clamps each score to [0, 1].
func (h *Host) ScoreCandidateBatch(ctx context.Context, pluginID sdk.ID, libraryID string, items []ScoreCandidateRequest) ([]float64, error) {
	if len(items) == 0 {
		if !h.HasCapability(pluginID, "scorer") {
			if _, ok := h.ManifestFor(pluginID); !ok {
				return nil, fmt.Errorf("%w: %s", ErrModuleNotLoaded, pluginID)
			}
			return nil, fmt.Errorf("%w: %s requires %q for %s", ErrCapabilityDenied, pluginID, "scorer", OpScoreCandidateBatch)
		}
		return []float64{}, nil
	}
	var resp ScoreCandidateBatchResponse
	if err := h.Invoke(ctx, pluginID, OpScoreCandidateBatch, libraryID, ScoreCandidateBatchRequest{Items: items}, &resp); err != nil {
		return nil, err
	}
	if len(resp.Scores) != len(items) {
		return nil, fmt.Errorf("WASM plugin %s (%s): returned %d scores for %d items", pluginID, OpScoreCandidateBatch, len(resp.Scores), len(items))
	}
	out := make([]float64, len(resp.Scores))
	for i, s := range resp.Scores {
		out[i] = clampScore(s)
	}
	return out, nil
}

func clampScore(score float64) float64 {
	if math.IsNaN(score) || math.IsInf(score, 0) || score < 0 {
		return 0
	}
	if score > 1 {
		return 1
	}
	return score
}

// RunAction invokes the WASM operator action operation.
func (h *Host) RunAction(ctx context.Context, pluginID sdk.ID, actionID string, inputs map[string]string) (RunActionResponse, error) {
	var resp RunActionResponse
	err := h.Invoke(ctx, pluginID, OpRunAction, LibraryIDFromContext(ctx), RunActionRequest{
		ActionID: actionID,
		Inputs:   inputs,
	}, &resp)
	return resp, err
}

// FormatWebhook invokes the WASM webhook formatter operation.
func (h *Host) FormatWebhook(ctx context.Context, pluginID sdk.ID, req FormatWebhookRequest) (FormatWebhookResponse, error) {
	var resp FormatWebhookResponse
	err := h.Invoke(ctx, pluginID, OpFormatWebhook, LibraryIDFromContext(ctx), req, &resp)
	return resp, err
}

// SurfaceDescriptors returns all declared viewer surfaces across loaded WASM
// modules with the "surface" capability, resolved in locale and filtered by placement and admin gate.
func (h *Host) SurfaceDescriptors(placement, locale string, includeAdmin bool) []pluginsurface.SurfaceDescriptor {
	if h == nil {
		return nil
	}
	placement = strings.TrimSpace(placement)
	h.mu.RLock()
	var out []pluginsurface.SurfaceDescriptor
	for id, entry := range h.modules {
		if !entry.caps["surface"] || len(entry.manifest.ViewerSurfaces) == 0 {
			continue
		}
		for _, spec := range entry.manifest.ViewerSurfaces {
			if placement != "" && spec.Placement != placement {
				continue
			}
			if spec.AdminOnly && !includeAdmin {
				continue
			}
			out = append(out, pluginsurface.SurfaceDescriptor{
				PluginID:          string(id),
				SurfaceID:         spec.ID,
				Placement:         spec.Placement,
				Slot:              spec.Placement,
				Title:             pluginsurface.StripUnsafeMarkup(spec.Title.Resolve(locale), pluginsurface.MaxTitleRunes),
				NavLabel:          pluginsurface.StripUnsafeMarkup(spec.NavLabel.Resolve(locale), pluginsurface.MaxLabelRunes),
				Description:       pluginsurface.StripUnsafeMarkup(spec.Description.Resolve(locale), pluginsurface.MaxBodyRunes),
				SearchPlaceholder: pluginsurface.StripUnsafeMarkup(spec.SearchPlaceholder.Resolve(locale), pluginsurface.MaxLabelRunes),
				Searchable:        spec.Searchable,
				AdminOnly:         spec.AdminOnly,
				Healthy:           true,
			})
		}
	}
	h.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].PluginID != out[j].PluginID {
			return out[i].PluginID < out[j].PluginID
		}
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].SurfaceID < out[j].SurfaceID
	})
	return out
}

func (h *Host) authorizeSurface(pluginID sdk.ID, surfaceID string, allowAdmin bool) error {
	if h == nil {
		return ErrModuleNotLoaded
	}
	h.mu.RLock()
	entry, ok := h.modules[pluginID]
	h.mu.RUnlock()
	if !ok {
		return fmt.Errorf("%w: %s", ErrModuleNotLoaded, pluginID)
	}
	if !entry.caps["surface"] {
		return fmt.Errorf("%w: %s requires %q for surface operations", ErrCapabilityDenied, pluginID, "surface")
	}
	surfaceID = strings.TrimSpace(surfaceID)
	for _, spec := range entry.manifest.ViewerSurfaces {
		if spec.ID == surfaceID {
			if spec.AdminOnly && !allowAdmin {
				return fmt.Errorf("WASM plugin %s surface %q requires admin privileges", pluginID, surfaceID)
			}
			return nil
		}
	}
	return fmt.Errorf("WASM plugin %s declares no viewer surface %q", pluginID, surfaceID)
}

// QuerySurface invokes OpSurfaceQuery on pluginID after checking AdminOnly policy
// and returns a strictly host-sanitized QueryResponse.
func (h *Host) QuerySurface(ctx context.Context, pluginID sdk.ID, req pluginsurface.QueryRequest, allowAdmin bool) (pluginsurface.QueryResponse, error) {
	req = pluginsurface.SanitizeQueryRequest(req)
	if err := h.authorizeSurface(pluginID, req.SurfaceID, allowAdmin); err != nil {
		return pluginsurface.QueryResponse{}, err
	}
	if ProfileIDFromContext(ctx) == "" && strings.TrimSpace(req.Caller.ProfileID) != "" {
		ctx = WithProfileID(ctx, strings.TrimSpace(req.Caller.ProfileID))
	}
	var resp pluginsurface.QueryResponse
	if err := h.Invoke(ctx, pluginID, OpSurfaceQuery, LibraryIDFromContext(ctx), req, &resp); err != nil {
		return pluginsurface.QueryResponse{}, err
	}
	return pluginsurface.SanitizeQueryResponse(resp), nil
}

// InvokeSurfaceAction validates input, checks AdminOnly policy, invokes OpSurfaceAction
// on pluginID, and returns a strictly host-sanitized ActionResponse.
func (h *Host) InvokeSurfaceAction(ctx context.Context, pluginID sdk.ID, req pluginsurface.ActionRequest, allowAdmin bool) (pluginsurface.ActionResponse, error) {
	req = pluginsurface.SanitizeActionRequest(req)
	if err := pluginsurface.ValidateActionInput(req.SurfaceID, req.ActionID, req.Payload, req.Note); err != nil {
		return pluginsurface.ActionResponse{}, err
	}
	if err := h.authorizeSurface(pluginID, req.SurfaceID, allowAdmin); err != nil {
		return pluginsurface.ActionResponse{}, err
	}
	if ProfileIDFromContext(ctx) == "" && strings.TrimSpace(req.Caller.ProfileID) != "" {
		ctx = WithProfileID(ctx, strings.TrimSpace(req.Caller.ProfileID))
	}
	var resp pluginsurface.ActionResponse
	if err := h.Invoke(ctx, pluginID, OpSurfaceAction, LibraryIDFromContext(ctx), req, &resp); err != nil {
		return pluginsurface.ActionResponse{}, err
	}
	return pluginsurface.SanitizeActionResponse(resp), nil
}

// HandleExtension invokes OpHandleExtension on a child WASM plugin.
func (h *Host) HandleExtension(ctx context.Context, pluginID sdk.ID, req HandleExtensionRequest) (HandleExtensionResponse, error) {
	var resp HandleExtensionResponse
	if err := h.Invoke(ctx, pluginID, OpHandleExtension, LibraryIDFromContext(ctx), req, &resp); err != nil {
		return HandleExtensionResponse{}, err
	}
	if len(resp.Output) > plugin.MaxExtensionPayloadBytes {
		return HandleExtensionResponse{}, fmt.Errorf("WASM extension %s output exceeds %d bytes", pluginID, plugin.MaxExtensionPayloadBytes)
	}
	return resp, nil
}

// WASMScheduleBinding pairs a loaded WASM plugin ID with one declared schedule spec.
type WASMScheduleBinding struct {
	PluginID sdk.ID
	Schedule plugin.BFPManifestSchedule
}

// SubtitleProviderIDs returns sorted IDs of loaded WASM plugins declaring "subtitle".
func (h *Host) SubtitleProviderIDs() []sdk.ID {
	if h == nil {
		return nil
	}
	h.mu.RLock()
	var ids []sdk.ID
	for id, entry := range h.modules {
		if entry.caps["subtitle"] {
			ids = append(ids, id)
		}
	}
	h.mu.RUnlock()
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// ScheduledTasks returns every declared schedule across loaded WASM modules with "schedule".
func (h *Host) ScheduledTasks() []WASMScheduleBinding {
	if h == nil {
		return nil
	}
	h.mu.RLock()
	var out []WASMScheduleBinding
	for id, entry := range h.modules {
		if !entry.caps["schedule"] || len(entry.manifest.Schedules) == 0 {
			continue
		}
		for _, sched := range entry.manifest.Schedules {
			out = append(out, WASMScheduleBinding{PluginID: id, Schedule: sched})
		}
	}
	h.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].PluginID != out[j].PluginID {
			return out[i].PluginID < out[j].PluginID
		}
		return out[i].Schedule.ID < out[j].Schedule.ID
	})
	return out
}

// EventSubscribers returns sorted IDs of loaded WASM plugins declaring "event"
// and subscribing to event.
func (h *Host) EventSubscribers(event string) []sdk.ID {
	if h == nil || strings.TrimSpace(event) == "" {
		return nil
	}
	ev := strings.TrimSpace(event)
	h.mu.RLock()
	var ids []sdk.ID
	for id, entry := range h.modules {
		if entry.caps["event"] && slices.Contains(entry.manifest.EventSubscriptions, ev) {
			ids = append(ids, id)
		}
	}
	h.mu.RUnlock()
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// SubtitleSearch invokes OpSubtitleSearch on a subtitle-capable WASM addon.
func (h *Host) SubtitleSearch(ctx context.Context, pluginID sdk.ID, req SubtitleSearchRequest) ([]SubtitleSearchResult, error) {
	var resp SubtitleSearchResponse
	if err := h.Invoke(ctx, pluginID, OpSubtitleSearch, LibraryIDFromContext(ctx), req, &resp); err != nil {
		return nil, err
	}
	const maxResults = 100
	out := make([]SubtitleSearchResult, 0, min(len(resp.Results), maxResults))
	for _, r := range resp.Results {
		if len(out) >= maxResults {
			break
		}
		fileID := strings.TrimSpace(r.FileID)
		if fileID == "" || len(fileID) > 256 || strings.ContainsAny(fileID, "\x00\r\n") {
			continue
		}
		out = append(out, SubtitleSearchResult{
			FileID:    fileID,
			Language:  strings.ToLower(strings.TrimSpace(r.Language)),
			Release:   pluginsurface.StripUnsafeMarkup(r.Release, pluginsurface.MaxTitleRunes),
			Rating:    r.Rating,
			Downloads: max(0, r.Downloads),
			HashMatch: r.HashMatch,
			SDH:       r.SDH,
			Forced:    r.Forced,
		})
	}
	return out, nil
}

// SubtitleDownload invokes OpSubtitleDownload on a subtitle-capable WASM addon,
// capping returned bytes at MaxSubtitleDownloadBytes (2 MiB) and verifying valid UTF-8.
func (h *Host) SubtitleDownload(ctx context.Context, pluginID sdk.ID, fileID string) ([]byte, error) {
	fileID = strings.TrimSpace(fileID)
	if fileID == "" || len(fileID) > 256 || strings.ContainsAny(fileID, "\x00\r\n") {
		return nil, errors.New("subtitle fileId is required")
	}
	var resp SubtitleDownloadResponse
	// Allow up to 3 MiB JSON stdout envelope so a 2 MiB base64 subtitle fits,
	// then strictly enforce MaxSubtitleDownloadBytes on decoded text bytes below.
	const maxDownloadEnvelopeBytes = 3 << 20
	if err := h.invokeWithOutputLimit(ctx, pluginID, OpSubtitleDownload, LibraryIDFromContext(ctx), SubtitleDownloadRequest{FileID: fileID}, &resp, maxDownloadEnvelopeBytes); err != nil {
		return nil, err
	}
	var data []byte
	switch {
	case resp.ContentBase64 != "":
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(resp.ContentBase64))
		if err != nil {
			return nil, fmt.Errorf("WASM subtitle %s invalid base64 content: %w", pluginID, err)
		}
		data = decoded
	case resp.Content != "":
		data = []byte(resp.Content)
	default:
		return nil, fmt.Errorf("WASM subtitle %s returned empty content", pluginID)
	}
	if len(data) == 0 || len(data) > MaxSubtitleDownloadBytes {
		return nil, fmt.Errorf("WASM subtitle %s payload size %d exceeds %d bytes", pluginID, len(data), MaxSubtitleDownloadBytes)
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return nil, fmt.Errorf("WASM subtitle %s returned invalid UTF-8 subtitle text", pluginID)
	}
	return data, nil
}

// RunScheduledTask invokes OpRunScheduledTask on a schedule-capable WASM addon
// after verifying scheduleID matches one of its declared schedules.
func (h *Host) RunScheduledTask(ctx context.Context, pluginID sdk.ID, req RunScheduledTaskRequest) (RunScheduledTaskResponse, error) {
	req.ScheduleID = strings.TrimSpace(req.ScheduleID)
	if req.ScheduleID == "" {
		return RunScheduledTaskResponse{}, errors.New("scheduleID is required")
	}
	if req.TriggeredAt.IsZero() {
		req.TriggeredAt = time.Now().UTC()
	}
	if h == nil {
		return RunScheduledTaskResponse{}, ErrModuleNotLoaded
	}
	h.mu.RLock()
	entry, ok := h.modules[pluginID]
	h.mu.RUnlock()
	if !ok {
		return RunScheduledTaskResponse{}, fmt.Errorf("%w: %s", ErrModuleNotLoaded, pluginID)
	}
	if !entry.caps["schedule"] {
		return RunScheduledTaskResponse{}, fmt.Errorf("%w: %s requires %q for %s", ErrCapabilityDenied, pluginID, "schedule", OpRunScheduledTask)
	}
	declared := false
	for _, s := range entry.manifest.Schedules {
		if s.ID == req.ScheduleID {
			declared = true
			break
		}
	}
	if !declared {
		return RunScheduledTaskResponse{}, fmt.Errorf("WASM plugin %s declares no schedule %q", pluginID, req.ScheduleID)
	}
	var resp RunScheduledTaskResponse
	if err := h.Invoke(ctx, pluginID, OpRunScheduledTask, LibraryIDFromContext(ctx), req, &resp); err != nil {
		return RunScheduledTaskResponse{}, err
	}
	resp.Summary = pluginsurface.StripUnsafeMarkup(resp.Summary, pluginsurface.MaxBodyRunes)
	return resp, nil
}

// DispatchEvent invokes OpOnEvent on an event-capable WASM addon subscribed to req.Event.
func (h *Host) DispatchEvent(ctx context.Context, pluginID sdk.ID, req EventRequest) (EventResponse, error) {
	req.Event = strings.TrimSpace(req.Event)
	if !slices.Contains(plugin.AllowedBFPEvents(), req.Event) {
		return EventResponse{}, fmt.Errorf("unsupported plugin event %q", req.Event)
	}
	if req.OccurredAt.IsZero() {
		req.OccurredAt = time.Now().UTC()
	}
	req.MediaID = pluginsurface.SanitizeMediaID(req.MediaID)
	req.LibraryID = pluginsurface.SanitizeID(req.LibraryID)
	req.ProfileID = pluginsurface.SanitizeID(req.ProfileID)
	if h == nil {
		return EventResponse{}, ErrModuleNotLoaded
	}
	h.mu.RLock()
	entry, ok := h.modules[pluginID]
	h.mu.RUnlock()
	if !ok {
		return EventResponse{}, fmt.Errorf("%w: %s", ErrModuleNotLoaded, pluginID)
	}
	if !entry.caps["event"] {
		return EventResponse{}, fmt.Errorf("%w: %s requires %q for %s", ErrCapabilityDenied, pluginID, "event", OpOnEvent)
	}
	if !slices.Contains(entry.manifest.EventSubscriptions, req.Event) {
		return EventResponse{}, fmt.Errorf("WASM plugin %s is not subscribed to %q", pluginID, req.Event)
	}
	if ProfileIDFromContext(ctx) == "" && req.ProfileID != "" {
		ctx = WithProfileID(ctx, req.ProfileID)
	}
	var resp EventResponse
	if err := h.Invoke(ctx, pluginID, OpOnEvent, req.LibraryID, req, &resp); err != nil {
		return EventResponse{}, err
	}
	resp.Summary = pluginsurface.StripUnsafeMarkup(resp.Summary, pluginsurface.MaxBodyRunes)
	return resp, nil
}

// MetadataSearch invokes OpMetadataSearch on a metadata-capable WASM addon.
func (h *Host) MetadataSearch(ctx context.Context, pluginID sdk.ID, req MetadataSearchRequest) (MetadataSearchResponse, error) {
	req.Query = strings.TrimSpace(req.Query)
	if req.Query == "" && len(req.ExternalIDs) == 0 {
		return MetadataSearchResponse{}, errors.New("metadata search requires query or externalIDs")
	}
	if req.Limit <= 0 || req.Limit > 50 {
		req.Limit = 25
	}
	var resp MetadataSearchResponse
	if err := h.Invoke(ctx, pluginID, OpMetadataSearch, LibraryIDFromContext(ctx), req, &resp); err != nil {
		return MetadataSearchResponse{}, err
	}
	out := make([]MetadataCandidate, 0, min(len(resp.Candidates), 50))
	for _, c := range resp.Candidates {
		if len(out) >= 50 {
			break
		}
		extID := strings.TrimSpace(c.ExternalID)
		title := pluginsurface.StripUnsafeMarkup(c.Title, pluginsurface.MaxTitleRunes)
		if extID == "" || title == "" {
			continue
		}
		out = append(out, MetadataCandidate{
			ExternalID: extID,
			Scheme:     strings.ToLower(strings.TrimSpace(c.Scheme)),
			Title:      title,
			Year:       c.Year,
			Summary:    pluginsurface.StripUnsafeMarkup(c.Summary, pluginsurface.MaxBodyRunes),
			ImageURL:   pluginsurface.SanitizeImageURL(c.ImageURL),
			Score:      clampScore(c.Score),
			Fields:     c.Fields,
		})
	}
	return MetadataSearchResponse{Candidates: out}, nil
}

// MetadataFetch invokes OpMetadataFetch on a metadata-capable WASM addon.
func (h *Host) MetadataFetch(ctx context.Context, pluginID sdk.ID, req MetadataFetchRequest) (MetadataFetchResponse, error) {
	req.ExternalID = strings.TrimSpace(req.ExternalID)
	req.MediaID = pluginsurface.SanitizeMediaID(req.MediaID)
	if req.ExternalID == "" {
		return MetadataFetchResponse{}, errors.New("metadata fetch requires externalID")
	}
	var resp MetadataFetchResponse
	if err := h.Invoke(ctx, pluginID, OpMetadataFetch, LibraryIDFromContext(ctx), req, &resp); err != nil {
		return MetadataFetchResponse{}, err
	}
	resp.ExternalID = strings.TrimSpace(resp.ExternalID)
	if resp.ExternalID == "" {
		resp.ExternalID = req.ExternalID
	}
	resp.Title = pluginsurface.StripUnsafeMarkup(resp.Title, pluginsurface.MaxTitleRunes)
	resp.Summary = pluginsurface.StripUnsafeMarkup(resp.Summary, pluginsurface.MaxBodyRunes)
	resp.ImageURL = h.sanitizeMetadataArtworkURL(ctx, pluginID, resp.ImageURL)
	if len(resp.Tags) > 64 {
		resp.Tags = resp.Tags[:64]
	}
	for i := range resp.Tags {
		resp.Tags[i] = pluginsurface.StripUnsafeMarkup(resp.Tags[i], 64)
	}
	return resp, nil
}

// sanitizeMetadataArtworkURL validates a server-fetched artwork URL returned
// by OpMetadataFetch. Unlike viewer-facing SanitizeImageURL (which permits
// only same-origin relative paths), metadata artwork is downloaded by Core's
// SSRF-hardened FetchResource client, so absolute https:// URLs are allowed
// ONLY when the plugin declares "outbound" and CheckOutbound approves the origin.
func (h *Host) sanitizeMetadataArtworkURL(ctx context.Context, pluginID sdk.ID, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return ""
	}
	if !h.HasCapability(pluginID, "outbound") || h.opts.OutboundHTTP == nil {
		return ""
	}
	checker, ok := h.opts.OutboundHTTP.(interface {
		CheckOutbound(ctx context.Context, pluginID, rawURL string) error
	})
	if !ok {
		return ""
	}
	if err := checker.CheckOutbound(ctx, string(pluginID), parsed.String()); err != nil {
		return ""
	}
	return parsed.String()
}

// WriteSidecar invokes OpWriteSidecar on a write-metadata-capable WASM addon,
// bounding both existing input and returned sidecar payloads at MaxSidecarBytes.
func (h *Host) WriteSidecar(ctx context.Context, pluginID sdk.ID, req WriteSidecarRequest) (WriteSidecarResponse, error) {
	if len(req.ExistingContent) > MaxSidecarBytes {
		return WriteSidecarResponse{}, fmt.Errorf("WASM sidecar input size %d exceeds %d bytes", len(req.ExistingContent), MaxSidecarBytes)
	}
	req.MediaID = pluginsurface.SanitizeMediaID(req.MediaID)
	req.Format = strings.ToLower(strings.TrimSpace(req.Format))
	var resp WriteSidecarResponse
	// Allow 6*MaxSidecarBytes + 1 MiB JSON envelope so worst-case 6x \uXXXX
	// JSON escaping of a 2 MiB XML/HTML ExistingContent or Body fits cleanly,
	// while strictly enforcing MaxSidecarBytes on the content itself.
	const (
		maxSidecarInputEnvelopeBytes = 6*MaxSidecarBytes + (1 << 20)
		maxSidecarEnvelopeBytes      = 6*MaxSidecarBytes + (1 << 20)
	)
	if err := h.invokeWithLimits(ctx, pluginID, OpWriteSidecar, LibraryIDFromContext(ctx), req, &resp, maxSidecarInputEnvelopeBytes, maxSidecarEnvelopeBytes); err != nil {
		return WriteSidecarResponse{}, err
	}
	if len(resp.Data) > MaxSidecarBytes {
		return WriteSidecarResponse{}, fmt.Errorf("WASM sidecar %s data size %d exceeds %d bytes", pluginID, len(resp.Data), MaxSidecarBytes)
	}
	if len(resp.Body) > MaxSidecarBytes {
		return WriteSidecarResponse{}, fmt.Errorf("WASM sidecar %s body size %d exceeds %d bytes", pluginID, len(resp.Body), MaxSidecarBytes)
	}
	filename := strings.TrimSpace(resp.Filename)
	if filename != "" {
		if len(filename) > 255 || filename == "." || filename == ".." || strings.ContainsAny(filename, "/\\\x00\r\n") {
			return WriteSidecarResponse{}, fmt.Errorf("WASM sidecar %s returned unsafe filename", pluginID)
		}
	}
	resp.Filename = filename
	resp.ContentType = sanitizeBoundedHeaderScalar(resp.ContentType, 128)
	resp.Format = sanitizeBoundedHeaderScalar(strings.ToLower(resp.Format), 32)
	return resp, nil
}

// ValidateLibrarySetup invokes OpValidateLibrarySetup on a library-setup-capable WASM addon.
func (h *Host) ValidateLibrarySetup(ctx context.Context, pluginID sdk.ID, req ValidateLibrarySetupRequest) (ValidateLibrarySetupResponse, error) {
	req.TypeID = strings.TrimSpace(req.TypeID)
	if req.TypeID == "" {
		return ValidateLibrarySetupResponse{}, errors.New("library setup validation requires typeID")
	}
	var resp ValidateLibrarySetupResponse
	if err := h.Invoke(ctx, pluginID, OpValidateLibrarySetup, LibraryIDFromContext(ctx), req, &resp); err != nil {
		return ValidateLibrarySetupResponse{}, err
	}
	resp.Refusals = sanitizeLibrarySetupRefusals(resp.Refusals)
	return resp, nil
}

// ApplyLibrarySetup invokes OpApplyLibrarySetup on a library-setup-capable WASM addon.
func (h *Host) ApplyLibrarySetup(ctx context.Context, pluginID sdk.ID, req ApplyLibrarySetupRequest) (ApplyLibrarySetupResponse, error) {
	req.LibraryID = pluginsurface.SanitizeID(req.LibraryID)
	req.TypeID = strings.TrimSpace(req.TypeID)
	if req.LibraryID == "" || req.TypeID == "" {
		return ApplyLibrarySetupResponse{}, errors.New("library setup apply requires libraryID and typeID")
	}
	var resp ApplyLibrarySetupResponse
	if err := h.Invoke(ctx, pluginID, OpApplyLibrarySetup, req.LibraryID, req, &resp); err != nil {
		return ApplyLibrarySetupResponse{}, err
	}
	resp.Refused = sanitizeLibrarySetupRefusals(resp.Refused)
	return resp, nil
}

// LiveLineup invokes OpLiveLineup on a live-source-capable WASM addon.
func (h *Host) LiveLineup(ctx context.Context, pluginID sdk.ID, req LiveLineupRequest) (LiveLineupResponse, error) {
	req.LibraryID = pluginsurface.SanitizeID(req.LibraryID)
	libraryID := req.LibraryID
	if libraryID == "" {
		libraryID = LibraryIDFromContext(ctx)
	}
	var resp LiveLineupResponse
	if err := h.Invoke(ctx, pluginID, OpLiveLineup, libraryID, req, &resp); err != nil {
		return LiveLineupResponse{}, err
	}
	const maxSources = 5000
	out := make([]LiveSource, 0, min(len(resp.Sources), maxSources))
	for _, src := range resp.Sources {
		if len(out) >= maxSources {
			break
		}
		key := strings.TrimSpace(src.Key)
		locator := strings.TrimSpace(src.Locator)
		if key == "" || locator == "" || strings.ContainsAny(key, "\x00\r\n") || strings.ContainsAny(locator, "\x00\r\n") {
			continue
		}
		out = append(out, LiveSource{
			Key:        key,
			Number:     pluginsurface.StripUnsafeMarkup(src.Number, 32),
			Title:      pluginsurface.StripUnsafeMarkup(src.Title, pluginsurface.MaxTitleRunes),
			ArtworkRef: strings.TrimSpace(src.ArtworkRef),
			Locator:    locator,
			MaxTunes:   max(0, src.MaxTunes),
		})
	}
	return LiveLineupResponse{Sources: out}, nil
}

// LiveSchedule invokes OpLiveSchedule on a live-source-capable WASM addon.
func (h *Host) LiveSchedule(ctx context.Context, pluginID sdk.ID, req LiveScheduleRequest) (LiveScheduleResponse, error) {
	req.LibraryID = pluginsurface.SanitizeID(req.LibraryID)
	if req.Window.From.IsZero() || req.Window.To.IsZero() || req.Window.To.Before(req.Window.From) {
		return LiveScheduleResponse{}, errors.New("live schedule requires a valid window (from <= to)")
	}
	libraryID := req.LibraryID
	if libraryID == "" {
		libraryID = LibraryIDFromContext(ctx)
	}
	var resp LiveScheduleResponse
	if err := h.Invoke(ctx, pluginID, OpLiveSchedule, libraryID, req, &resp); err != nil {
		return LiveScheduleResponse{}, err
	}
	const maxSlots = 10000
	const maxTags = 16
	out := make([]ScheduleSlot, 0, min(len(resp.Slots), maxSlots))
	for _, slot := range resp.Slots {
		if len(out) >= maxSlots {
			break
		}
		srcKey := strings.TrimSpace(slot.SourceKey)
		title := pluginsurface.StripUnsafeMarkup(slot.Title, pluginsurface.MaxTitleRunes)
		if srcKey == "" || title == "" || slot.Start.IsZero() || slot.End.Before(slot.Start) {
			continue
		}
		var tags []string
		if len(slot.Tags) > 0 {
			tags = make([]string, 0, min(len(slot.Tags), maxTags))
			for _, tag := range slot.Tags[:min(len(slot.Tags), maxTags)] {
				if clean := pluginsurface.StripUnsafeMarkup(tag, 64); clean != "" {
					tags = append(tags, clean)
				}
			}
		}
		out = append(out, ScheduleSlot{
			SourceKey:  srcKey,
			Start:      slot.Start.UTC(),
			End:        slot.End.UTC(),
			Title:      title,
			Subtitle:   pluginsurface.StripUnsafeMarkup(slot.Subtitle, pluginsurface.MaxTitleRunes),
			Summary:    pluginsurface.StripUnsafeMarkup(slot.Summary, pluginsurface.MaxBodyRunes),
			Tags:       tags,
			ArtworkRef: strings.TrimSpace(slot.ArtworkRef),
			Rating:     pluginsurface.StripUnsafeMarkup(slot.Rating, 32),
		})
	}
	return LiveScheduleResponse{Slots: out}, nil
}

// LiveResolve invokes OpLiveResolve on a live-source-capable WASM addon.
func (h *Host) LiveResolve(ctx context.Context, pluginID sdk.ID, req LiveResolveRequest) (LiveResolveResponse, error) {
	req.LibraryID = pluginsurface.SanitizeID(req.LibraryID)
	req.Locator = strings.TrimSpace(req.Locator)
	if req.Locator == "" || strings.ContainsAny(req.Locator, "\x00\r\n") {
		return LiveResolveResponse{}, errors.New("live resolve requires a valid locator")
	}
	libraryID := req.LibraryID
	if libraryID == "" {
		libraryID = LibraryIDFromContext(ctx)
	}
	var resp LiveResolveResponse
	if err := h.Invoke(ctx, pluginID, OpLiveResolve, libraryID, req, &resp); err != nil {
		return LiveResolveResponse{}, err
	}
	origin := LiveOrigin{
		URL:           sanitizeBoundedHeaderScalar(resp.Origin.URL, 2048),
		PeerBindingID: sanitizeBoundedHeaderScalar(resp.Origin.PeerBindingID, 256),
		RequestTarget: sanitizeBoundedHeaderScalar(resp.Origin.RequestTarget, 2048),
	}
	const maxHeaders = 32
	if len(resp.Origin.Headers) > 0 {
		headers := make([]OriginHeader, 0, min(len(resp.Origin.Headers), maxHeaders))
		for _, hdr := range resp.Origin.Headers {
			if len(headers) >= maxHeaders {
				break
			}
			name := strings.TrimSpace(hdr.Name)
			if name == "" || len(name) > 128 || strings.ContainsAny(name, ":\x00\r\n \t") {
				continue
			}
			if strings.ContainsAny(hdr.Value, "\x00\r\n") || len(hdr.Value) > 4096 {
				continue
			}
			headers = append(headers, OriginHeader{Name: name, Value: hdr.Value})
		}
		if len(headers) > 0 {
			origin.Headers = headers
		}
	}
	return LiveResolveResponse{Origin: origin}, nil
}

// ScrobbleSubmit invokes OpScrobbleSubmit on a scrobble-capable WASM addon.
func (h *Host) ScrobbleSubmit(ctx context.Context, pluginID sdk.ID, req ScrobbleSubmitRequest) (ScrobbleSubmitResponse, error) {
	req.Service = strings.TrimSpace(req.Service)
	req.Event.ProfileID = pluginsurface.SanitizeID(req.Event.ProfileID)
	req.Event.MediaID = pluginsurface.SanitizeMediaID(req.Event.MediaID)
	req.Event.LibraryID = pluginsurface.SanitizeID(req.Event.LibraryID)
	if ProfileIDFromContext(ctx) == "" && req.Event.ProfileID != "" {
		ctx = WithProfileID(ctx, req.Event.ProfileID)
	}
	libraryID := req.Event.LibraryID
	if libraryID == "" {
		libraryID = LibraryIDFromContext(ctx)
	}
	var resp ScrobbleSubmitResponse
	if err := h.Invoke(ctx, pluginID, OpScrobbleSubmit, libraryID, req, &resp); err != nil {
		return ScrobbleSubmitResponse{}, err
	}
	resp.Message = pluginsurface.StripUnsafeMarkup(resp.Message, pluginsurface.MaxBodyRunes)
	return resp, nil
}

// ImportItems invokes OpImportItems on an importer-capable WASM addon.
func (h *Host) ImportItems(ctx context.Context, pluginID sdk.ID, req ImportItemsRequest) (ImportItemsResponse, error) {
	req.ImporterID = strings.TrimSpace(req.ImporterID)
	if req.ImporterID == "" {
		return ImportItemsResponse{}, errors.New("import items requires importerID")
	}
	var resp ImportItemsResponse
	if err := h.Invoke(ctx, pluginID, OpImportItems, LibraryIDFromContext(ctx), req, &resp); err != nil {
		return ImportItemsResponse{}, err
	}
	const maxItems = 1000
	const maxWarnings = 100
	items := make([]ImportedItem, 0, min(len(resp.Items), maxItems))
	for _, item := range resp.Items {
		if len(items) >= maxItems {
			break
		}
		category := strings.TrimSpace(item.Category)
		if category == "" {
			continue
		}
		item.Category = category
		item.Title = pluginsurface.StripUnsafeMarkup(item.Title, pluginsurface.MaxTitleRunes)
		item.CollectionName = pluginsurface.StripUnsafeMarkup(item.CollectionName, pluginsurface.MaxTitleRunes)
		items = append(items, item)
	}
	var warnings []string
	if len(resp.Warnings) > 0 {
		warnings = make([]string, 0, min(len(resp.Warnings), maxWarnings))
		for _, w := range resp.Warnings[:min(len(resp.Warnings), maxWarnings)] {
			if clean := pluginsurface.StripUnsafeMarkup(w, pluginsurface.MaxBodyRunes); clean != "" {
				warnings = append(warnings, clean)
			}
		}
	}
	nextCursor := sanitizeBoundedHeaderScalar(resp.NextCursor, 1024)
	return ImportItemsResponse{
		Items:      items,
		NextCursor: nextCursor,
		Warnings:   warnings,
	}, nil
}

func sanitizeLibrarySetupRefusals(in []LibrarySetupRefusal) []LibrarySetupRefusal {
	if len(in) == 0 {
		return nil
	}
	const maxRefusals = 100
	out := make([]LibrarySetupRefusal, 0, min(len(in), maxRefusals))
	for _, r := range in {
		if len(out) >= maxRefusals {
			break
		}
		field := sanitizeBoundedHeaderScalar(r.Field, 128)
		code := sanitizeBoundedHeaderScalar(r.Code, 64)
		if field == "" || code == "" {
			continue
		}
		idx := r.Index
		if idx < -1 {
			idx = -1
		}
		out = append(out, LibrarySetupRefusal{Field: field, Index: idx, Code: code})
	}
	return out
}

func sanitizeBoundedHeaderScalar(raw string, maxLen int) string {
	if strings.ContainsAny(raw, "\x00\r\n") {
		return ""
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if len(s) > maxLen {
		return s[:maxLen]
	}
	return s
}

// ListWASMExtensionBindings enumerates active loaded WASM child bindings targeting parentPluginID.
func (h *Host) ListWASMExtensionBindings(parentPluginID string) []WASMExtensionBinding {
	if h == nil || strings.TrimSpace(parentPluginID) == "" {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()

	parent, ok := h.modules[sdk.ID(parentPluginID)]
	if !ok || !parent.caps["extension"] || len(parent.manifest.Extends) > 0 {
		return nil
	}
	slots := make(map[string]plugin.ExtensionPointSpec, len(parent.manifest.ExtensionPoints))
	for _, slot := range parent.manifest.ExtensionPoints {
		slots[slot.ID] = slot
	}
	var bindings []WASMExtensionBinding
	for childID, child := range h.modules {
		if string(childID) == parentPluginID || !child.caps["extension"] || len(child.manifest.ExtensionPoints) > 0 {
			continue
		}
		for _, ext := range child.manifest.Extends {
			if ext.ParentPluginID != parentPluginID {
				continue
			}
			slot, hasSlot := slots[ext.ExtensionPointID]
			if !hasSlot {
				continue
			}
			if err := plugin.ValidateExtensionBinding(slot, ext); err != nil {
				continue
			}
			bindings = append(bindings, WASMExtensionBinding{
				ParentPluginID:   parentPluginID,
				ExtensionPointID: ext.ExtensionPointID,
				ChildPluginID:    string(childID),
				Interface:        ext.Interface,
				InterfaceVersion: ext.InterfaceVersion,
			})
		}
	}
	sort.Slice(bindings, func(i, j int) bool {
		if bindings[i].ExtensionPointID != bindings[j].ExtensionPointID {
			return bindings[i].ExtensionPointID < bindings[j].ExtensionPointID
		}
		return bindings[i].ChildPluginID < bindings[j].ChildPluginID
	})
	return bindings
}

// InvokeWASMExtension verifies parent/child extension contracts and executes the child WASM module.
func (h *Host) InvokeWASMExtension(ctx context.Context, req WASMExtensionInvokeRequest) (WASMExtensionInvokeResponse, error) {
	if h == nil {
		return WASMExtensionInvokeResponse{}, ErrModuleNotLoaded
	}
	if extensionDepthFromContext(ctx) > 1 {
		return WASMExtensionInvokeResponse{}, errors.New("extension depth-1 limit exceeded")
	}
	if req.ParentPluginID == "" || req.ExtensionPointID == "" || req.ChildPluginID == "" {
		return WASMExtensionInvokeResponse{}, errors.New("parentPluginID, extensionPointID, and childPluginID are required")
	}
	if req.ChildPluginID == req.ParentPluginID {
		return WASMExtensionInvokeResponse{}, errors.New("self-extension invocation forbidden")
	}

	h.mu.RLock()
	parent, hasParent := h.modules[sdk.ID(req.ParentPluginID)]
	child, hasChild := h.modules[sdk.ID(req.ChildPluginID)]
	h.mu.RUnlock()
	if !hasParent || !parent.caps["extension"] {
		return WASMExtensionInvokeResponse{}, fmt.Errorf("parent plugin %q lacks extension capability or is not loaded", req.ParentPluginID)
	}
	if len(parent.manifest.Extends) > 0 {
		return WASMExtensionInvokeResponse{}, fmt.Errorf("parent plugin %q extends another plugin (depth-1 violated)", req.ParentPluginID)
	}
	if !hasChild || !child.caps["extension"] {
		return WASMExtensionInvokeResponse{}, fmt.Errorf("child plugin %q lacks extension capability or is not loaded", req.ChildPluginID)
	}
	if len(child.manifest.ExtensionPoints) > 0 {
		return WASMExtensionInvokeResponse{}, fmt.Errorf("child plugin %q declares extensionPoints (depth-1 violated)", req.ChildPluginID)
	}

	var matchedSlot plugin.ExtensionPointSpec
	slotFound := false
	for _, slot := range parent.manifest.ExtensionPoints {
		if slot.ID == req.ExtensionPointID {
			matchedSlot = slot
			slotFound = true
			break
		}
	}
	if !slotFound {
		return WASMExtensionInvokeResponse{}, fmt.Errorf("parent %q declares no extension point %q", req.ParentPluginID, req.ExtensionPointID)
	}

	var matchedBinding plugin.ExtensionBindingSpec
	bindingFound := false
	for _, ext := range child.manifest.Extends {
		if ext.ParentPluginID == req.ParentPluginID && ext.ExtensionPointID == req.ExtensionPointID {
			matchedBinding = ext
			bindingFound = true
			break
		}
	}
	if !bindingFound {
		return WASMExtensionInvokeResponse{}, fmt.Errorf("child %q does not extend %s/%s", req.ChildPluginID, req.ParentPluginID, req.ExtensionPointID)
	}
	if req.Interface != "" && req.Interface != matchedBinding.Interface {
		return WASMExtensionInvokeResponse{}, fmt.Errorf("extension interface %q does not match binding interface %q", req.Interface, matchedBinding.Interface)
	}
	if err := plugin.ValidateExtensionBinding(matchedSlot, matchedBinding); err != nil {
		return WASMExtensionInvokeResponse{}, err
	}
	if len(req.Input) > matchedSlot.MaxPayloadBytes {
		return WASMExtensionInvokeResponse{}, fmt.Errorf("extension input exceeds point limit %d bytes", matchedSlot.MaxPayloadBytes)
	}

	if matchedSlot.CallTimeoutSeconds > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(matchedSlot.CallTimeoutSeconds)*time.Second)
		defer cancel()
	}

	start := time.Now()
	resp, err := h.HandleExtension(ctx, sdk.ID(req.ChildPluginID), HandleExtensionRequest{
		ParentPluginID:   req.ParentPluginID,
		ExtensionPointID: req.ExtensionPointID,
		Interface:        matchedBinding.Interface,
		InterfaceVersion: matchedBinding.InterfaceVersion,
		Input:            req.Input,
	})
	durMS := time.Since(start).Milliseconds()
	if err != nil {
		return WASMExtensionInvokeResponse{
			OK:           false,
			Error:        err.Error(),
			DurationMS:   durMS,
			CapabilityOK: true,
		}, err
	}
	if len(resp.Output) > matchedSlot.MaxPayloadBytes {
		return WASMExtensionInvokeResponse{}, fmt.Errorf("extension output exceeds point limit %d bytes", matchedSlot.MaxPayloadBytes)
	}
	return WASMExtensionInvokeResponse{
		OK:           resp.OK,
		Error:        resp.Error,
		Output:       resp.Output,
		DurationMS:   durMS,
		CapabilityOK: true,
	}, nil
}

type boundedBuffer struct {
	max      int
	buf      bytes.Buffer
	overflow bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if b.overflow {
		return 0, ErrOutputLimitExceeded
	}
	if b.buf.Len()+len(p) > b.max {
		b.overflow = true
		return 0, ErrOutputLimitExceeded
	}
	return b.buf.Write(p)
}

func stringsTrimSpaceBounded(raw string) string {
	const maxDiag = 512
	trimmed := string(bytes.TrimSpace([]byte(raw)))
	if len(trimmed) > maxDiag {
		return trimmed[:maxDiag]
	}
	return trimmed
}
