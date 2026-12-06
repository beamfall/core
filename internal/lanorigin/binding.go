// Package lanorigin owns dormant, host-enrolled LAN stream bindings. It is the
// authority between an opaque plugin reference and the actual connected peer;
// no tuner connector is enabled merely by importing this package.
package lanorigin

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const bindingRandomBytes = 32

var (
	ErrInvalidBinding = errors.New("lanorigin: invalid binding")
	ErrBindingRefused = errors.New("lanorigin: binding refused")
	ErrBindingRevoked = errors.New("lanorigin: binding revoked")
	ErrBindingBusy    = errors.New("lanorigin: binding busy")
)

type Transport string

const (
	TransportHTTP Transport = "http"
	TransportTLS  Transport = "tls"
)

type Assurance string

const (
	AssuranceCryptographic Assurance = "cryptographic"
	AssuranceTrustedLAN    Assurance = "trusted-lan"
)

// Scope is the complete authority of one binding. IDs are opaque here; their
// owning subsystems validate existence before enrollment.
type Scope struct {
	ServerID  string
	PluginID  string
	LibraryID string
	DeviceID  string
}

type VerifierPolicy struct {
	ID        string
	Assurance Assurance
	// TrustedLANOptIn is deliberately separate from Assurance so a caller
	// cannot silently turn an IP-only binding into an accepted plaintext one.
	TrustedLANOptIn bool
}

type RouteRule struct {
	Method           string
	PathPrefix       string
	AllowedQueryKeys []string
}

type Policy struct {
	Routes           []RouteRule
	AllowedHeaders   []string
	MaxConcurrent    int
	MaxResponseBytes int64
	ConnectTimeout   time.Duration
	VerifyTimeout    time.Duration
	HeaderTimeout    time.Duration
	IdleTimeout      time.Duration
	MaxHeaderBytes   int
}

type Binding struct {
	ID               string
	Scope            Scope
	Version          uint64
	Epoch            uint64
	Peer             netip.AddrPort
	Zone             string
	Transport        Transport
	Verifier         VerifierPolicy
	Policy           Policy
	OperatorApproved bool
	ExpiresAt        time.Time
	RevokedAt        time.Time
}

type IssueRequest struct {
	Scope            Scope
	Peer             netip.AddrPort
	Zone             string
	Transport        Transport
	Verifier         VerifierPolicy
	Policy           Policy
	OperatorApproved bool
	ExpiresAt        time.Time
	Epoch            uint64
}

// Registry issues immutable snapshots and atomically attaches active opens to
// their revocation lifecycle. It is intentionally not wired into backups.
type Registry struct {
	lifecycle sync.Mutex
	mu        sync.Mutex
	random    io.Reader
	now       func() time.Time
	bindings  map[string]Binding
	epochs    map[Scope]uint64
	active    map[string]map[uint64]context.CancelCauseFunc
	gates     map[string]*sync.Mutex
	nextOpen  uint64
}

func NewRegistry() *Registry {
	return newRegistry(rand.Reader, time.Now)
}

func newRegistry(random io.Reader, now func() time.Time) *Registry {
	return &Registry{random: random, now: now, bindings: make(map[string]Binding), epochs: make(map[Scope]uint64), active: make(map[string]map[uint64]context.CancelCauseFunc), gates: make(map[string]*sync.Mutex)}
}

func (r *Registry) Issue(req IssueRequest) (Binding, error) {
	if err := validateIssue(req); err != nil {
		return Binding{}, err
	}
	r.lifecycle.Lock()
	defer r.lifecycle.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if !req.ExpiresAt.IsZero() && !r.now().Before(req.ExpiresAt) {
		return Binding{}, ErrInvalidBinding
	}
	if current, exists := r.epochs[req.Scope]; exists && current != req.Epoch {
		return Binding{}, ErrBindingRefused
	} else if !exists {
		r.epochs[req.Scope] = req.Epoch
	}
	for attempts := 0; attempts < 4; attempts++ {
		raw := make([]byte, bindingRandomBytes)
		if _, err := io.ReadFull(r.random, raw); err != nil {
			return Binding{}, errors.Join(ErrInvalidBinding, errors.New("random source failed"))
		}
		id := base64.RawURLEncoding.EncodeToString(raw)
		if _, exists := r.bindings[id]; exists {
			continue
		}
		binding := Binding{
			ID: id, Scope: req.Scope, Version: 1, Epoch: req.Epoch, Peer: req.Peer,
			Zone: req.Zone, Transport: req.Transport, Verifier: req.Verifier,
			Policy: clonePolicy(req.Policy), OperatorApproved: true, ExpiresAt: req.ExpiresAt.UTC(),
		}
		r.bindings[id] = binding
		r.gates[id] = &sync.Mutex{}
		return cloneBinding(binding), nil
	}
	return Binding{}, errors.Join(ErrInvalidBinding, errors.New("identifier collision"))
}

func (r *Registry) Lookup(scope Scope, id string) (Binding, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	binding, err := r.lookupLocked(scope, id)
	return cloneBinding(binding), err
}

// Acquire returns an immutable binding snapshot and a context cancelled by
// either the caller or a same-scope revocation. The active-open admission and
// snapshot happen under one lock, closing the lookup/use race.
func (r *Registry) Acquire(parent context.Context, scope Scope, id string) (Binding, context.Context, func(), error) {
	if parent == nil {
		return Binding{}, nil, nil, ErrBindingRefused
	}
	r.mu.Lock()
	binding, err := r.lookupLocked(scope, id)
	if err != nil {
		r.mu.Unlock()
		return Binding{}, nil, nil, err
	}
	active := r.active[id]
	if len(active) >= binding.Policy.MaxConcurrent {
		r.mu.Unlock()
		return Binding{}, nil, nil, ErrBindingBusy
	}
	ctx, cancel := context.WithCancelCause(parent)
	var expiry *time.Timer
	if !binding.ExpiresAt.IsZero() {
		expiry = time.AfterFunc(time.Until(binding.ExpiresAt), func() { cancel(ErrBindingRefused) })
	}
	r.nextOpen++
	openID := r.nextOpen
	if active == nil {
		active = make(map[uint64]context.CancelCauseFunc)
		r.active[id] = active
	}
	active[openID] = cancel
	r.mu.Unlock()
	var once sync.Once
	release := func() {
		once.Do(func() {
			if expiry != nil {
				expiry.Stop()
			}
			cancel(nil)
			r.mu.Lock()
			delete(r.active[id], openID)
			if len(r.active[id]) == 0 {
				delete(r.active, id)
			}
			r.mu.Unlock()
		})
	}
	return cloneBinding(binding), ctx, release, nil
}

// Revoke is an exact-version compare-and-swap. It marks the snapshot revoked
// before cancelling active opens, so no new open can enter between the two.
func (r *Registry) Revoke(scope Scope, id string, expectedVersion uint64) error {
	r.lifecycle.Lock()
	defer r.lifecycle.Unlock()
	gate := r.gate(id)
	if gate == nil {
		return ErrBindingRefused
	}
	gate.Lock()
	defer gate.Unlock()
	r.mu.Lock()
	binding, ok := r.bindings[id]
	if !ok || binding.Scope != scope || binding.Version != expectedVersion || !binding.RevokedAt.IsZero() {
		r.mu.Unlock()
		return ErrBindingRefused
	}
	binding.Version++
	binding.Epoch++
	binding.RevokedAt = r.now().UTC()
	r.bindings[id] = binding
	cancels := make([]context.CancelCauseFunc, 0, len(r.active[id]))
	for _, cancel := range r.active[id] {
		cancels = append(cancels, cancel)
	}
	r.mu.Unlock()
	for _, cancel := range cancels {
		cancel(ErrBindingRevoked)
	}
	return nil
}

// AdvanceEpoch is the host-owned policy rotation for one complete scope. Old
// bindings are marked revoked and active opens are cancelled atomically with
// publishing the new epoch; plugins never supply an epoch on lookup/open.
func (r *Registry) AdvanceEpoch(scope Scope, expected, next uint64) error {
	if !validScope(scope) || expected == 0 || next <= expected {
		return ErrBindingRefused
	}
	r.lifecycle.Lock()
	defer r.lifecycle.Unlock()
	gates := r.lockMatching(func(candidate Scope) bool { return candidate == scope })
	defer unlockGates(gates)
	r.mu.Lock()
	if r.epochs[scope] != expected {
		r.mu.Unlock()
		return ErrBindingRefused
	}
	cancels := r.revokeMatchingLocked(func(candidate Scope) bool { return candidate == scope })
	r.epochs[scope] = next
	r.mu.Unlock()
	cancelAll(cancels)
	return nil
}

// ScopeSelector names a host removal boundary. Empty trailing fields widen
// only down the declared hierarchy: server -> plugin -> Library -> device.
type ScopeSelector struct {
	ServerID  string
	PluginID  string
	LibraryID string
	DeviceID  string
}

// RevokeScope cancels and revokes every binding owned by a removed server,
// plugin, Library or device. The host, not a plugin, constructs selectors.
func (r *Registry) RevokeScope(selector ScopeSelector) (int, error) {
	if !validSelector(selector) {
		return 0, ErrBindingRefused
	}
	r.lifecycle.Lock()
	defer r.lifecycle.Unlock()
	gates := r.lockMatching(selector.matches)
	defer unlockGates(gates)
	r.mu.Lock()
	matched := 0
	for _, binding := range r.bindings {
		if binding.RevokedAt.IsZero() && selector.matches(binding.Scope) {
			matched++
		}
	}
	if matched == 0 {
		r.mu.Unlock()
		return 0, ErrBindingRefused
	}
	cancels := r.revokeMatchingLocked(selector.matches)
	r.mu.Unlock()
	cancelAll(cancels)
	return matched, nil
}

// writeIfCurrent linearizes the first credential-bearing write against epoch
// rotation and revocation. A revoke either wins before the write or waits for
// the bounded write to finish; it can never return and then permit a write.
func (r *Registry) writeIfCurrent(binding Binding, write func() error) error {
	gate := r.gate(binding.ID)
	if gate == nil {
		return ErrBindingRefused
	}
	gate.Lock()
	defer gate.Unlock()
	r.mu.Lock()
	current, ok := r.bindings[binding.ID]
	if !ok || current.Version != binding.Version || current.Epoch != binding.Epoch ||
		current.Scope != binding.Scope || !current.RevokedAt.IsZero() || r.epochs[binding.Scope] != binding.Epoch ||
		(!current.ExpiresAt.IsZero() && !r.now().Before(current.ExpiresAt)) {
		r.mu.Unlock()
		return ErrBindingRefused
	}
	r.mu.Unlock()
	return write()
}

type namedGate struct {
	id   string
	gate *sync.Mutex
}

func (r *Registry) gate(id string) *sync.Mutex {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.gates[id]
}

func (r *Registry) lockMatching(match func(Scope) bool) []namedGate {
	r.mu.Lock()
	gates := make([]namedGate, 0)
	for id, binding := range r.bindings {
		if binding.RevokedAt.IsZero() && match(binding.Scope) {
			gates = append(gates, namedGate{id: id, gate: r.gates[id]})
		}
	}
	r.mu.Unlock()
	sort.Slice(gates, func(i, j int) bool { return gates[i].id < gates[j].id })
	for _, item := range gates {
		item.gate.Lock()
	}
	return gates
}

func unlockGates(gates []namedGate) {
	for i := len(gates) - 1; i >= 0; i-- {
		gates[i].gate.Unlock()
	}
}

func (r *Registry) revokeMatchingLocked(match func(Scope) bool) []context.CancelCauseFunc {
	cancels := make([]context.CancelCauseFunc, 0)
	for id, binding := range r.bindings {
		if !binding.RevokedAt.IsZero() || !match(binding.Scope) {
			continue
		}
		binding.Version++
		binding.RevokedAt = r.now().UTC()
		r.bindings[id] = binding
		for _, cancel := range r.active[id] {
			cancels = append(cancels, cancel)
		}
	}
	return cancels
}

func cancelAll(cancels []context.CancelCauseFunc) {
	for _, cancel := range cancels {
		cancel(ErrBindingRevoked)
	}
}

func (r *Registry) lookupLocked(scope Scope, id string) (Binding, error) {
	binding, ok := r.bindings[id]
	if !ok || binding.Scope != scope || r.epochs[scope] != binding.Epoch || !validOpaqueID(id) || !binding.OperatorApproved || !binding.RevokedAt.IsZero() {
		return Binding{}, ErrBindingRefused
	}
	if !binding.ExpiresAt.IsZero() && !r.now().Before(binding.ExpiresAt) {
		return Binding{}, ErrBindingRefused
	}
	return binding, nil
}

func validateIssue(req IssueRequest) error {
	if !validScope(req.Scope) || !req.Peer.IsValid() || req.Peer.Port() == 0 || forbiddenPeer(req.Peer.Addr()) || req.Peer.Addr().Is4In6() || req.Peer.Addr().Zone() != "" || !req.OperatorApproved || req.Epoch == 0 {
		return ErrInvalidBinding
	}
	needsZone := req.Peer.Addr().Is6() && req.Peer.Addr().IsLinkLocalUnicast()
	if (needsZone && req.Zone == "") || (!needsZone && req.Zone != "") {
		return ErrInvalidBinding
	}
	if !validZone(req.Zone) || !validToken(req.Verifier.ID, 128, false) {
		return ErrInvalidBinding
	}
	switch req.Transport {
	case TransportTLS:
		if req.Verifier.Assurance != AssuranceCryptographic {
			return ErrInvalidBinding
		}
	case TransportHTTP:
		if req.Verifier.Assurance != AssuranceCryptographic &&
			(req.Verifier.Assurance != AssuranceTrustedLAN || !req.Verifier.TrustedLANOptIn) {
			return ErrInvalidBinding
		}
	default:
		return ErrInvalidBinding
	}
	if err := validatePolicy(req.Policy); err != nil {
		return err
	}
	return nil
}

func validZone(zone string) bool {
	if zone == "" {
		return true
	}
	if len(zone) > 64 || !utf8.ValidString(zone) {
		return false
	}
	for _, r := range zone {
		if r > unicode.MaxASCII || (!unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-' && r != '.') {
			return false
		}
	}
	return true
}

func validSelector(selector ScopeSelector) bool {
	if !validToken(selector.ServerID, 128, false) || !validToken(selector.PluginID, 128, true) ||
		!validToken(selector.LibraryID, 128, true) || !validToken(selector.DeviceID, 128, true) {
		return false
	}
	if selector.LibraryID != "" && selector.PluginID == "" {
		return false
	}
	if selector.DeviceID != "" && (selector.PluginID == "" || selector.LibraryID == "") {
		return false
	}
	return true
}

func (selector ScopeSelector) matches(scope Scope) bool {
	return scope.ServerID == selector.ServerID &&
		(selector.PluginID == "" || scope.PluginID == selector.PluginID) &&
		(selector.LibraryID == "" || scope.LibraryID == selector.LibraryID) &&
		(selector.DeviceID == "" || scope.DeviceID == selector.DeviceID)
}

func forbiddenPeer(addr netip.Addr) bool {
	if !addr.IsValid() || addr.IsUnspecified() || addr.IsMulticast() || addr.IsLoopback() || (!addr.IsPrivate() && !addr.IsLinkLocalUnicast()) {
		return true
	}
	return addr == netip.MustParseAddr("169.254.169.254") || addr == netip.MustParseAddr("fd00:ec2::254")
}

func validScope(scope Scope) bool {
	return validToken(scope.ServerID, 128, false) && validToken(scope.PluginID, 128, false) &&
		validToken(scope.LibraryID, 128, false) && validToken(scope.DeviceID, 128, false)
}

func validToken(value string, maximum int, emptyOK bool) bool {
	if value == "" {
		return emptyOK
	}
	if len(value) > maximum || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsSpace(r) || !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

func validOpaqueID(id string) bool {
	raw, err := base64.RawURLEncoding.DecodeString(id)
	return err == nil && len(raw) == bindingRandomBytes
}

func cloneBinding(binding Binding) Binding {
	binding.Policy = clonePolicy(binding.Policy)
	return binding
}

func clonePolicy(policy Policy) Policy {
	policy.AllowedHeaders = slices.Clone(policy.AllowedHeaders)
	policy.Routes = slices.Clone(policy.Routes)
	for i := range policy.Routes {
		policy.Routes[i].AllowedQueryKeys = slices.Clone(policy.Routes[i].AllowedQueryKeys)
	}
	return policy
}

func equalFoldAny(value string, candidates []string) bool {
	return slices.ContainsFunc(candidates, func(candidate string) bool { return strings.EqualFold(value, candidate) })
}
