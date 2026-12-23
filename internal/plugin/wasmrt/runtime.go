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
	Timeout                 time.Duration
	MaxMemoryPages          uint32
	MaxOutputBytes          int
	MaxInputBytes           int
	MaxConcurrentCalls      int
	CircuitBreakerThreshold int
	CircuitBreakerCooldown  time.Duration
	ConfigLookup            ConfigLookup
	OutboundHTTP            WASMOutboundProxy
	Secrets                 WASMSecretStore
	State                   WASMStateStore
	ExternalIDLookup        WASMExternalIDLookup
	Catalog                 WASMCatalogBridge
	Playback                WASMPlaybackBridge
	Extensions              WASMExtensionBroker
	Logger                  *slog.Logger
}

type loadedModule struct {
	signer       plugin.RegistrySigner
	compiled     wazero.CompiledModule
	manifest     plugin.BFPManifest
	caps         map[string]bool
	wasmHash     [32]byte
	manifestHash [32]byte
}

type runningCall struct {
	signer plugin.RegistrySigner
	cancel context.CancelFunc
}

// Host compiles and executes WASI addon modules in a strict zero-FS,
// zero-env, zero-raw-socket wazero sandbox backed by capability-mediated hostcalls.
type Host struct {
	rt        wazero.Runtime
	opts      HostOptions
	sem       chan struct{}
	telemetry *telemetryStore
	breaker   *circuitBreakerRegistry

	mu sync.RWMutex
	// Serialize reconcilers without delaying live revocation behind compilation.
	reconcile      sync.Mutex
	revoked        map[sdk.ID]bool
	revokedSigners map[plugin.RegistrySigner]bool
	closed         bool
	modules        map[sdk.ID]loadedModule
	nextInvSeq     uint64
	inFlight       map[sdk.ID]map[uint64]runningCall
	stateUsers     map[sdk.ID]chan struct{}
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

	rtCfg := wazero.NewRuntimeConfigInterpreter().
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
		rt:             rt,
		opts:           opts,
		sem:            make(chan struct{}, opts.MaxConcurrentCalls),
		telemetry:      newTelemetryStore(),
		breaker:        newCircuitBreakerRegistry(opts.CircuitBreakerThreshold, opts.CircuitBreakerCooldown, nil),
		modules:        map[sdk.ID]loadedModule{},
		inFlight:       map[sdk.ID]map[uint64]runningCall{},
		revokedSigners: make(map[plugin.RegistrySigner]bool),
		stateUsers:     make(map[sdk.ID]chan struct{}),
		revoked:        make(map[sdk.ID]bool),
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
	h.reconcile.Lock()
	defer h.reconcile.Unlock()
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
	if h.revoked[pluginID] {
		h.mu.Unlock()
		_ = compiled.Close(context.Background())
		return fmt.Errorf("%w: revoked plugin %s", ErrModuleNotLoaded, pluginID)
	}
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
	h.breaker.reset(pluginID)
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
	h.reconcile.Lock()
	defer h.reconcile.Unlock()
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
			prev.signer = mod.Signer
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
			signer:       mod.Signer,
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
	// A revoke can race compilation or precede a stale caller's snapshot.
	// Filter at publication and never iterate a published map unlocked.
	var discarded []wazero.CompiledModule
	for id, entry := range next {
		if h.revoked[id] || h.revokedSigners[entry.signer] {
			delete(next, id)
			if entry.compiled != prevSnapshot[id].compiled {
				discarded = append(discarded, entry.compiled)
			}
		}
	}
	kept := make(map[wazero.CompiledModule]bool, len(next))
	for _, entry := range next {
		if entry.compiled != nil {
			kept[entry.compiled] = true
		}
	}
	for _, entry := range h.modules {
		if entry.compiled != nil && !kept[entry.compiled] {
			discarded = append(discarded, entry.compiled)
		}
	}
	for id := range prevSnapshot {
		if _, stillPresent := next[id]; !stillPresent {
			h.breaker.reset(id)
		}
	}
	for id, nextMod := range next {
		prev, hadPrev := prevSnapshot[id]
		if !hadPrev || prev.signer != nextMod.signer || prev.wasmHash != nextMod.wasmHash || prev.manifestHash != nextMod.manifestHash {
			h.breaker.reset(id)
		}
	}
	h.modules = next
	h.mu.Unlock()
	for _, compiled := range discarded {
		_ = compiled.Close(context.Background())
	}
	return nil
}

// PreflightModule validates and compiles a single staged wasm-wasi-v1 package
// using a bounded temporary runtime so invalid WASM modules are excluded before
// promotion rather than aborting startup.
func PreflightModule(ctx context.Context, mod plugin.ActiveWASMModule) error {
	if ctx == nil {
		ctx = context.Background()
	}
	preflightCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	host, err := NewHost(preflightCtx, HostOptions{
		Timeout:            2 * time.Second,
		MaxConcurrentCalls: 1,
	})
	if err != nil {
		return err
	}
	defer func() { _ = host.Close(context.Background()) }()
	if err := host.LoadModule(preflightCtx, mod.Bundle.ID, mod.Manifest, mod.WasmBytes); err != nil {
		return err
	}
	// Link imports and execute the Wasm start section. Don't invoke the WASI
	// command (_start): it requires a real operation and may have side effects.
	entry := host.modules[mod.Bundle.ID]
	instance, err := host.rt.InstantiateModule(preflightCtx, entry.compiled,
		wazero.NewModuleConfig().WithName("").WithStartFunctions())
	if err != nil {
		return fmt.Errorf("instantiate staged WASM: %w", err)
	}
	return instance.Close(preflightCtx)
}

// UnloadModule removes a compiled WASM module and releases its compiled code.
func (h *Host) UnloadModule(ctx context.Context, pluginID sdk.ID) error {
	if h == nil {
		return nil
	}
	h.reconcile.Lock()
	defer h.reconcile.Unlock()
	h.mu.Lock()
	prev, ok := h.modules[pluginID]
	delete(h.modules, pluginID)
	h.mu.Unlock()
	h.breaker.reset(pluginID)
	if ok && prev.compiled != nil {
		return prev.compiled.Close(ctx)
	}
	return nil
}

// RevokePlugin implements ADR-0241 D5.2 Live Revocation Halt: it immediately
// cancels all in-flight invocation contexts for pluginID (with no drain) and
// unloads its compiled module. Only a fresh host after verified restart
// can admit this ID again.
func (h *Host) RevokePlugin(pluginID string) error {
	if h == nil || pluginID == "" {
		return nil
	}
	id := sdk.ID(pluginID)
	h.mu.Lock()
	h.revoked[id] = true
	cancels := h.inFlight[id]
	delete(h.inFlight, id)
	prev, ok := h.modules[id]
	delete(h.modules, id)
	h.mu.Unlock()

	for _, call := range cancels {
		call.cancel()
	}
	h.breaker.reset(id)
	if ok && prev.compiled != nil {
		return prev.compiled.Close(context.Background())
	}
	return nil
}

// RevokeSigner cancels all generations still running under this authority,
// without disabling replacements from another author or registry.
func (h *Host) RevokeSigner(signer plugin.RegistrySigner) error {
	if h == nil || signer.RegistryID == "" || signer.AuthorKeyID == "" {
		return nil
	}
	h.mu.Lock()
	h.revokedSigners[signer] = true
	var cancels []context.CancelFunc
	for id, calls := range h.inFlight {
		for seq, call := range calls {
			if call.signer == signer {
				cancels = append(cancels, call.cancel)
				delete(calls, seq)
			}
		}
		if len(calls) == 0 {
			delete(h.inFlight, id)
		}
	}
	var retired []wazero.CompiledModule
	for id, entry := range h.modules {
		if entry.signer == signer {
			delete(h.modules, id)
			h.breaker.reset(id)
			retired = append(retired, entry.compiled)
		}
	}
	h.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	var errs []error
	for _, compiled := range retired {
		errs = append(errs, compiled.Close(context.Background()))
	}
	return errors.Join(errs...)
}

func (h *Host) registerInFlight(pluginID sdk.ID, entry loadedModule, cancel context.CancelFunc) (uint64, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return 0, false
	}
	if current, ok := h.modules[pluginID]; !ok || current.compiled != entry.compiled || current.signer != entry.signer {
		return 0, false
	}
	h.nextInvSeq++
	seq := h.nextInvSeq
	m := h.inFlight[pluginID]
	if m == nil {
		m = make(map[uint64]runningCall)
		h.inFlight[pluginID] = m
	}
	m[seq] = runningCall{signer: entry.signer, cancel: cancel}
	return seq, true
}

func (h *Host) unregisterInFlight(pluginID sdk.ID, seq uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if m := h.inFlight[pluginID]; m != nil {
		delete(m, seq)
		if len(m) == 0 {
			delete(h.inFlight, pluginID)
		}
	}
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
	token := h.breaker.allow(pluginID)
	if !token.allowed {
		return fmt.Errorf("%w: %s", ErrCircuitOpen, pluginID)
	}
	pluginExecuted := false
	defer func() {
		h.breaker.recordResult(pluginID, token, pluginExecuted && ctx.Err() == nil, invokeErr)
	}()

	if libraryID == "" {
		libraryID = LibraryIDFromContext(ctx)
	}

	callCtx, cancel := context.WithTimeout(ctx, h.opts.Timeout)
	defer cancel()

	invSeq, stillLoaded := h.registerInFlight(pluginID, entry, cancel)
	if !stillLoaded {
		return fmt.Errorf("%w: %s", ErrModuleNotLoaded, pluginID)
	}
	defer h.unregisterInFlight(pluginID, invSeq)

	// Top-level invocations acquire from h.sem; nested depth-1 child extension
	// invocations already run inside an admitted parent invocation slot.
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
	if len(reqBytes) > h.opts.MaxInputBytes {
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

	pluginExecuted = true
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
	resp.ImageURL = pluginsurface.SanitizeImageURL(resp.ImageURL)
	if len(resp.Tags) > 64 {
		resp.Tags = resp.Tags[:64]
	}
	for i := range resp.Tags {
		resp.Tags[i] = pluginsurface.StripUnsafeMarkup(resp.Tags[i], 64)
	}
	return resp, nil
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
