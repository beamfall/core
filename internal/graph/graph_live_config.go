package graph

import (
	"context"
	"net/url"
	"slices"
	"strings"

	sdk "github.com/beamfall/plugin-sdk"
	"golang.org/x/net/http/httpguts"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// Live source configuration bounds (ADR-0244 D4/D6). The whole document must
// stay under the secret store's live-source read cap, so each piece is capped
// well inside it.
const (
	maxLiveSourceURLBytes         = 4096
	maxLiveSourceHeaders          = 16
	maxLiveSourceHeaderNameBytes  = 128
	maxLiveSourceHeaderValueBytes = 4096
	maxLiveSourceGroups           = 200
	maxLiveSourceGroupBytes       = 200
)

// LiveSourceHeader is one request header sent when fetching a live source's
// documents. Header values are credentials: they ride the wire inbound only.
type LiveSourceHeader struct {
	Name  string
	Value string
}

// LiveSourceConfig is the owner-entered locator for a live Library: an http or
// https lineup document, an optional schedule document, optional request
// headers and an optional group filter. Every field is secret-store material;
// none is persisted to the catalog, logged or returned (ADR-0244 D4).
type LiveSourceConfig struct {
	PlaylistURL string
	GuideURL    string
	Headers     []LiveSourceHeader
	Groups      []string
}

// String never prints locators or header values, so an accidental %v in a
// log line or error cannot leak them.
func (c LiveSourceConfig) String() string { return "graph.LiveSourceConfig{redacted}" }

// GoString keeps %#v redacted as well.
func (c LiveSourceConfig) GoString() string { return c.String() }

// LiveSourceConfigStore is the write seam the app wires to the platform
// secret store. Implementations must not quote config values in errors.
type LiveSourceConfigStore interface {
	SetLiveSourceConfig(ctx context.Context, pluginID string, libraryID store.LibraryID, config LiveSourceConfig) error
	LiveSourceConfigured(ctx context.Context, pluginID string, libraryID store.LibraryID) (bool, error)
}

// LiveSourceConfigStatus is everything the Console may learn about a stored
// live source configuration: whether one exists. Values are never echoed.
type LiveSourceConfigStatus struct {
	LibraryID  string `json:"libraryID"`
	Configured bool   `json:"configured"`
}

// liveSourceLibrary resolves a visible Library bound to an active plugin that
// declares the live-source feature, returning its plugin ID.
func (h *Handler) liveSourceLibrary(ctx context.Context, scope auth.Scope, req request) (store.LibraryID, string, error) {
	libraryID := store.LibraryID(trimmedVariable(req, "libraryID"))
	if libraryID == "" {
		return "", "", clientError("libraryID is required")
	}
	visible, err := h.visibleLibrary(ctx, scope, libraryID)
	if err != nil {
		return "", "", err
	}
	if !visible {
		return "", "", clientError("unknown library")
	}
	pluginID, err := h.store.LibraryPluginID(ctx, libraryID)
	if err != nil {
		return "", "", err
	}
	if !h.pluginDeclaresLiveSource(pluginID) {
		return "", "", clientError("this library does not take a live source")
	}
	return libraryID, pluginID, nil
}

// pluginDeclaresLiveSource reports whether pluginID names an active bundle
// declaring the live-source feature.
func (h *Handler) pluginDeclaresLiveSource(pluginID string) bool {
	if pluginID == "" || h.pluginSuppressed(plugin.ID(pluginID)) {
		return false
	}
	return bundleDeclaresLiveSource(h.plugins, pluginID)
}

// liveSourceRefusesRoots reports whether a Library of pluginID must have no
// roots. It reads every shipped bundle, active or not, so deactivating the
// plugin cannot open a window to give its Libraries folders.
func (h *Handler) liveSourceRefusesRoots(pluginID string) bool {
	return pluginID != "" && bundleDeclaresLiveSource(h.consolePlugins(), pluginID)
}

func bundleDeclaresLiveSource(registry *plugin.Registry, pluginID string) bool {
	if registry == nil {
		return false
	}
	bundle, ok := registry.Bundle(plugin.ID(pluginID))
	return ok && slices.Contains(bundle.FeatureEligibility, plugin.FeatureLiveSource)
}

// liveSourceConfig is the manager-Console status read for one live Library.
func (h *Handler) liveSourceConfig(ctx context.Context, scope auth.Scope, req request) (LiveSourceConfigStatus, error) {
	if h.liveSourceConfigs == nil {
		return LiveSourceConfigStatus{}, clientError("live source configuration is unavailable on this server")
	}
	libraryID, pluginID, err := h.liveSourceLibrary(ctx, scope, req)
	if err != nil {
		return LiveSourceConfigStatus{}, err
	}
	configured, err := h.liveSourceConfigs.LiveSourceConfigured(ctx, pluginID, libraryID)
	if err != nil {
		return LiveSourceConfigStatus{}, clientError("live source configuration could not be read")
	}
	return LiveSourceConfigStatus{LibraryID: string(libraryID), Configured: configured}, nil
}

// setLiveSourceConfig is the manager-Console mutation that stores a live
// Library's source locator in the secret store (ADR-0244 D6). It replaces any
// saved configuration whole. Inputs are validated before anything is written;
// error messages name the field, never its value.
func (h *Handler) setLiveSourceConfig(ctx context.Context, scope auth.Scope, req request) (LiveSourceConfigStatus, error) {
	if h.liveSourceConfigs == nil {
		return LiveSourceConfigStatus{}, clientError("live source configuration is unavailable on this server")
	}
	libraryID, pluginID, err := h.liveSourceLibrary(ctx, scope, req)
	if err != nil {
		return LiveSourceConfigStatus{}, err
	}
	config, err := parseLiveSourceConfig(req)
	if err != nil {
		return LiveSourceConfigStatus{}, err
	}
	if err := h.liveSourceConfigs.SetLiveSourceConfig(ctx, pluginID, libraryID, config); err != nil {
		// The store error may come from the filesystem; keep it off the wire.
		return LiveSourceConfigStatus{}, clientError("live source configuration could not be saved")
	}
	if err := h.logActivity(ctx, scope, store.ActivityConfigUpdate, "live-source", string(libraryID), libraryID); err != nil {
		return LiveSourceConfigStatus{}, err
	}
	return LiveSourceConfigStatus{LibraryID: string(libraryID), Configured: true}, nil
}

func parseLiveSourceConfig(req request) (LiveSourceConfig, error) {
	v := newVars(req)
	playlistURL, _ := v.String("playlistURL")
	guideURL, _ := v.String("guideURL")
	groups, _ := v.StringList("groups", "group names")
	if err := v.Err(); err != nil {
		return LiveSourceConfig{}, err
	}
	// The playlist is checked before the headers are read, as before the
	// validator was shared with createLibrary.
	if strings.TrimSpace(playlistURL) == "" {
		return LiveSourceConfig{}, clientError("playlistURL is required")
	}
	headers, err := parseLiveSourceHeaders(req)
	if err != nil {
		return LiveSourceConfig{}, err
	}
	config, problem := validateLiveSourceConfig(playlistURL, guideURL, headers, groups)
	if problem != nil {
		return LiveSourceConfig{}, problem.err
	}
	return config, nil
}

// liveSourcePart names the part of a live source configuration a problem is
// about, so createLibrary can refuse the matching setup field.
type liveSourcePart int

const (
	liveSourcePlaylist liveSourcePart = iota
	liveSourceGuide
	liveSourceHeaders
	liveSourceGroups
)

// liveSourceProblem is one refused part: err is the setLiveSourceConfig
// client error, code the ADR-0248 setup refusal code. Neither quotes a value.
type liveSourceProblem struct {
	part liveSourcePart
	code string
	err  error
}

// validateLiveSourceConfig is the one live source validator, shared by
// setLiveSourceConfig and createLibrary's provider setup (ADR-0248 D5). It
// trims and checks the addresses, headers and groups and returns the config
// to store, or the first problem.
func validateLiveSourceConfig(playlistURL, guideURL string, headers []LiveSourceHeader, groups []string) (LiveSourceConfig, *liveSourceProblem) {
	config := LiveSourceConfig{
		PlaylistURL: strings.TrimSpace(playlistURL),
		GuideURL:    strings.TrimSpace(guideURL),
	}
	if config.PlaylistURL == "" {
		return LiveSourceConfig{}, &liveSourceProblem{liveSourcePlaylist, sdk.SetupRefusalRequired, clientError("playlistURL is required")}
	}
	if !validLiveSourceURL(config.PlaylistURL) {
		return LiveSourceConfig{}, &liveSourceProblem{liveSourcePlaylist, sdk.SetupRefusalInvalidURL, clientError("playlistURL must be an http or https address without a user name or password")}
	}
	if config.GuideURL != "" && !validLiveSourceURL(config.GuideURL) {
		return LiveSourceConfig{}, &liveSourceProblem{liveSourceGuide, sdk.SetupRefusalInvalidURL, clientError("guideURL must be an http or https address without a user name or password")}
	}
	validHeaders, problem := validateLiveSourceHeaders(headers)
	if problem != nil {
		return LiveSourceConfig{}, problem
	}
	config.Headers = validHeaders
	if len(groups) > maxLiveSourceGroups {
		return LiveSourceConfig{}, &liveSourceProblem{liveSourceGroups, sdk.SetupRefusalTooMany, clientError("groups has too many entries")}
	}
	for _, group := range groups {
		group = strings.TrimSpace(group)
		if group == "" {
			continue
		}
		if len(group) > maxLiveSourceGroupBytes || strings.ContainsAny(group, "\r\n\x00") {
			return LiveSourceConfig{}, &liveSourceProblem{liveSourceGroups, sdk.SetupRefusalShape, clientError("groups has an entry that is too long or contains a line break")}
		}
		if !slices.Contains(config.Groups, group) {
			config.Groups = append(config.Groups, group)
		}
	}
	return config, nil
}

// validLiveSourceURL accepts only absolute http and https addresses with a
// host, no embedded user info, no fragment and no credential-looking query
// key: credentials belong in headers, where they stay in the secret store and
// out of any address a fetcher might log.
func validLiveSourceURL(raw string) bool {
	if len(raw) > maxLiveSourceURLBytes || strings.ContainsAny(raw, " \t\r\n\x00") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || u.Fragment != "" || strings.Contains(raw, "#") {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return false
	}
	for key := range query {
		if sensitiveQueryKey(key) {
			return false
		}
	}
	return true
}

// sensitiveQueryKey reports a query key that names a credential, such as
// "token", "api_key" or "accessKey".
func sensitiveQueryKey(key string) bool {
	var words []string
	var word strings.Builder
	flush := func() {
		if word.Len() > 0 {
			words = append(words, word.String())
			word.Reset()
		}
	}
	prevLower := false
	for _, r := range key {
		switch {
		case r >= 'A' && r <= 'Z':
			if prevLower {
				flush()
			}
			word.WriteRune(r + ('a' - 'A'))
			prevLower = false
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			word.WriteRune(r)
			prevLower = true
		default:
			flush()
			prevLower = false
		}
	}
	flush()
	for _, w := range words {
		switch w {
		case "auth", "authorization", "key", "pass", "pwd", "sig":
			return true
		}
	}
	joined := strings.Join(words, "")
	for _, part := range []string{"token", "secret", "password", "passwd", "credential", "signature", "sessionid", "apikey", "accesskey", "authkey"} {
		if strings.Contains(joined, part) {
			return true
		}
	}
	return false
}

// routingHeader reports a header that steers the connection itself rather
// than identifying the caller; the fetcher owns those.
func routingHeader(name string) bool {
	lower := strings.ToLower(name)
	switch lower {
	case "connection", "content-length", "forwarded", "host", "te", "trailer", "transfer-encoding", "upgrade", "keep-alive":
		return true
	}
	return strings.HasPrefix(lower, "proxy-") || strings.HasPrefix(lower, "x-forwarded-")
}

// parseLiveSourceHeaders reads the headers variable: a list of {name, value}
// objects. An absent list means no headers. It checks only the shape;
// validateLiveSourceHeaders checks the entries.
func parseLiveSourceHeaders(req request) ([]LiveSourceHeader, error) {
	raw, ok := req.Variables["headers"]
	if !ok || raw == nil {
		return nil, nil
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, clientError("headers must be a list of {name, value}")
	}
	if len(items) > maxLiveSourceHeaders {
		return nil, clientError("headers has too many entries")
	}
	headers := make([]LiveSourceHeader, 0, len(items))
	for _, item := range items {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, clientError("headers must be a list of {name, value}")
		}
		name, nameOK := obj["name"].(string)
		value, valueOK := obj["value"].(string)
		if !nameOK || !valueOK {
			return nil, clientError("headers must be a list of {name, value}")
		}
		headers = append(headers, LiveSourceHeader{Name: name, Value: value})
	}
	return headers, nil
}

// validateLiveSourceHeaders trims the headers, drops entries with neither a
// name nor a value and refuses an invalid, routing or repeated name or an
// empty, oversized or multi-line value.
func validateLiveSourceHeaders(headers []LiveSourceHeader) ([]LiveSourceHeader, *liveSourceProblem) {
	if len(headers) > maxLiveSourceHeaders {
		return nil, &liveSourceProblem{liveSourceHeaders, sdk.SetupRefusalTooMany, clientError("headers has too many entries")}
	}
	valid := make([]LiveSourceHeader, 0, len(headers))
	for _, header := range headers {
		name := strings.TrimSpace(header.Name)
		value := strings.TrimSpace(header.Value)
		if name == "" && value == "" {
			continue
		}
		if !validHeaderName(name) || routingHeader(name) {
			return nil, &liveSourceProblem{liveSourceHeaders, sdk.SetupRefusalShape, clientError("headers has an invalid header name")}
		}
		if value == "" || len(value) > maxLiveSourceHeaderValueBytes || !httpguts.ValidHeaderFieldValue(value) {
			return nil, &liveSourceProblem{liveSourceHeaders, sdk.SetupRefusalShape, clientError("headers has an empty, too long or multi-line value")}
		}
		for _, existing := range valid {
			if strings.EqualFold(existing.Name, name) {
				return nil, &liveSourceProblem{liveSourceHeaders, sdk.SetupRefusalDuplicate, clientError("headers names a header more than once")}
			}
		}
		valid = append(valid, LiveSourceHeader{Name: name, Value: value})
	}
	return valid, nil
}

// validHeaderName accepts an RFC 9110 token.
func validHeaderName(name string) bool {
	if name == "" || len(name) > maxLiveSourceHeaderNameBytes {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("!#$%&'*+-.^_`|~", r):
		default:
			return false
		}
	}
	return true
}
