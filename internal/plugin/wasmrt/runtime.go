package wasmrt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"sync"
	"time"

	"github.com/beamfall/core/internal/plugin"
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

// WithProfileID attaches profileID to ctx so ConfigLookup can resolve
// profile-scoped config overrides for WASM invocations.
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

// HostOptions configures resource bounds and config lookup for a WASM host.
type HostOptions struct {
	Timeout            time.Duration
	MaxMemoryPages     uint32
	MaxOutputBytes     int
	MaxInputBytes      int
	MaxConcurrentCalls int
	ConfigLookup       ConfigLookup
	Logger             *slog.Logger
}

type loadedModule struct {
	compiled wazero.CompiledModule
	manifest plugin.BFPManifest
	caps     map[string]bool
}

// Host compiles and executes WASI addon modules in a strict zero-FS,
// zero-env, zero-network wazero sandbox.
type Host struct {
	rt   wazero.Runtime
	opts HostOptions
	sem  chan struct{}

	mu      sync.RWMutex
	closed  bool
	modules map[sdk.ID]loadedModule
}

// NewHost initializes a sandboxed wazero runtime with memory caps and context
// cancellation enabled.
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
	return &Host{
		rt:      rt,
		opts:    opts,
		sem:     make(chan struct{}, opts.MaxConcurrentCalls),
		modules: map[sdk.ID]loadedModule{},
	}, nil
}

// LoadModule verifies manifest metadata and precompiles wasmBytes for pluginID.
func (h *Host) LoadModule(ctx context.Context, pluginID sdk.ID, manifest plugin.BFPManifest, wasmBytes []byte) error {
	if pluginID == "" {
		return errors.New("plugin ID is required")
	}
	if manifest.PluginID != "" && manifest.PluginID != string(pluginID) {
		return fmt.Errorf("WASM manifest plugin ID %q differs from %q", manifest.PluginID, pluginID)
	}
	if manifest.Runtime != plugin.BFPRuntimeWasmWASIV1 {
		return fmt.Errorf("unsupported WASM runtime %q", manifest.Runtime)
	}
	if manifest.ABIVersion != plugin.BFPABIVersion {
		return fmt.Errorf("unsupported WASM ABI version %d", manifest.ABIVersion)
	}
	if math.IsNaN(manifest.ScorerThreshold) || math.IsInf(manifest.ScorerThreshold, 0) ||
		manifest.ScorerThreshold < 0 || manifest.ScorerThreshold > 1 {
		return fmt.Errorf("WASM manifest scorer_threshold must be in (0, 1] or 0, got %v", manifest.ScorerThreshold)
	}
	if len(wasmBytes) == 0 {
		return errors.New("WASM binary is empty")
	}

	caps := make(map[string]bool, len(manifest.Capabilities))
	for _, capName := range manifest.Capabilities {
		caps[capName] = true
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

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		_ = compiled.Close(context.Background())
		return errors.New("WASM runtime host is closed")
	}
	prev, hadPrev := h.modules[pluginID]
	h.modules[pluginID] = loadedModule{
		compiled: compiled,
		manifest: manifest,
		caps:     caps,
	}
	h.mu.Unlock()

	if hadPrev && prev.compiled != nil {
		_ = prev.compiled.Close(context.Background())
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
// stateless WASI instance with zero FS, env, or network access.
func (h *Host) Invoke(
	ctx context.Context,
	pluginID sdk.ID,
	operation string,
	libraryID string,
	payload any,
	out any,
) error {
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
	if !entry.caps[requiredCap] {
		return fmt.Errorf("%w: %s requires %q for %s", ErrCapabilityDenied, pluginID, requiredCap, operation)
	}

	if libraryID == "" {
		libraryID = LibraryIDFromContext(ctx)
	}

	callCtx, cancel := context.WithTimeout(ctx, h.opts.Timeout)
	defer cancel()

	select {
	case h.sem <- struct{}{}:
		defer func() { <-h.sem }()
	case <-callCtx.Done():
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%w: %s %s after %s", ErrExecutionTimeout, pluginID, operation, h.opts.Timeout)
		}
		return callCtx.Err()
	}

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
	if len(reqBytes) > h.opts.MaxInputBytes {
		return fmt.Errorf("%w: %d bytes", ErrInputLimitExceeded, len(reqBytes))
	}

	stdout := &boundedBuffer{max: h.opts.MaxOutputBytes}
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
		return fmt.Errorf("%w: %s output > %d bytes", ErrOutputLimitExceeded, pluginID, h.opts.MaxOutputBytes)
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

// ScoreCandidate invokes the WASM match scorer operation and clamps to [0, 1].
func (h *Host) ScoreCandidate(ctx context.Context, pluginID sdk.ID, libraryID string, candidate sdk.Candidate, parsed sdk.ParsedMedia) (float64, error) {
	var resp ScoreCandidateResponse
	if err := h.Invoke(ctx, pluginID, OpScoreCandidate, libraryID, ScoreCandidateRequest{
		Candidate: candidate,
		Parsed:    parsed,
	}, &resp); err != nil {
		return 0, err
	}
	if math.IsNaN(resp.Score) || math.IsInf(resp.Score, 0) || resp.Score < 0 {
		return 0, nil
	}
	if resp.Score > 1 {
		return 1, nil
	}
	return resp.Score, nil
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
