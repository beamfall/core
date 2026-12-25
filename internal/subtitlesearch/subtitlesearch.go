// Package subtitlesearch finds subtitle files at online providers and fetches
// them (CORE-1690). It is domain-agnostic: a query names a file by its
// OpenSubtitles hash and size and by generic Media fields (title, year and the
// stored sequence and index ordinals), never by a domain concept.
//
// The package never builds an HTTP client. Every request goes through an
// injected Egress, which production wires onto the hardened outbound proxy, so
// tests run against recorded fixtures and a server with search disabled cannot
// reach a provider from here.
package subtitlesearch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

// Request is one outbound call a provider asks the egress seam to make.
type Request struct {
	Method string
	URL    string
	Header map[string][]string
	Body   []byte
}

// Response is the egress seam's answer, body already bounded by the seam.
type Response struct {
	StatusCode int
	Body       []byte
}

// Egress carries a provider's requests. providerID names the provider so the
// seam can apply that provider's outbound policy.
type Egress interface {
	Do(ctx context.Context, providerID string, req Request) (Response, error)
}

// Query names the file to find subtitles for. Every field but OSHash or Title
// is optional; a provider sends what it has.
type Query struct {
	// OSHash is the 16-hex OpenSubtitles hash of the file, "" when unknown.
	OSHash string
	// ByteSize is the file's size in bytes, 0 when unknown.
	ByteSize int64
	Title    string
	Year     int
	// Sequence and Index are the Media's stored structural ordinals, 0 when
	// the Library plugin stores none.
	Sequence int
	Index    int
	// Languages are lowercase language tags such as "en" or "pt-br".
	Languages []string
}

// Result is one downloadable subtitle file a provider offered.
type Result struct {
	Provider  string  `json:"provider"`
	FileID    string  `json:"fileId"`
	Language  string  `json:"language"`
	Release   string  `json:"release"`
	Rating    float64 `json:"rating"`
	Downloads int     `json:"downloads"`
	HashMatch bool    `json:"hashMatch"`
	SDH       bool    `json:"sdh"`
	Forced    bool    `json:"forced"`
}

// Provider is one online subtitle source.
type Provider interface {
	// ID is the provider's stable slug, also its outbound policy ID.
	ID() string
	// Ready reports whether the provider can make requests (it has a key).
	Ready(ctx context.Context) bool
	Search(ctx context.Context, q Query) ([]Result, error)
	// Download returns the subtitle file's bytes as subtitle text (SRT, WebVTT, or ASS/SSA).
	Download(ctx context.Context, fileID string) ([]byte, error)
}

// ProviderFactory constructs a Provider backed by the hardened egress seam
// and operator secret store.
type ProviderFactory func(egress Egress, secrets func(ref string) (string, error), userAgent string) Provider

// ProviderRegistration describes one subtitle provider and the outbound origins
// it may reach when enabled.
type ProviderRegistration struct {
	ID      string
	Origins []string
	New     ProviderFactory
}

// ProviderRegistry stores available subtitle providers keyed by lowercase slug.
type ProviderRegistry struct {
	mu      sync.RWMutex
	entries map[string]ProviderRegistration
	gens    map[string]uint64
	order   []string
	version uint64
}

type versionedRegistration struct {
	reg ProviderRegistration
	gen uint64
}

// NewProviderRegistry returns an empty subtitle provider registry.
func NewProviderRegistry() *ProviderRegistry {
	return &ProviderRegistry{
		entries: map[string]ProviderRegistration{},
		gens:    map[string]uint64{},
	}
}

// DefaultProviderRegistry returns a registry pre-seeded with built-in providers.
func DefaultProviderRegistry() *ProviderRegistry {
	reg := NewProviderRegistry()
	_ = reg.Register(ProviderRegistration{
		ID:      OpenSubtitlesID,
		Origins: append([]string{OpenSubtitlesAPIOrigin}, OpenSubtitlesDownloadOrigins...),
		New: func(egress Egress, secrets func(ref string) (string, error), userAgent string) Provider {
			key := func() (string, error) {
				if secrets == nil {
					return "", ErrNoKey
				}
				return secrets(OpenSubtitlesKeyRef)
			}
			return NewOpenSubtitles(egress, key, userAgent)
		},
	})
	return reg
}

func validateRegistration(reg ProviderRegistration) (ProviderRegistration, error) {
	id := strings.ToLower(strings.TrimSpace(reg.ID))
	if !validProviderSlug(id) {
		return ProviderRegistration{}, fmt.Errorf("invalid subtitle provider id %q", reg.ID)
	}
	if reg.New == nil {
		return ProviderRegistration{}, fmt.Errorf("subtitle provider %q constructor is required", id)
	}
	var origins []string
	for _, origin := range reg.Origins {
		trimmed := strings.TrimSpace(origin)
		if trimmed != "" {
			origins = append(origins, trimmed)
		}
	}
	if len(origins) == 0 {
		return ProviderRegistration{}, fmt.Errorf("subtitle provider %q requires at least one origin", id)
	}
	return ProviderRegistration{
		ID:      id,
		Origins: origins,
		New:     reg.New,
	}, nil
}

// Register validates and adds one subtitle provider registration.
func (r *ProviderRegistry) Register(reg ProviderRegistration) error {
	if r == nil {
		return errors.New("subtitle provider registry is nil")
	}
	normalized, err := validateRegistration(reg)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries == nil {
		r.entries = map[string]ProviderRegistration{}
	}
	if r.gens == nil {
		r.gens = map[string]uint64{}
	}
	if _, exists := r.entries[normalized.ID]; exists {
		return fmt.Errorf("duplicate subtitle provider %q", normalized.ID)
	}
	r.version++
	r.entries[normalized.ID] = normalized
	r.gens[normalized.ID] = r.version
	r.order = append(r.order, normalized.ID)
	return nil
}

// ReplacePrefix atomically replaces every registration whose normalized ID
// starts with prefix with regs. Passing an empty regs slice removes all
// registrations carrying prefix. Validation runs before any mutation so a
// rejected update leaves the registry untouched.
func (r *ProviderRegistry) ReplacePrefix(prefix string, regs []ProviderRegistration) error {
	if r == nil {
		return errors.New("subtitle provider registry is nil")
	}
	normPrefix := strings.ToLower(strings.TrimSpace(prefix))
	if normPrefix == "" {
		return errors.New("subtitle provider prefix is required")
	}
	validated := make([]ProviderRegistration, 0, len(regs))
	seen := make(map[string]struct{}, len(regs))
	for _, reg := range regs {
		normalized, err := validateRegistration(reg)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(normalized.ID, normPrefix) {
			return fmt.Errorf("subtitle provider %q does not match prefix %q", normalized.ID, normPrefix)
		}
		if _, dup := seen[normalized.ID]; dup {
			return fmt.Errorf("duplicate subtitle provider %q", normalized.ID)
		}
		seen[normalized.ID] = struct{}{}
		validated = append(validated, normalized)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries == nil {
		r.entries = map[string]ProviderRegistration{}
	}
	if r.gens == nil {
		r.gens = map[string]uint64{}
	}
	for id := range r.entries {
		if strings.HasPrefix(id, normPrefix) {
			delete(r.entries, id)
			delete(r.gens, id)
		}
	}
	kept := r.order[:0]
	for _, id := range r.order {
		if !strings.HasPrefix(id, normPrefix) {
			kept = append(kept, id)
		}
	}
	r.order = kept
	r.version++
	for _, reg := range validated {
		r.entries[reg.ID] = reg
		r.gens[reg.ID] = r.version
		r.order = append(r.order, reg.ID)
	}
	return nil
}

func (r *ProviderRegistry) snapshotVersion() uint64 {
	if r == nil {
		return 0
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.version
}

func (r *ProviderRegistry) snapshotRegistrations() (uint64, []versionedRegistration) {
	if r == nil {
		return 0, nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]versionedRegistration, 0, len(r.order))
	for _, id := range r.order {
		entry, ok := r.entries[id]
		if !ok {
			continue
		}
		entry.Origins = slices.Clone(entry.Origins)
		out = append(out, versionedRegistration{reg: entry, gen: r.gens[id]})
	}
	return r.version, out
}

// Lookup returns the registration for id, if registered.
func (r *ProviderRegistry) Lookup(id string) (ProviderRegistration, bool) {
	if r == nil {
		return ProviderRegistration{}, false
	}
	normalized := strings.ToLower(strings.TrimSpace(id))
	r.mu.RLock()
	defer r.mu.RUnlock()
	entry, ok := r.entries[normalized]
	if !ok {
		return ProviderRegistration{}, false
	}
	entry.Origins = slices.Clone(entry.Origins)
	return entry, true
}

// IDs returns registered provider IDs in registration order.
func (r *ProviderRegistry) IDs() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Clone(r.order)
}

func validProviderSlug(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			continue
		}
		if i > 0 && c == '-' {
			continue
		}
		return false
	}
	return true
}

var (
	// ErrDisabled reports that no provider (or not the named one) is enabled.
	ErrDisabled = errors.New("subtitle search is not enabled")
	// ErrNoKey reports that the provider has no API key to send.
	ErrNoKey = errors.New("subtitle provider has no API key")
	// ErrNotSubtitle reports downloaded bytes that are not recognized subtitle text.
	ErrNotSubtitle = errors.New("downloaded file is not a valid subtitle")
)

// ProviderError is a provider answering with a non-success status.
type ProviderError struct {
	Provider string
	Status   int
}

func (e *ProviderError) Error() string {
	return fmt.Sprintf("subtitle provider %s answered %d", e.Provider, e.Status)
}

// ProviderStatus is one enabled provider's readiness.
type ProviderStatus struct {
	ID    string `json:"id"`
	Ready bool   `json:"ready"`
}

type versionedProvider struct {
	provider Provider
	gen      uint64
}

// Service searches every enabled provider. A nil or empty Service is search
// disabled and makes no request.
type Service struct {
	mu           sync.RWMutex
	providers    []Provider
	dynamic      map[string][]Provider
	dynamicOrder []string
	registry     *ProviderRegistry
	egress       Egress
	secrets      func(ref string) (string, error)
	userAgent    string
	regVersion   uint64
	regOrder     []string
	regProviders map[string]versionedProvider
}

// NewService returns a Service over the enabled providers, in order.
func NewService(providers ...Provider) *Service {
	return &Service{providers: slices.Clone(providers)}
}

// NewServiceWithRegistry returns a Service that dynamically materializes
// providers from reg on change, keeping unchanged provider instances intact.
func NewServiceWithRegistry(reg *ProviderRegistry, egress Egress, secrets func(ref string) (string, error), userAgent string, staticProviders ...Provider) *Service {
	return &Service{
		providers: slices.Clone(staticProviders),
		registry:  reg,
		egress:    egress,
		secrets:   secrets,
		userAgent: userAgent,
	}
}

// SetDynamicFactoryContext configures the egress, secret lookup, and user-agent
// passed to registrations swapped in through SetDynamicProviders.
func (s *Service) SetDynamicFactoryContext(egress Egress, secrets func(ref string) (string, error), userAgent string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.egress = egress
	s.secrets = secrets
	s.userAgent = userAgent
}

// SetDynamicProviders atomically replaces every provider whose ID starts with
// prefix with providers built from regs. When the Service is backed by a
// ProviderRegistry, the registry itself is updated atomically and active
// providers follow it; otherwise the built providers are stored directly.
func (s *Service) SetDynamicProviders(prefix string, regs []ProviderRegistration) error {
	if s == nil {
		return errors.New("subtitle service is nil")
	}
	normPrefix := strings.ToLower(strings.TrimSpace(prefix))
	if normPrefix == "" {
		return errors.New("subtitle provider prefix is required")
	}
	s.mu.RLock()
	reg := s.registry
	egress := s.egress
	secrets := s.secrets
	userAgent := s.userAgent
	s.mu.RUnlock()
	if reg != nil {
		return reg.ReplacePrefix(normPrefix, regs)
	}
	validated := make([]ProviderRegistration, 0, len(regs))
	seen := make(map[string]struct{}, len(regs))
	for _, r := range regs {
		normalized, err := validateRegistration(r)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(normalized.ID, normPrefix) {
			return fmt.Errorf("subtitle provider %q does not match prefix %q", normalized.ID, normPrefix)
		}
		if _, dup := seen[normalized.ID]; dup {
			return fmt.Errorf("duplicate subtitle provider %q", normalized.ID)
		}
		seen[normalized.ID] = struct{}{}
		validated = append(validated, normalized)
	}
	built := make([]Provider, 0, len(validated))
	for _, r := range validated {
		if p := r.New(egress, secrets, userAgent); p != nil {
			built = append(built, p)
		}
	}
	return s.ReplaceProviders(normPrefix, built)
}

// ReplaceProviders atomically replaces all dynamically attached providers
// under prefix with pre-built provider instances.
func (s *Service) ReplaceProviders(prefix string, providers []Provider) error {
	if s == nil {
		return errors.New("subtitle service is nil")
	}
	normPrefix := strings.ToLower(strings.TrimSpace(prefix))
	if normPrefix == "" {
		return errors.New("subtitle provider prefix is required")
	}
	cloned := make([]Provider, 0, len(providers))
	for _, p := range providers {
		if p == nil {
			continue
		}
		id := strings.ToLower(strings.TrimSpace(p.ID()))
		if !strings.HasPrefix(id, normPrefix) {
			return fmt.Errorf("subtitle provider %q does not match prefix %q", p.ID(), normPrefix)
		}
		cloned = append(cloned, p)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dynamic == nil {
		s.dynamic = map[string][]Provider{}
	}
	if _, exists := s.dynamic[normPrefix]; !exists {
		s.dynamicOrder = append(s.dynamicOrder, normPrefix)
	}
	if len(cloned) == 0 {
		delete(s.dynamic, normPrefix)
		s.dynamicOrder = slices.DeleteFunc(s.dynamicOrder, func(p string) bool { return p == normPrefix })
		return nil
	}
	s.dynamic[normPrefix] = cloned
	return nil
}

func (s *Service) activeProviders() []Provider {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	reg := s.registry
	regVer := s.regVersion
	egress := s.egress
	secrets := s.secrets
	userAgent := s.userAgent
	s.mu.RUnlock()

	if reg != nil {
		liveVer := reg.snapshotVersion()
		if liveVer != regVer {
			snapVer, entries := reg.snapshotRegistrations()
			s.mu.RLock()
			prev := s.regProviders
			s.mu.RUnlock()
			next := make(map[string]versionedProvider, len(entries))
			order := make([]string, 0, len(entries))
			for _, entry := range entries {
				id := entry.reg.ID
				if existing, ok := prev[id]; ok && existing.gen == entry.gen && existing.provider != nil {
					next[id] = existing
					order = append(order, id)
					continue
				}
				if p := entry.reg.New(egress, secrets, userAgent); p != nil {
					next[id] = versionedProvider{provider: p, gen: entry.gen}
					order = append(order, id)
				}
			}
			s.mu.Lock()
			if s.registry == reg && s.regVersion != snapVer {
				s.regProviders = next
				s.regOrder = order
				s.regVersion = snapVer
			}
			s.mu.Unlock()
		}
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	total := len(s.providers) + len(s.regOrder)
	for _, prefix := range s.dynamicOrder {
		total += len(s.dynamic[prefix])
	}
	if total == 0 {
		return nil
	}
	out := make([]Provider, 0, total)
	out = append(out, s.providers...)
	for _, id := range s.regOrder {
		if vp, ok := s.regProviders[id]; ok && vp.provider != nil {
			out = append(out, vp.provider)
		}
	}
	for _, prefix := range s.dynamicOrder {
		out = append(out, s.dynamic[prefix]...)
	}
	return out
}

// Enabled reports whether any provider is enabled.
func (s *Service) Enabled() bool { return s != nil && len(s.activeProviders()) > 0 }

// Status lists the enabled providers and whether each can make requests.
func (s *Service) Status(ctx context.Context) []ProviderStatus {
	if s == nil {
		return nil
	}
	providers := s.activeProviders()
	out := make([]ProviderStatus, 0, len(providers))
	for _, p := range providers {
		out = append(out, ProviderStatus{ID: p.ID(), Ready: p.Ready(ctx)})
	}
	return out
}

// Search queries each ready provider and returns their results, hash matches
// first, then by download count. A provider error fails the search only when
// no provider returned results.
func (s *Service) Search(ctx context.Context, q Query) ([]Result, error) {
	providers := s.activeProviders()
	if len(providers) == 0 {
		return nil, ErrDisabled
	}
	var results []Result
	var firstErr error
	asked := false
	for _, p := range providers {
		if !p.Ready(ctx) {
			continue
		}
		asked = true
		found, err := p.Search(ctx, q)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		results = append(results, found...)
	}
	if !asked {
		return nil, ErrNoKey
	}
	if len(results) == 0 && firstErr != nil {
		return nil, firstErr
	}
	slices.SortStableFunc(results, func(a, b Result) int {
		if a.HashMatch != b.HashMatch {
			if a.HashMatch {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.Downloads, a.Downloads)
	})
	return results, nil
}

// Download fetches one file from the named provider and checks it is subtitle text.
func (s *Service) Download(ctx context.Context, providerID, fileID string) ([]byte, error) {
	providers := s.activeProviders()
	if len(providers) == 0 {
		return nil, ErrDisabled
	}
	for _, p := range providers {
		if p.ID() != providerID {
			continue
		}
		if !p.Ready(ctx) {
			return nil, ErrNoKey
		}
		body, err := p.Download(ctx, fileID)
		if err != nil {
			return nil, err
		}
		if !LooksLikeSubtitle(body) {
			return nil, ErrNotSubtitle
		}
		return body, nil
	}
	return nil, ErrDisabled
}

// LooksLikeSubtitle reports whether body is valid UTF-8 subtitle text in SRT,
// WebVTT, or ASS/SSA format with no NUL bytes.
func LooksLikeSubtitle(body []byte) bool {
	if len(body) == 0 || slices.Contains(body, 0) {
		return false
	}
	text := strings.TrimPrefix(string(body), "\ufeff")
	if !utf8.ValidString(text) {
		return false
	}
	if LooksLikeSRT(body) || looksLikeVTT(text) || looksLikeASS(text) {
		return true
	}
	return false
}

func looksLikeVTT(text string) bool {
	sawHeader := false
	for raw := range strings.Lines(text) {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if !sawHeader {
			if !strings.HasPrefix(line, "WEBVTT") {
				return false
			}
			if len(line) > len("WEBVTT") && line[len("WEBVTT")] != ' ' && line[len("WEBVTT")] != '\t' {
				return false
			}
			sawHeader = true
			if strings.Contains(line, "-->") {
				return true
			}
			continue
		}
		if vttTiming(line) {
			return true
		}
	}
	return false
}

func vttTiming(line string) bool {
	start, end, ok := strings.Cut(line, "-->")
	if !ok {
		return false
	}
	return vttStamp(strings.TrimSpace(start)) && vttStamp(firstField(end))
}

func vttStamp(s string) bool {
	clock, millis, ok := strings.Cut(strings.ReplaceAll(s, ",", "."), ".")
	if !ok || len(millis) == 0 || len(millis) > 3 || !digits(millis) {
		return false
	}
	parts := strings.Split(clock, ":")
	if len(parts) != 2 && len(parts) != 3 {
		return false
	}
	for _, part := range parts {
		if len(part) == 0 || len(part) > 2 || !digits(part) {
			return false
		}
	}
	return true
}

func looksLikeASS(text string) bool {
	return strings.Contains(text, "[Script Info]") && strings.Contains(text, "[Events]")
}

// LooksLikeSRT reports whether body is UTF-8 text with at least one SRT cue
// timing line and no NUL bytes.
func LooksLikeSRT(body []byte) bool {
	if len(body) == 0 || slices.Contains(body, 0) {
		return false
	}
	text := strings.TrimPrefix(string(body), "\ufeff")
	if !utf8.ValidString(text) {
		return false
	}
	for line := range strings.Lines(text) {
		if srtTiming(strings.TrimSpace(line)) {
			return true
		}
	}
	return false
}

// srtTiming matches "00:00:01,000 --> 00:00:02,500" loosely: two
// h:mm:ss[,.]mmm stamps around an arrow.
func srtTiming(line string) bool {
	start, end, ok := strings.Cut(line, "-->")
	if !ok {
		return false
	}
	return srtStamp(strings.TrimSpace(start)) && srtStamp(firstField(end))
}

func firstField(s string) string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func srtStamp(s string) bool {
	clock, millis, ok := strings.Cut(strings.ReplaceAll(s, ".", ","), ",")
	if !ok || len(millis) == 0 || len(millis) > 3 || !digits(millis) {
		return false
	}
	parts := strings.Split(clock, ":")
	if len(parts) != 3 {
		return false
	}
	for _, part := range parts {
		if len(part) == 0 || len(part) > 2 || !digits(part) {
			return false
		}
	}
	return true
}

func digits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
