// Package providerfetch owns opaque, host-issued capabilities for structured
// requests whose credentials must never be assembled by a plugin.
package providerfetch

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxCapabilityTTL  = 24 * time.Hour
	maxPurposes       = 16
	maxQueryFields    = 32
	maxResponseBytes  = 16 << 20
	maxRequestTimeout = 30 * time.Second
	maxConcurrent     = 8
	maxValueBytes     = 4096
	maxCapabilities   = 4096
	maxServiceActive  = 32
	maxOwnerActive    = 8
	maxOriginActive   = 8
	commitmentKeySize = 32
	// Structured fallback decoding is only a reflection guard, not a provider
	// parser. A closed depth bound prevents attacker-selected decoder stacks.
	maxAuthorityTransformDepth = 128
)

var (
	ErrInvalidCapability  = errors.New("provider fetch: invalid capability")
	ErrCapabilityDenied   = errors.New("provider fetch: capability denied")
	ErrRequestDenied      = errors.New("provider fetch: request denied")
	ErrSecretUnavailable  = errors.New("provider fetch: credential unavailable")
	ErrStaleSecretEpoch   = errors.New("provider fetch: stale secret epoch")
	ErrRequestFailed      = errors.New("provider fetch: request failed")
	ErrServiceUnavailable = errors.New("provider fetch: service unavailable")
)

var credentialKeySeparators = strings.NewReplacer("-", "", "_", "", ".", "")

type Purpose string

type ParameterRule struct {
	Required bool
	MaxBytes int
	Values   []string
}

// Schema is installed by Core. Provider code can only select its Purpose and
// supply bounded non-secret Parameters.
type Schema struct {
	Path                string
	StaticQuery         map[string]string
	Parameters          map[string]ParameterRule
	SecretQuery         map[string]string // query key -> opaque Core secret ref
	AllowedContentTypes []string
	MaxResponseBytes    int64
	Timeout             time.Duration
	MaxConcurrent       int
	MinInterval         time.Duration
}

type Binding struct {
	ServerID    string
	OwnerID     string
	PluginID    string
	LibraryID   string
	Origin      string
	SecretEpoch uint64
}

type IssueSpec struct {
	Binding   Binding
	ExpiresAt time.Time
	Purposes  map[Purpose]Schema
}

// TransportRequest is schema-validated. Only the transport assembles a URL.
type TransportRequest struct {
	Origin              string
	Path                string
	Query               map[string]string
	AllowedContentTypes []string
	MaxResponseBytes    int64
}

type Transport interface {
	CheckStructuredProviderOrigin(origin string) error
	FetchStructuredProviderDocument(context.Context, TransportRequest) ([]byte, error)
}

type SecretSource interface {
	// ResolveSecrets atomically verifies expectedEpoch and returns the named
	// values from one owner-store snapshot. A stale epoch returns no values.
	// Implementations must stop promptly when ctx is cancelled.
	// The returned map is borrowed and read-only: Service never retains or
	// mutates it. Go strings cannot be reliably zeroed, so adapters should keep
	// their own retention bounded and must not rely on the caller clearing them.
	ResolveSecrets(ctx context.Context, binding Binding, refs []string, expectedEpoch uint64) (map[string]string, error)
}

type Receipt struct {
	OriginCommitment string  `json:"originCommitment"`
	Purpose          Purpose `json:"purpose"`
	Decision         string  `json:"decision"`
	ByteCount        int64   `json:"byteCount"`
	DurationMillis   int64   `json:"durationMillis"`
}

type purposeState struct {
	schema    Schema
	active    int
	lastStart time.Time
}

type capability struct {
	binding   Binding
	expiresAt time.Time
	purposes  map[Purpose]*purposeState
	ctx       context.Context
	cancel    context.CancelFunc
}

type Service struct {
	transport     Transport
	secrets       SecretSource
	now           func() time.Time
	random        io.Reader
	commitmentKey [commitmentKeySize]byte

	mu            sync.Mutex
	capabilities  map[string]*capability
	activeTotal   int
	activeOwners  map[string]int
	activeOrigins map[string]int
}

// Client is the only value provider code receives. All authority fields stay
// private, and formatting/JSON never expose the opaque bearer ID.
type Client struct {
	service *Service
	id      string
	binding Binding
}

func (Client) String() string                 { return "providerfetch.Client{[redacted]}" }
func (c Client) GoString() string             { return c.String() }
func (c Client) Format(f fmt.State, _ rune)   { _, _ = io.WriteString(f, c.String()) }
func (Client) MarshalJSON() ([]byte, error)   { return json.Marshal("provider-fetch-client") }
func (*Service) String() string               { return "providerfetch.Service{[redacted]}" }
func (s *Service) GoString() string           { return s.String() }
func (s *Service) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, s.String()) }

func New(transport Transport, secrets SecretSource) (*Service, error) {
	return newService(transport, secrets, rand.Reader)
}

func newService(transport Transport, secrets SecretSource, random io.Reader) (*Service, error) {
	if transport == nil || secrets == nil || random == nil {
		return nil, ErrServiceUnavailable
	}
	service := &Service{
		transport:     transport,
		secrets:       secrets,
		now:           time.Now,
		random:        random,
		capabilities:  map[string]*capability{},
		activeOwners:  map[string]int{},
		activeOrigins: map[string]int{},
	}
	if _, err := io.ReadFull(random, service.commitmentKey[:]); err != nil {
		return nil, ErrServiceUnavailable
	}
	return service, nil
}

func (s *Service) Issue(spec IssueSpec) (Client, error) {
	if s == nil || s.transport == nil || s.secrets == nil {
		return Client{}, ErrInvalidCapability
	}
	now := s.now().UTC()
	binding, purposes, err := validateIssueSpec(spec, now)
	if err != nil || s.transport.CheckStructuredProviderOrigin(binding.Origin) != nil {
		return Client{}, ErrInvalidCapability
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, capability := range s.capabilities {
		if !now.Before(capability.expiresAt) {
			delete(s.capabilities, id)
			capability.cancel()
		}
	}
	if len(s.capabilities) >= maxCapabilities {
		return Client{}, ErrInvalidCapability
	}
	id := ""
	for range 4 {
		var raw [32]byte
		if _, err := io.ReadFull(s.random, raw[:]); err != nil {
			return Client{}, ErrInvalidCapability
		}
		candidate := hex.EncodeToString(raw[:])
		if _, exists := s.capabilities[candidate]; !exists {
			id = candidate
			break
		}
	}
	if id == "" {
		return Client{}, ErrInvalidCapability
	}
	capCtx, cancel := context.WithCancel(context.Background())
	s.capabilities[id] = &capability{binding: binding, expiresAt: spec.ExpiresAt.UTC(), purposes: purposes, ctx: capCtx, cancel: cancel}
	return Client{service: s, id: id, binding: binding}, nil
}

func (s *Service) Revoke(client Client) {
	if s == nil || client.service != s || client.id == "" {
		return
	}
	s.mu.Lock()
	capability := s.capabilities[client.id]
	delete(s.capabilities, client.id)
	s.mu.Unlock()
	if capability != nil {
		capability.cancel()
	}
}

func (c Client) Fetch(ctx context.Context, purpose Purpose, parameters map[string]string) ([]byte, Receipt, error) {
	if c.service == nil || ctx == nil {
		return nil, Receipt{}, ErrCapabilityDenied
	}
	return c.service.fetch(ctx, c, purpose, parameters)
}

func (s *Service) fetch(ctx context.Context, client Client, purpose Purpose, parameters map[string]string) ([]byte, Receipt, error) {
	now := s.now().UTC()
	s.mu.Lock()
	capability := s.capabilities[client.id]
	if !s.authorized(capability, client, now) {
		s.mu.Unlock()
		return nil, Receipt{}, ErrCapabilityDenied
	}
	state := capability.purposes[purpose]
	if state == nil || state.active >= state.schema.MaxConcurrent || (!state.lastStart.IsZero() && now.Sub(state.lastStart) < state.schema.MinInterval) {
		s.mu.Unlock()
		return nil, Receipt{}, ErrRequestDenied
	}
	query, err := validateParameters(state.schema, parameters)
	if err != nil {
		s.mu.Unlock()
		return nil, Receipt{}, ErrRequestDenied
	}
	if s.activeTotal >= maxServiceActive || s.activeOwners[capability.binding.OwnerID] >= maxOwnerActive ||
		s.activeOrigins[capability.binding.Origin] >= maxOriginActive {
		s.mu.Unlock()
		clearMap(query)
		return nil, Receipt{}, ErrRequestDenied
	}
	state.active++
	state.lastStart = now
	s.activeTotal++
	s.activeOwners[capability.binding.OwnerID]++
	s.activeOrigins[capability.binding.Origin]++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		state.active--
		s.activeTotal--
		decrementCounter(s.activeOwners, capability.binding.OwnerID)
		decrementCounter(s.activeOrigins, capability.binding.Origin)
		s.mu.Unlock()
	}()
	remaining := capability.expiresAt.Sub(now)
	requestCtx, cancel := linkedContext(ctx, capability.ctx, min(state.schema.Timeout, remaining))
	defer cancel()
	started := s.now()
	if requestCtx.Err() != nil {
		clearMap(query)
		return nil, Receipt{}, ErrRequestFailed
	}

	// This re-check intentionally precedes secret resolution.
	if s.transport.CheckStructuredProviderOrigin(capability.binding.Origin) != nil {
		return nil, Receipt{}, ErrRequestDenied
	}
	refs := make([]string, 0, len(state.schema.SecretQuery))
	for _, ref := range state.schema.SecretQuery {
		refs = append(refs, ref)
	}
	resolved, err := s.secrets.ResolveSecrets(requestCtx, capability.binding, refs, capability.binding.SecretEpoch)
	if requestCtx.Err() != nil {
		clearMap(query)
		return nil, Receipt{}, ErrRequestFailed
	}
	if errors.Is(err, ErrStaleSecretEpoch) {
		clearMap(query)
		return nil, Receipt{}, ErrCapabilityDenied
	}
	if err != nil || len(resolved) != len(refs) {
		clearMap(query)
		return nil, Receipt{}, ErrSecretUnavailable
	}
	for key, ref := range state.schema.SecretQuery {
		secret, ok := resolved[ref]
		if !ok || !validSecretValue(secret) {
			clearMap(query)
			return nil, Receipt{}, ErrSecretUnavailable
		}
		query[key] = secret
	}

	now = s.now().UTC()
	s.mu.Lock()
	if s.capabilities[client.id] != capability || !s.authorized(capability, client, now) {
		s.mu.Unlock()
		clearMap(query)
		return nil, Receipt{}, ErrCapabilityDenied
	}
	s.mu.Unlock()

	data, fetchErr := s.transport.FetchStructuredProviderDocument(requestCtx, TransportRequest{
		Origin: capability.binding.Origin, Path: state.schema.Path, Query: query,
		AllowedContentTypes: append([]string(nil), state.schema.AllowedContentTypes...), MaxResponseBytes: state.schema.MaxResponseBytes,
	})
	duration := s.now().Sub(started)
	requestFailed := fetchErr != nil || requestCtx.Err() != nil || int64(len(data)) > state.schema.MaxResponseBytes
	reflectedAuthority := false
	if !requestFailed {
		reflectedAuthority = responseReflectsAuthority(data, resolved, capability.binding.Origin, state.schema.AllowedContentTypes)
	}
	clearMap(query)
	if requestFailed || reflectedAuthority {
		return nil, Receipt{}, ErrRequestFailed
	}
	return data, Receipt{OriginCommitment: s.originCommitment(capability.binding.Origin), Purpose: purpose, Decision: "allowed", ByteCount: int64(len(data)), DurationMillis: boundedDuration(duration, state.schema.Timeout)}, nil
}

func (s *Service) authorized(capability *capability, client Client, now time.Time) bool {
	return capability != nil && client.service == s && client.id != "" && client.binding == capability.binding && now.Before(capability.expiresAt) && capability.ctx.Err() == nil
}

func linkedContext(parent, lifetime context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(lifetime, timeout)
	stop := context.AfterFunc(parent, cancel)
	if parent.Err() != nil {
		cancel()
	}
	return ctx, func() { stop(); cancel() }
}

func validateIssueSpec(spec IssueSpec, now time.Time) (Binding, map[Purpose]*purposeState, error) {
	binding := spec.Binding
	if !validName(binding.ServerID) || !validName(binding.OwnerID) || !validName(binding.PluginID) || !validName(binding.LibraryID) || binding.SecretEpoch == 0 || !spec.ExpiresAt.After(now) || spec.ExpiresAt.After(now.Add(maxCapabilityTTL)) || len(spec.Purposes) == 0 || len(spec.Purposes) > maxPurposes {
		return Binding{}, nil, ErrInvalidCapability
	}
	origin, err := canonicalOrigin(binding.Origin)
	if err != nil {
		return Binding{}, nil, ErrInvalidCapability
	}
	binding.Origin = origin
	purposes := make(map[Purpose]*purposeState, len(spec.Purposes))
	for purpose, schema := range spec.Purposes {
		if !validPurpose(purpose) || validateSchema(schema) != nil {
			return Binding{}, nil, ErrInvalidCapability
		}
		purposes[purpose] = &purposeState{schema: cloneSchema(schema)}
	}
	return binding, purposes, nil
}

func validateSchema(schema Schema) error {
	if !validPath(schema.Path) || len(schema.SecretQuery) == 0 || len(schema.StaticQuery)+len(schema.Parameters)+len(schema.SecretQuery) > maxQueryFields || schema.MaxResponseBytes < 1 || schema.MaxResponseBytes > maxResponseBytes || schema.Timeout <= 0 || schema.Timeout > maxRequestTimeout || schema.MaxConcurrent < 1 || schema.MaxConcurrent > maxConcurrent || schema.MinInterval < 0 || schema.MinInterval > time.Minute || len(schema.AllowedContentTypes) == 0 || len(schema.AllowedContentTypes) > 8 {
		return ErrInvalidCapability
	}
	seen := map[string]bool{}
	for key, value := range schema.StaticQuery {
		if !validQueryKey(key) || IsStructuredCredentialQueryKey(key) || !validValue(value, maxValueBytes) || seen[key] {
			return ErrInvalidCapability
		}
		seen[key] = true
	}
	for key, rule := range schema.Parameters {
		if !validQueryKey(key) || IsStructuredCredentialQueryKey(key) || seen[key] || rule.MaxBytes < 1 || rule.MaxBytes > maxValueBytes || len(rule.Values) > 32 {
			return ErrInvalidCapability
		}
		seen[key] = true
		allowed := map[string]bool{}
		for _, value := range rule.Values {
			if !validValue(value, rule.MaxBytes) || allowed[value] {
				return ErrInvalidCapability
			}
			allowed[value] = true
		}
	}
	secretRefs := map[string]bool{}
	for key, ref := range schema.SecretQuery {
		if !validQueryKey(key) || seen[key] || !validSecretRef(ref) || secretRefs[ref] {
			return ErrInvalidCapability
		}
		seen[key] = true
		secretRefs[ref] = true
	}
	contentTypes := map[string]bool{}
	for _, contentType := range schema.AllowedContentTypes {
		mediaType, params, err := mime.ParseMediaType(contentType)
		if err != nil || len(params) != 0 || mediaType != contentType || contentTypes[mediaType] {
			return ErrInvalidCapability
		}
		contentTypes[mediaType] = true
	}
	return nil
}

func validateParameters(schema Schema, parameters map[string]string) (map[string]string, error) {
	if len(parameters) > len(schema.Parameters) {
		return nil, ErrRequestDenied
	}
	query := cloneMap(schema.StaticQuery)
	for key, rule := range schema.Parameters {
		value, present := parameters[key]
		if !present {
			if rule.Required {
				return nil, ErrRequestDenied
			}
			continue
		}
		if !validValue(value, rule.MaxBytes) || len(rule.Values) > 0 && !contains(rule.Values, value) {
			return nil, ErrRequestDenied
		}
		query[key] = value
	}
	for key := range parameters {
		if _, ok := schema.Parameters[key]; !ok {
			return nil, ErrRequestDenied
		}
	}
	return query, nil
}

func canonicalOrigin(raw string) (string, error) {
	if raw == "" || len(raw) > 2048 || !utf8.ValidString(raw) || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", ErrInvalidCapability
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.RawPath != "" || parsed.Path != "" && parsed.Path != "/" {
		return "", ErrInvalidCapability
	}
	scheme, hostname := strings.ToLower(parsed.Scheme), strings.ToLower(parsed.Hostname())
	if scheme != "https" && scheme != "http" {
		return "", ErrInvalidCapability
	}
	ip := net.ParseIP(hostname)
	if hostname == "" || strings.HasSuffix(hostname, ".") || ip == nil && !asciiHostname(hostname) {
		return "", ErrInvalidCapability
	}
	port := parsed.Port()
	if port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 {
			return "", ErrInvalidCapability
		}
	}
	host := hostname
	if port != "" {
		host = net.JoinHostPort(hostname, port)
	} else if strings.Contains(hostname, ":") {
		host = "[" + hostname + "]"
	}
	return (&url.URL{Scheme: scheme, Host: host}).String(), nil
}

func asciiHostname(host string) bool {
	if len(host) > 253 || strings.Contains(host, "..") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
				return false
			}
		}
	}
	return true
}

func validPath(value string) bool {
	if value == "" || len(value) > 1024 || !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") || strings.Contains(value, "%") || strings.ContainsAny(value, "?#\\") || path.Clean(value) != value || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if r < 0x21 || r > 0x7e {
			return false
		}
	}
	return true
}

func validName(value string) bool {
	return value != "" && value == strings.TrimSpace(value) && len(value) <= 128 && utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl)
}

func validPurpose(value Purpose) bool {
	if len(value) < 1 || len(value) > 64 {
		return false
	}
	for i, r := range value {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && ((r != '-' && r != '.') || i == 0) {
			return false
		}
	}
	return true
}

func validQueryKey(value string) bool {
	if len(value) < 1 || len(value) > 64 {
		return false
	}
	for _, r := range value {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("_.-", r) {
			return false
		}
	}
	return true
}

func validSecretRef(value string) bool {
	if !validName(value) || value != path.Base(value) || strings.HasPrefix(value, ".") || strings.HasSuffix(value, ".") || strings.HasSuffix(value, " ") {
		return false
	}
	for _, r := range value {
		if r < 0x21 || r > 0x7e || strings.ContainsRune(`<>:"/\\|?*`, r) {
			return false
		}
	}
	return true
}
func validValue(value string, maxBytes int) bool {
	return len(value) <= maxBytes && utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl)
}

func validSecretValue(value string) bool {
	// Whitespace can be part of an upstream password, but an empty resolved
	// value is never a credential and must fail before the transport sees it.
	return len(value) > 0 && validValue(value, maxValueBytes)
}

// responseReflectsAuthority prevents a successful upstream body from becoming
// an authority-exfiltration path. Raw and encoder-standard comparisons cover
// normal JSON, XML and text echoes cheaply. When transformation markers are
// present, the host-declared response media type selects bounded streaming
// JSON/XML token passes that cover top-level JSON strings, a UTF-8 BOM, slash,
// Unicode, URL path/query and entity spellings without retaining a decoded
// response tree. Bodies above the purpose response cap never reach this scan.
//
// Any match fails the whole request: returning a partially redacted provider
// document would make its schema and signature semantics ambiguous.
func responseReflectsAuthority(data []byte, resolved map[string]string, origin string, allowedContentTypes []string) bool {
	for _, secret := range resolved {
		encoded, err := json.Marshal(secret)
		variants := make([]string, 0, 5)
		for _, variant := range []string{secret, url.PathEscape(secret), url.QueryEscape(secret), html.EscapeString(secret)} {
			variants = appendUniqueString(variants, variant)
		}
		if err == nil && len(encoded) > 2 {
			variants = appendUniqueString(variants, string(encoded[1:len(encoded)-1]))
		}
		for _, variant := range variants {
			if bytes.Contains(data, []byte(variant)) {
				return true
			}
			if strings.Contains(variant, "%") {
				folded := lowerPercentEscapes(variant)
				if folded != variant && bytes.Contains(data, []byte(folded)) {
					return true
				}
			}
		}
	}

	parsed, err := url.Parse(origin)
	if err != nil {
		return true
	}
	candidates := make([]string, 0, 3)
	for _, candidate := range []string{origin, parsed.Host, parsed.Hostname()} {
		candidates = appendUniqueString(candidates, strings.ToLower(candidate))
	}
	foldedData := lowerASCII(data)
	for _, candidate := range candidates {
		if candidate != "" && (bytes.Contains(foldedData, []byte(candidate)) ||
			bytes.Contains(foldedData, []byte(strings.ReplaceAll(candidate, "/", `\/`)))) {
			return true
		}
	}

	structured := trimStructuredPrefix(data)
	if contentTypeAllowsJSON(allowedContentTypes) && len(structured) > 0 &&
		(structured[0] == '{' || structured[0] == '[' || structured[0] == '"') &&
		(bytes.ContainsRune(data, '\\') || bytes.ContainsAny(data, "%+&")) {
		decoder := json.NewDecoder(bytes.NewReader(structured))
		depth := 0
		for {
			token, err := decoder.Token()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return true
			}
			if delimiter, ok := token.(json.Delim); ok {
				switch delimiter {
				case '{', '[':
					depth++
					if depth > maxAuthorityTransformDepth {
						return true
					}
				case '}', ']':
					depth--
				}
			}
			if value, ok := token.(string); ok && transformedStringReflectsAuthority(value, resolved, candidates) {
				return true
			}
		}
	}

	if contentTypeAllowsXML(allowedContentTypes) && len(structured) > 0 && structured[0] == '<' && bytes.ContainsAny(data, "%+&") {
		decoder := xml.NewDecoder(bytes.NewReader(structured))
		depth := 0
		for {
			token, err := decoder.Token()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return true
			}
			switch value := token.(type) {
			case xml.CharData:
				if transformedStringReflectsAuthority(string(value), resolved, candidates) {
					return true
				}
			case xml.StartElement:
				depth++
				if depth > maxAuthorityTransformDepth {
					return true
				}
				for _, attribute := range value.Attr {
					if transformedStringReflectsAuthority(attribute.Value, resolved, candidates) {
						return true
					}
				}
			case xml.EndElement:
				depth--
			}
		}
	}
	return false
}

func trimStructuredPrefix(data []byte) []byte {
	trimmed := bytes.TrimSpace(data)
	if bytes.HasPrefix(trimmed, []byte{0xef, 0xbb, 0xbf}) {
		trimmed = bytes.TrimSpace(trimmed[3:])
	}
	return trimmed
}

func contentTypeAllowsJSON(contentTypes []string) bool {
	for _, contentType := range contentTypes {
		if strings.HasSuffix(contentType, "/json") || strings.HasSuffix(contentType, "+json") {
			return true
		}
	}
	return false
}

func contentTypeAllowsXML(contentTypes []string) bool {
	for _, contentType := range contentTypes {
		if strings.HasSuffix(contentType, "/xml") || strings.HasSuffix(contentType, "+xml") {
			return true
		}
	}
	return false
}

func transformedStringReflectsAuthority(value string, resolved map[string]string, origins []string) bool {
	if stringReflectsAuthority(value, resolved, origins) {
		return true
	}
	if strings.Contains(value, "%") {
		if decoded, err := url.PathUnescape(value); err == nil && decoded != value && stringReflectsAuthority(decoded, resolved, origins) {
			return true
		}
	}
	if strings.ContainsAny(value, "%+") {
		if decoded, err := url.QueryUnescape(value); err == nil && decoded != value && stringReflectsAuthority(decoded, resolved, origins) {
			return true
		}
	}
	if strings.Contains(value, "&") {
		if decoded := html.UnescapeString(value); decoded != value && stringReflectsAuthority(decoded, resolved, origins) {
			return true
		}
	}
	return false
}

func stringReflectsAuthority(value string, resolved map[string]string, origins []string) bool {
	for _, secret := range resolved {
		if strings.Contains(value, secret) {
			return true
		}
	}
	folded := lowerASCII([]byte(value))
	for _, origin := range origins {
		if origin != "" && bytes.Contains(folded, []byte(origin)) {
			return true
		}
	}
	return false
}

func lowerPercentEscapes(value string) string {
	folded := []byte(value)
	for index := 0; index+2 < len(folded); index++ {
		if folded[index] != '%' {
			continue
		}
		for offset := 1; offset <= 2; offset++ {
			if folded[index+offset] >= 'A' && folded[index+offset] <= 'F' {
				folded[index+offset] += 'a' - 'A'
			}
		}
		index += 2
	}
	return string(folded)
}

func appendUniqueString(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

// lowerASCII returns data without allocating when it is already folded. Origin
// syntax is ASCII, so a single optional copy lets the standard byte search do
// the large-body work instead of a quadratic case-insensitive scan.
func lowerASCII(data []byte) []byte {
	for index, value := range data {
		if value < 'A' || value > 'Z' {
			continue
		}
		folded := bytes.Clone(data)
		for offset := index; offset < len(folded); offset++ {
			if folded[offset] >= 'A' && folded[offset] <= 'Z' {
				folded[offset] += 'a' - 'A'
			}
		}
		return folded
	}
	return data
}

func (s *Service) originCommitment(origin string) string {
	mac := hmac.New(sha256.New, s.commitmentKey[:])
	_, _ = mac.Write([]byte(origin))
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

func decrementCounter(counters map[string]int, key string) {
	if counters[key] <= 1 {
		delete(counters, key)
		return
	}
	counters[key]--
}

func normalizedCredentialQueryKey(key string) string {
	return credentialKeySeparators.Replace(strings.ToLower(key))
}

// IsPublicCredentialQueryKey preserves the public document fetcher's
// credential-key policy. Keys outside this closed historical denylist may be
// legitimate provider pagination or selector fields, so structured provider
// hardening must not silently broaden this public compatibility boundary.
func IsPublicCredentialQueryKey(key string) bool {
	normalized := normalizedCredentialQueryKey(key)
	switch normalized {
	case "token", "privatetoken", "feedtoken", "accesstoken", "refreshtoken", "authtoken", "bearertoken",
		"idtoken", "apitoken", "oauthtoken", "securitytoken", "sessiontoken", "clienttoken",
		"usertoken", "xauthtoken", "personaltoken",
		"jwt", "auth", "authorization", "credential", "credentials",
		"apikey", "xapikey", "key", "accesskey", "accesskeyid", "subscriptionkey",
		"authkey", "clientkey", "userkey",
		"secret", "secretkey", "apisecret", "accesssecret", "clientsecret", "oauthtokensecret",
		"password", "passwd", "pass", "pwd", "sessionid", "sig", "signature",
		"xamzcredential", "xamzsecuritytoken", "xamzsignature",
		"xgoogcredential", "xgoogsignature":
		return true
	}
	return strings.HasSuffix(normalized, "secret") ||
		strings.HasSuffix(normalized, "password") ||
		strings.HasSuffix(normalized, "passwd") ||
		strings.HasSuffix(normalized, "credential") ||
		strings.HasSuffix(normalized, "credentials")
}

// IsStructuredCredentialQueryKey is deliberately stricter than the public
// URL classifier: provider schema StaticQuery and Parameters are declared
// non-secret, so every credential-shaped alias must use SecretQuery instead.
func IsStructuredCredentialQueryKey(key string) bool {
	normalized := normalizedCredentialQueryKey(key)
	if IsPublicCredentialQueryKey(key) {
		return true
	}
	switch normalized {
	case "username", "user":
		return true
	}
	return strings.HasSuffix(normalized, "token")
}

func boundedDuration(value, limit time.Duration) int64 {
	millis := value.Milliseconds()
	if millis < 0 {
		return 0
	}
	return min(millis, limit.Milliseconds())
}

func cloneMap(source map[string]string) map[string]string {
	cloned := make(map[string]string, len(source))
	for key, value := range source {
		cloned[key] = value
	}
	return cloned
}

func clearMap(values map[string]string) {
	for key := range values {
		values[key] = ""
		delete(values, key)
	}
}

func cloneSchema(schema Schema) Schema {
	schema.StaticQuery, schema.SecretQuery = cloneMap(schema.StaticQuery), cloneMap(schema.SecretQuery)
	schema.AllowedContentTypes = append([]string(nil), schema.AllowedContentTypes...)
	parameters := make(map[string]ParameterRule, len(schema.Parameters))
	for key, rule := range schema.Parameters {
		rule.Values = append([]string(nil), rule.Values...)
		parameters[key] = rule
	}
	schema.Parameters = parameters
	return schema
}

func contains(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}
