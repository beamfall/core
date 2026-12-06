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
	mu       sync.Mutex
	random   io.Reader
	now      func() time.Time
	bindings map[string]Binding
	active   map[string]map[uint64]context.CancelCauseFunc
	nextOpen uint64
}

func NewRegistry() *Registry {
	return newRegistry(rand.Reader, time.Now)
}

func newRegistry(random io.Reader, now func() time.Time) *Registry {
	return &Registry{random: random, now: now, bindings: make(map[string]Binding), active: make(map[string]map[uint64]context.CancelCauseFunc)}
}

func (r *Registry) Issue(req IssueRequest) (Binding, error) {
	if err := validateIssue(req); err != nil {
		return Binding{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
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
		return cloneBinding(binding), nil
	}
	return Binding{}, errors.Join(ErrInvalidBinding, errors.New("identifier collision"))
}

func (r *Registry) Lookup(scope Scope, id string, expectedEpoch uint64) (Binding, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	binding, err := r.lookupLocked(scope, id, expectedEpoch)
	return cloneBinding(binding), err
}

// Acquire returns an immutable binding snapshot and a context cancelled by
// either the caller or a same-scope revocation. The active-open admission and
// snapshot happen under one lock, closing the lookup/use race.
func (r *Registry) Acquire(parent context.Context, scope Scope, id string, expectedEpoch uint64) (Binding, context.Context, func(), error) {
	if parent == nil {
		return Binding{}, nil, nil, ErrBindingRefused
	}
	r.mu.Lock()
	binding, err := r.lookupLocked(scope, id, expectedEpoch)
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

func (r *Registry) lookupLocked(scope Scope, id string, expectedEpoch uint64) (Binding, error) {
	binding, ok := r.bindings[id]
	if !ok || binding.Scope != scope || binding.Epoch != expectedEpoch || expectedEpoch == 0 || !validOpaqueID(id) || !binding.OperatorApproved || !binding.RevokedAt.IsZero() {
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
	if (req.Peer.Addr().IsLinkLocalUnicast() && req.Zone == "") || (!req.Peer.Addr().IsLinkLocalUnicast() && req.Zone != "") {
		return ErrInvalidBinding
	}
	if !validToken(req.Zone, 64, true) || !validToken(req.Verifier.ID, 128, false) {
		return ErrInvalidBinding
	}
	switch req.Transport {
	case TransportTLS:
		if req.Verifier.Assurance != AssuranceCryptographic {
			return ErrInvalidBinding
		}
	case TransportHTTP:
		if req.Verifier.Assurance != AssuranceCryptographic && !(req.Verifier.Assurance == AssuranceTrustedLAN && req.Verifier.TrustedLANOptIn) {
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
