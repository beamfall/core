package integrationhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/causation"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// CapabilityExtensionsV1 is advertised during Host API handshake negotiation
// when the Core broker seam (Deps.Extensions) is active for this worker.
const CapabilityExtensionsV1 = "extensions-v1"

// ErrExtensionUnavailable reports that an extension slot, broker, or target
// child worker is not active.
var ErrExtensionUnavailable = errors.New("integrationhost: extension unavailable")

// ErrExtensionPolicy reports a depth-1, cycle, payload, timeout, or concurrency
// policy refusal on a Core-brokered extension call.
var ErrExtensionPolicy = errors.New("integrationhost: extension policy violation")

// ExtensionBinding describes one active parent-to-child extension slot binding
// exposed by Core to the parent worker.
type ExtensionBinding struct {
	ParentPluginID       string                        `json:"parentPluginID"`
	ExtensionPointID     string                        `json:"extensionPointID"`
	ChildPluginID        string                        `json:"childPluginID"`
	Interface            string                        `json:"interface"`
	InterfaceVersion     string                        `json:"interfaceVersion"`
	PermissionCeiling    []string                      `json:"permissionCeiling,omitempty"`
	RequestedPermissions []string                      `json:"requestedPermissions,omitempty"`
	MaxPayloadBytes      int                           `json:"maxPayloadBytes,omitempty"`
	CallTimeoutSeconds   int                           `json:"callTimeoutSeconds,omitempty"`
	MaxConcurrentCalls   int                           `json:"maxConcurrentCalls,omitempty"`
	ResourceCeiling      *plugin.ExtensionResourceSpec `json:"resourceCeiling,omitempty"`
	RequiredResources    *plugin.ExtensionResourceSpec `json:"requiredResources,omitempty"`
}

// ExtensionInvokeRequest is one Core-brokered call from a parent worker into a
// bound child worker's extension slot handler.
type ExtensionInvokeRequest struct {
	ParentPluginID   string          `json:"parentPluginID"`
	ExtensionPointID string          `json:"extensionPointID"`
	ChildPluginID    string          `json:"childPluginID"`
	Payload          json.RawMessage `json:"payload,omitempty"`
	Causation        causation.Token `json:"causationToken,omitempty"`
}

// ExtensionInvokeResponse is the child worker's bounded JSON reply.
type ExtensionInvokeResponse struct {
	ChildPluginID string          `json:"childPluginID"`
	Payload       json.RawMessage `json:"payload,omitempty"`
}

// ExtensionBroker is the Core-owned mediator between parent workers and bound
// child workers. Parents never connect to child workers directly; every call
// crosses the Host API broker so depth, cycle, payload, timeout, concurrency,
// grant attenuation, causation, and audit remain enforced by Core.
type ExtensionBroker interface {
	ListExtensions(ctx context.Context, parentPluginID string) ([]ExtensionBinding, error)
	InvokeExtension(ctx context.Context, req ExtensionInvokeRequest) (ExtensionInvokeResponse, error)
}

// ExtensionInvoker delivers one Core-brokered extension invocation to a live
// child worker supervisor.
type ExtensionInvoker interface {
	HandleExtension(ctx context.Context, childPluginID, extensionPointID string, payload json.RawMessage, token causation.Token) (json.RawMessage, error)
}

// ScopedGrantSource optionally overrides Grant.libraryFilter when a child
// worker's effective Reveal scope must intersect both parent and child bindings.
type ScopedGrantSource interface {
	EffectiveLibraryFilter(ctx context.Context, pluginID string, grant Grant) (store.LibraryFilter, bool, error)
}

// AttenuatedGrantSource wraps a child worker's GrantSource and intersects every
// permission and Reveal scope with its parent worker, the declared slot ceiling,
// and the binding's requested permissions (5-way intersection).
type AttenuatedGrantSource struct {
	Parent         ManifestGrantSource
	Child          ManifestGrantSource
	Profiles       ProfileLibraryReader
	ParentPluginID string
	ChildPluginID  string
	Binding        ExtensionBinding
}

// DeclaredPermissions returns the 4-way permission intersection of:
// child declared ∩ parent declared ∩ slot permissionCeiling ∩ binding requestedPermissions.
func (a AttenuatedGrantSource) DeclaredPermissions(ctx context.Context, pluginID string) ([]string, error) {
	if pluginID != a.ChildPluginID || a.Parent == nil || a.Child == nil || a.ParentPluginID == "" || a.ChildPluginID == "" {
		return nil, fmt.Errorf("%w: attenuated manifest unavailable", ErrPermissionDenied)
	}
	parentDeclared, err := a.Parent.DeclaredPermissions(ctx, a.ParentPluginID)
	if err != nil {
		return nil, err
	}
	childDeclared, err := a.Child.DeclaredPermissions(ctx, a.ChildPluginID)
	if err != nil {
		return nil, err
	}
	allowed := intersectPermissionSets(childDeclared, parentDeclared, a.Binding.PermissionCeiling, a.Binding.RequestedPermissions)
	return allowed, nil
}

// Grants returns only grants that sit within the attenuated declared set AND are
// simultaneously approved on both parent and child grants (5-way intersection).
func (a AttenuatedGrantSource) Grants(ctx context.Context, pluginID string) ([]Grant, error) {
	declared, err := a.DeclaredPermissions(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	allowedSet := make(map[string]bool, len(declared))
	for _, kind := range declared {
		allowedSet[kind] = true
	}
	parentGrants, err := a.Parent.Grants(ctx, a.ParentPluginID)
	if err != nil {
		return nil, err
	}
	childGrants, err := a.Child.Grants(ctx, a.ChildPluginID)
	if err != nil {
		return nil, err
	}
	parentByKind := make(map[string]Grant, len(parentGrants))
	for _, g := range parentGrants {
		parentByKind[g.Kind] = g
	}
	childByKind := make(map[string]Grant, len(childGrants))
	for _, g := range childGrants {
		childByKind[g.Kind] = g
	}

	out := make([]Grant, 0, len(declared))
	for _, kind := range declared {
		if !allowedSet[kind] {
			continue
		}
		pg, okP := parentByKind[kind]
		cg, okC := childByKind[kind]
		if !okP || !okC || !pg.Approved || !cg.Approved {
			continue
		}
		effective, ok := attenuateGrantPair(a.ChildPluginID, kind, pg, cg)
		if !ok {
			continue
		}
		out = append(out, effective)
	}
	return out, nil
}

// EffectiveLibraryFilter computes the strict parent ∩ child Reveal LibraryFilter
// for an attenuated grant. Revealed is never set.
func (a AttenuatedGrantSource) EffectiveLibraryFilter(ctx context.Context, pluginID string, grant Grant) (store.LibraryFilter, bool, error) {
	if pluginID != a.ChildPluginID || a.Parent == nil || a.Child == nil {
		return store.LibraryFilter{}, true, nil
	}
	parentGrants, err := a.Parent.Grants(ctx, a.ParentPluginID)
	if err != nil {
		return store.LibraryFilter{}, false, err
	}
	childGrants, err := a.Child.Grants(ctx, a.ChildPluginID)
	if err != nil {
		return store.LibraryFilter{}, false, err
	}
	pg, okP := findApprovedGrant(parentGrants, grant.Kind)
	cg, okC := findApprovedGrant(childGrants, grant.Kind)
	if !okP || !okC {
		return store.LibraryFilter{}, true, nil
	}
	pf, err := resolveGrantFilterForSource(ctx, a.Parent, a.Profiles, a.ParentPluginID, pg)
	if err != nil {
		return store.LibraryFilter{}, false, err
	}
	cf, err := resolveGrantFilterForSource(ctx, a.Child, a.Profiles, a.ChildPluginID, cg)
	if err != nil {
		return store.LibraryFilter{}, false, err
	}
	return intersectLibraryFilters(pf, cf), true, nil
}

func resolveGrantFilterForSource(ctx context.Context, src GrantSource, profiles ProfileLibraryReader, pluginID string, g Grant) (store.LibraryFilter, error) {
	if scoped, ok := src.(ScopedGrantSource); ok {
		filter, handled, err := scoped.EffectiveLibraryFilter(ctx, pluginID, g)
		if err != nil {
			return store.LibraryFilter{}, err
		}
		if handled {
			filter.Revealed = false
			return filter, nil
		}
	}
	if g.AllLibraries {
		return g.libraryFilter(nil), nil
	}
	if g.BoundProfileID == "" {
		return g.libraryFilter(nil), nil
	}
	if profiles == nil {
		return store.LibraryFilter{}, fmt.Errorf("%w: profile binding unavailable", ErrPermissionDenied)
	}
	profile, err := profiles.Profile(ctx, g.BoundProfileID)
	if err != nil {
		return store.LibraryFilter{}, err
	}
	return g.libraryFilter(profile.Library), nil
}

func findApprovedGrant(grants []Grant, kind string) (Grant, bool) {
	for _, g := range grants {
		if g.Kind == kind && g.Approved {
			return g, true
		}
	}
	return Grant{}, false
}

func attenuateGrantPair(childID, kind string, pg, cg Grant) (Grant, bool) {
	if err := validateGrant(pg); err != nil {
		return Grant{}, false
	}
	if err := validateGrant(cg); err != nil {
		return Grant{}, false
	}
	if RequiresBoundProfile(kind) {
		if pg.BoundProfileID == "" || pg.AllLibraries || cg.BoundProfileID == "" || cg.AllLibraries || pg.BoundProfileID != cg.BoundProfileID {
			return Grant{}, false
		}
		return Grant{
			PluginID:       childID,
			Kind:           kind,
			Approved:       true,
			BoundProfileID: cg.BoundProfileID,
		}, true
	}
	if pg.AllLibraries && cg.AllLibraries {
		return Grant{
			PluginID:     childID,
			Kind:         kind,
			Approved:     true,
			AllLibraries: true,
		}, true
	}
	boundProfile := cg.BoundProfileID
	if boundProfile == "" {
		boundProfile = pg.BoundProfileID
	}
	return Grant{
		PluginID:       childID,
		Kind:           kind,
		Approved:       true,
		BoundProfileID: boundProfile,
	}, true
}

func intersectPermissionSets(sets ...[]string) []string {
	if len(sets) == 0 {
		return nil
	}
	counts := map[string]int{}
	for _, list := range sets {
		seen := make(map[string]bool, len(list))
		for _, item := range list {
			if item == "" || seen[item] {
				continue
			}
			seen[item] = true
			counts[item]++
		}
	}
	var out []string
	for item, c := range counts {
		if c == len(sets) {
			out = append(out, item)
		}
	}
	sort.Strings(out)
	return out
}

func intersectLibraryFilters(a, b store.LibraryFilter) store.LibraryFilter {
	if a.AllLibraries && b.AllLibraries {
		return store.LibraryFilter{AllLibraries: true, Revealed: false}
	}
	if a.AllLibraries {
		ids := slices.Clone(b.AllowedIDs)
		slices.Sort(ids)
		return store.LibraryFilter{AllowedIDs: ids, Revealed: false}
	}
	if b.AllLibraries {
		ids := slices.Clone(a.AllowedIDs)
		slices.Sort(ids)
		return store.LibraryFilter{AllowedIDs: ids, Revealed: false}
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
	slices.Sort(out)
	return store.LibraryFilter{AllowedIDs: out, Revealed: false}
}

type activeExtensionDepthKey struct{}

// LocalExtensionBroker routes extension discovery and invocation inside one
// Beamfall server process, enforcing depth-1 composition, cycle prevention,
// active bindings, payload caps, wall-clock timeouts, and slot concurrency caps.
type LocalExtensionBroker struct {
	mu             sync.RWMutex
	bindings       map[string]ExtensionBinding
	children       map[string]bool
	invokers       map[string]ExtensionInvoker
	semaphores     map[string]chan struct{}
	activeChildren map[string]int
}

// NewLocalExtensionBroker constructs an empty LocalExtensionBroker.
func NewLocalExtensionBroker() *LocalExtensionBroker {
	return &LocalExtensionBroker{
		bindings:       map[string]ExtensionBinding{},
		children:       map[string]bool{},
		invokers:       map[string]ExtensionInvoker{},
		semaphores:     map[string]chan struct{}{},
		activeChildren: map[string]int{},
	}
}

// RegisterBinding registers one validated active parent-to-child binding.
func (b *LocalExtensionBroker) RegisterBinding(binding ExtensionBinding) error {
	if strings.TrimSpace(binding.ParentPluginID) == "" ||
		strings.TrimSpace(binding.ExtensionPointID) == "" ||
		strings.TrimSpace(binding.ChildPluginID) == "" {
		return fmt.Errorf("%w: extension binding IDs must be non-empty", ErrExtensionPolicy)
	}
	if binding.ParentPluginID == binding.ChildPluginID {
		return fmt.Errorf("%w: self-extension rejected (%s)", ErrExtensionPolicy, binding.ParentPluginID)
	}
	maxPayload := clampCap(binding.MaxPayloadBytes, plugin.MaxExtensionPayloadBytes)
	timeoutSec := clampCap(binding.CallTimeoutSeconds, plugin.MaxExtensionTimeoutSeconds)
	maxConc := clampCap(binding.MaxConcurrentCalls, plugin.MaxExtensionConcurrentCalls)

	normalized := binding
	normalized.MaxPayloadBytes = maxPayload
	normalized.CallTimeoutSeconds = timeoutSec
	normalized.MaxConcurrentCalls = maxConc
	normalized.PermissionCeiling = slices.Clone(binding.PermissionCeiling)
	normalized.RequestedPermissions = slices.Clone(binding.RequestedPermissions)

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.children[normalized.ParentPluginID] {
		return fmt.Errorf("%w: parent %q already acts as a child extension (depth-1)", ErrExtensionPolicy, normalized.ParentPluginID)
	}
	for _, existing := range b.bindings {
		if existing.ParentPluginID == normalized.ChildPluginID {
			return fmt.Errorf("%w: child %q already acts as an extension parent (depth-1/cycle)", ErrExtensionPolicy, normalized.ChildPluginID)
		}
	}
	key := bindingKey(normalized.ParentPluginID, normalized.ExtensionPointID, normalized.ChildPluginID)
	b.bindings[key] = normalized
	b.children[normalized.ChildPluginID] = true
	slotKey := normalized.ParentPluginID + "\x00" + normalized.ExtensionPointID
	if _, exists := b.semaphores[slotKey]; !exists {
		b.semaphores[slotKey] = make(chan struct{}, maxConc)
	}
	return nil
}

// RemoveBindings unregisters every binding in which childPluginID is the
// child, so a retired or rewired worker generation leaves no stale bindings
// behind. Slot semaphores stay, since other children may share them.
func (b *LocalExtensionBroker) RemoveBindings(childPluginID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for key, binding := range b.bindings {
		if binding.ChildPluginID == childPluginID {
			delete(b.bindings, key)
		}
	}
	delete(b.children, childPluginID)
}

// SetInvoker attaches or clears the live ExtensionInvoker for childPluginID.
func (b *LocalExtensionBroker) SetInvoker(childPluginID string, invoker ExtensionInvoker) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if invoker == nil {
		delete(b.invokers, childPluginID)
		return
	}
	b.invokers[childPluginID] = invoker
}

// ListExtensions returns all active bindings owned by parentPluginID.
func (b *LocalExtensionBroker) ListExtensions(_ context.Context, parentPluginID string) ([]ExtensionBinding, error) {
	if strings.TrimSpace(parentPluginID) == "" {
		return nil, fmt.Errorf("%w: parent plugin ID required", ErrExtensionPolicy)
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	var out []ExtensionBinding
	for _, binding := range b.bindings {
		if binding.ParentPluginID != parentPluginID {
			continue
		}
		out = append(out, binding)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ExtensionPointID != out[j].ExtensionPointID {
			return out[i].ExtensionPointID < out[j].ExtensionPointID
		}
		return out[i].ChildPluginID < out[j].ChildPluginID
	})
	return out, nil
}

// InvokeExtension brokers one call from req.ParentPluginID to req.ChildPluginID.
func (b *LocalExtensionBroker) InvokeExtension(ctx context.Context, req ExtensionInvokeRequest) (ExtensionInvokeResponse, error) {
	if ctx.Value(activeExtensionDepthKey{}) != nil {
		return ExtensionInvokeResponse{}, fmt.Errorf("%w: nested extension invocations forbidden (depth-1)", ErrExtensionPolicy)
	}
	if strings.TrimSpace(req.ParentPluginID) == "" || strings.TrimSpace(req.ExtensionPointID) == "" || strings.TrimSpace(req.ChildPluginID) == "" {
		return ExtensionInvokeResponse{}, fmt.Errorf("%w: extension invoke requires parent, slot, and child IDs", ErrExtensionPolicy)
	}
	if req.ParentPluginID == req.ChildPluginID {
		return ExtensionInvokeResponse{}, fmt.Errorf("%w: self-extension invocation forbidden (%s)", ErrExtensionPolicy, req.ParentPluginID)
	}

	b.mu.Lock()
	if b.activeChildren[req.ParentPluginID] > 0 || b.children[req.ParentPluginID] {
		b.mu.Unlock()
		return ExtensionInvokeResponse{}, fmt.Errorf("%w: child worker %q cannot invoke extensions (depth-1)", ErrExtensionPolicy, req.ParentPluginID)
	}
	key := bindingKey(req.ParentPluginID, req.ExtensionPointID, req.ChildPluginID)
	binding, ok := b.bindings[key]
	if !ok {
		b.mu.Unlock()
		return ExtensionInvokeResponse{}, fmt.Errorf("%w: no active binding (%s, %s, %s)", ErrExtensionUnavailable, req.ParentPluginID, req.ExtensionPointID, req.ChildPluginID)
	}
	if len(req.Payload) > binding.MaxPayloadBytes {
		b.mu.Unlock()
		return ExtensionInvokeResponse{}, fmt.Errorf("%w: extension request payload %d exceeds ceiling %d", ErrExtensionPolicy, len(req.Payload), binding.MaxPayloadBytes)
	}
	invoker := b.invokers[req.ChildPluginID]
	if invoker == nil {
		b.mu.Unlock()
		return ExtensionInvokeResponse{}, fmt.Errorf("%w: extension worker %q not connected", ErrExtensionUnavailable, req.ChildPluginID)
	}
	slotKey := req.ParentPluginID + "\x00" + req.ExtensionPointID
	sem := b.semaphores[slotKey]
	b.activeChildren[req.ChildPluginID]++
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		if b.activeChildren[req.ChildPluginID] <= 1 {
			delete(b.activeChildren, req.ChildPluginID)
		} else {
			b.activeChildren[req.ChildPluginID]--
		}
		b.mu.Unlock()
	}()

	if sem != nil {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		case <-ctx.Done():
			return ExtensionInvokeResponse{}, ctx.Err()
		}
	}

	timeout := time.Duration(binding.CallTimeoutSeconds) * time.Second
	callCtx, cancel := context.WithTimeout(context.WithValue(ctx, activeExtensionDepthKey{}, true), timeout)
	defer cancel()

	reply, err := invoker.HandleExtension(callCtx, req.ChildPluginID, req.ExtensionPointID, req.Payload, req.Causation)
	if err != nil {
		return ExtensionInvokeResponse{}, err
	}
	if len(reply) > binding.MaxPayloadBytes {
		return ExtensionInvokeResponse{}, fmt.Errorf("%w: extension response payload %d exceeds ceiling %d", ErrExtensionPolicy, len(reply), binding.MaxPayloadBytes)
	}
	return ExtensionInvokeResponse{ChildPluginID: req.ChildPluginID, Payload: reply}, nil
}

func bindingKey(parentID, slotID, childID string) string {
	return parentID + "\x00" + slotID + "\x00" + childID
}

func clampCap(value, ceiling int) int {
	if value <= 0 || value > ceiling {
		return ceiling
	}
	return value
}
