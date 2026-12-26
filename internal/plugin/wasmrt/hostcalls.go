package wasmrt

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/pluginsurface"
	sdk "github.com/beamfall/plugin-sdk"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

const (
	maxHostCallRequestBytes  = 2 << 20 // 2 MiB (accommodates 700 KiB base64 artwork + JSON)
	maxHostCallResponseBytes = 4 << 20 // 4 MiB
	maxOutboundBodyBytes     = 1 << 20 // 1 MiB
	maxStateKeyRunes         = 256
	maxStateValueBytes       = 64 << 10 // 64 KiB
	maxStateListLimit        = 500
	defaultStateListLimit    = 100
	maxLookupQueries         = 100

	maxCatalogSearchLimit     = 100
	defaultCatalogSearchLimit = 25
	maxWriteMediaIDs          = 500
	maxMetadataFields         = 64
	maxCollectionNameLen      = 200
	maxArtworkBytes           = 700 << 10 // 700 KiB
	maxMarkersPerCall         = 500

	maxOutboundCallsPerCall = 32
	maxStateOpsPerCall      = 128
	maxLogsPerCall          = 64
	maxExtCallsPerCall      = 16
	maxCatalogOpsPerCall    = 64
	maxPlaybackOpsPerCall   = 64

	maxLogMessageRunes = 1024
	maxLogFields       = 16
	maxLogFieldRunes   = 256
	maxSecretRefRunes  = 128
)

// WASMOutboundRequest is a host-dispatched HTTP request triggered by a WASM plugin.
type WASMOutboundRequest struct {
	Method  string
	URL     string
	Headers http.Header
	Body    []byte
}

// WASMOutboundResponse carries the sanitized HTTP response back into the WASM sandbox.
type WASMOutboundResponse struct {
	StatusCode int
	Headers    http.Header
	Body       []byte
}

// WASMOutboundProxy performs policy-verified, SSRF-hardened outbound HTTP requests.
type WASMOutboundProxy interface {
	RequestOutbound(ctx context.Context, pluginID string, call WASMOutboundRequest) (WASMOutboundResponse, error)
}

// WASMOutboundChecker is an optional pre-check interface evaluated BEFORE secret
// resolution so unapproved origins never even trigger credential lookup.
type WASMOutboundChecker interface {
	CheckOutbound(ctx context.Context, pluginID string, rawURL string) error
}

// WASMSecretStore resolves plugin-scoped secret references on the host so
// raw credentials never enter WASM linear memory.
type WASMSecretStore interface {
	ResolveSecret(ctx context.Context, pluginID sdk.ID, ref string) (string, error)
}

// WASMSecretAuthorizer is an optional pre-check interface evaluated BEFORE
// secret resolution to enforce operator PermPluginSecret grant approval.
type WASMSecretAuthorizer interface {
	AuthorizeSecret(ctx context.Context, pluginID sdk.ID) error
}

// WASMStateStore reads and mutates plugin-scoped KV JSON records on the host.
type WASMStateStore interface {
	GetPluginState(ctx context.Context, pluginID, key string) (pluginsurface.StateEntry, bool, error)
	PutPluginState(ctx context.Context, pluginID, key string, value json.RawMessage) (pluginsurface.StateEntry, error)
	DeletePluginState(ctx context.Context, pluginID, key string) error
	ListPluginState(ctx context.Context, pluginID, prefix string, limit int) ([]pluginsurface.StateEntry, error)
}

// WASMExternalIDLookup performs grant-checked, Reveal-filtered catalog lookups bound to a Profile.
type WASMExternalIDLookup interface {
	LookupExternalIDs(ctx context.Context, pluginID sdk.ID, profileID string, queries []pluginsurface.ExternalIDQuery) (map[string]string, error)
}

// CatalogMediaItem is a Reveal-filtered Media projection exposed to read-catalog WASM addons.
type CatalogMediaItem struct {
	ID          string            `json:"id"`
	LibraryID   string            `json:"libraryID"`
	Title       string            `json:"title"`
	Year        int               `json:"year,omitempty"`
	MediaClass  string            `json:"mediaClass,omitempty"`
	ExternalIDs map[string]string `json:"externalIDs,omitempty"`
	Fields      map[string]any    `json:"fields,omitempty"`
}

// CatalogMetadataField represents one typed metadata field update submitted by a WASM addon.
type CatalogMetadataField struct {
	Name   string     `json:"name"`
	Type   string     `json:"type"`
	Text   string     `json:"text,omitempty"`
	Number float64    `json:"number,omitempty"`
	Flag   bool       `json:"flag,omitempty"`
	Date   *time.Time `json:"date,omitempty"`
}

// CatalogCollection represents a created or updated Collection visible to a WASM addon.
type CatalogCollection struct {
	ID        string `json:"id"`
	LibraryID string `json:"libraryID"`
	Name      string `json:"name"`
	ItemCount int    `json:"itemCount,omitempty"`
}

// CatalogMarker represents one timeline marker written by a write-markers WASM addon.
type CatalogMarker struct {
	Title        string   `json:"title,omitempty"`
	SegmentKind  string   `json:"segmentKind,omitempty"`
	StartSeconds float64  `json:"startSeconds"`
	EndSeconds   *float64 `json:"endSeconds,omitempty"`
	Tags         []string `json:"tags,omitempty"`
}

// PlaybackState represents one Profile's playback state for a visible Media item.
type PlaybackState struct {
	MediaID         string    `json:"mediaID"`
	Found           bool      `json:"found"`
	PositionSeconds int       `json:"positionSeconds"`
	DurationSeconds int       `json:"durationSeconds"`
	Watched         bool      `json:"watched"`
	PlayCount       int       `json:"playCount"`
	UpdatedAt       time.Time `json:"updatedAt,omitempty"`
}

// WASMCatalogBridge executes capability-gated, Reveal-filtered, audited catalog
// read/write hostcalls on behalf of a WASM addon.
type WASMCatalogBridge interface {
	SearchMedia(ctx context.Context, pluginID sdk.ID, profileID, query string, limit int) ([]CatalogMediaItem, error)
	GetMedia(ctx context.Context, pluginID sdk.ID, profileID, mediaID string) (CatalogMediaItem, bool, error)
	WriteMetadata(ctx context.Context, pluginID sdk.ID, profileID string, mediaIDs []string, fields []CatalogMetadataField) (string, error)
	CreateCollection(ctx context.Context, pluginID sdk.ID, profileID, libraryID, name string) (CatalogCollection, error)
	AddCollectionMedia(ctx context.Context, pluginID sdk.ID, profileID, collectionID string, mediaIDs []string) (CatalogCollection, error)
	SetArtwork(ctx context.Context, pluginID sdk.ID, profileID, mediaID, slot string, image []byte) error
	WriteMarkers(ctx context.Context, pluginID sdk.ID, profileID, mediaID, method string, markers []CatalogMarker) error
}

// WASMPlaybackBridge executes capability-gated, Profile-scoped, audited playback
// read and watch-state write hostcalls on behalf of a WASM addon.
type WASMPlaybackBridge interface {
	ReadPlaybackState(ctx context.Context, pluginID sdk.ID, profileID, mediaID string) (PlaybackState, error)
	SetWatched(ctx context.Context, pluginID sdk.ID, profileID, mediaID string, watched bool) error
}

// WASMExtensionBinding describes an extension point binding visible to a parent plugin.
type WASMExtensionBinding struct {
	ParentPluginID   string `json:"parentPluginID"`
	ExtensionPointID string `json:"extensionPointID"`
	ChildPluginID    string `json:"childPluginID"`
	Interface        string `json:"interface"`
	InterfaceVersion string `json:"interfaceVersion"`
}

// WASMExtensionInvokeRequest triggers a single depth-1 child extension execution.
type WASMExtensionInvokeRequest struct {
	ParentPluginID   string          `json:"parentPluginID"`
	ExtensionPointID string          `json:"extensionPointID"`
	ChildPluginID    string          `json:"childPluginID"`
	Interface        string          `json:"interface,omitempty"`
	Input            json.RawMessage `json:"input"`
}

// WASMExtensionInvokeResponse returns one child extension's sanitized JSON result.
type WASMExtensionInvokeResponse struct {
	OK           bool            `json:"ok"`
	Error        string          `json:"error,omitempty"`
	Output       json.RawMessage `json:"output,omitempty"`
	DurationMS   int64           `json:"durationMS,omitempty"`
	CapabilityOK bool            `json:"capabilityOK,omitempty"`
}

// WASMExtensionBroker lists and invokes depth-1 child extensions for parent plugins.
type WASMExtensionBroker interface {
	ListExtensions(ctx context.Context, parentPluginID string) ([]WASMExtensionBinding, error)
	InvokeExtension(ctx context.Context, req WASMExtensionInvokeRequest) (WASMExtensionInvokeResponse, error)
}

// HostCallRequest is the JSON request decoded from guest memory on beamfall_host.host_call.
type HostCallRequest struct {
	Method  string          `json:"method"`
	Payload json.RawMessage `json:"payload"`
}

// HostCallResponse is the JSON response buffered on the host and read via beamfall_host.host_read.
type HostCallResponse struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

type invocationCtxKey struct{}
type extensionDepthCtxKey struct{}
type scheduledTaskCtxKey struct{}

type invocationContext struct {
	host           *Host
	pluginID       sdk.ID
	profileID      string
	scheduled      bool // run by the host's scheduler, not on behalf of a caller
	caps           map[string]bool
	manifest       plugin.BFPManifest
	extensionDepth int

	mu            sync.Mutex
	pendingResp   []byte
	outboundCalls int
	stateOps      int
	logCount      int
	extCalls      int
	catalogOps    int
	playbackOps   int
}

func withInvocationContext(ctx context.Context, inv *invocationContext) context.Context {
	return context.WithValue(ctx, invocationCtxKey{}, inv)
}

func invocationContextFrom(ctx context.Context) (*invocationContext, bool) {
	if ctx == nil {
		return nil, false
	}
	inv, ok := ctx.Value(invocationCtxKey{}).(*invocationContext)
	return inv, ok && inv != nil
}

func withExtensionDepth(ctx context.Context, depth int) context.Context {
	return context.WithValue(ctx, extensionDepthCtxKey{}, depth)
}

func extensionDepthFromContext(ctx context.Context) int {
	if ctx == nil {
		return 0
	}
	d, _ := ctx.Value(extensionDepthCtxKey{}).(int)
	return d
}

// withScheduledTask marks ctx as a run started by the host's scheduler. Only
// RunScheduledTask sets it; children the task invokes inherit it.
func withScheduledTask(ctx context.Context) context.Context {
	return context.WithValue(ctx, scheduledTaskCtxKey{}, true)
}

func scheduledTaskFromContext(ctx context.Context) bool {
	scheduled, _ := ctx.Value(scheduledTaskCtxKey{}).(bool)
	return scheduled
}

// requireProfileScope rejects a call that carries no caller Profile. A
// scheduled task has no caller: its scope is the one the admin approved with
// the plugin's grant (all Libraries or one bound Profile), which the catalog
// and playback bridges resolve and enforce on every call.
func (c *invocationContext) requireProfileScope(op string) error {
	if strings.TrimSpace(c.profileID) == "" && !c.scheduled {
		return fmt.Errorf("%s requires profile scope", op)
	}
	return nil
}

func (c *invocationContext) bumpOutbound() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.outboundCalls >= maxOutboundCallsPerCall {
		return fmt.Errorf("outbound HTTP budget exceeded (%d calls)", maxOutboundCallsPerCall)
	}
	c.outboundCalls++
	return nil
}

func (c *invocationContext) bumpStateOp() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stateOps >= maxStateOpsPerCall {
		return fmt.Errorf("state operation budget exceeded (%d ops)", maxStateOpsPerCall)
	}
	c.stateOps++
	return nil
}

func (c *invocationContext) bumpLog() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.logCount >= maxLogsPerCall {
		return fmt.Errorf("log budget exceeded (%d entries)", maxLogsPerCall)
	}
	c.logCount++
	return nil
}

func (c *invocationContext) bumpExtCall() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.extCalls >= maxExtCallsPerCall {
		return fmt.Errorf("extension call budget exceeded (%d calls)", maxExtCallsPerCall)
	}
	c.extCalls++
	return nil
}

func (c *invocationContext) bumpCatalogOp() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.catalogOps >= maxCatalogOpsPerCall {
		return fmt.Errorf("catalog operation budget exceeded (%d ops)", maxCatalogOpsPerCall)
	}
	c.catalogOps++
	return nil
}

func (c *invocationContext) bumpPlaybackOp() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.playbackOps >= maxPlaybackOpsPerCall {
		return fmt.Errorf("playback operation budget exceeded (%d ops)", maxPlaybackOpsPerCall)
	}
	c.playbackOps++
	return nil
}

func (c *invocationContext) setPendingResponse(data []byte) {
	c.mu.Lock()
	c.pendingResp = data
	c.mu.Unlock()
}

func (c *invocationContext) takePendingResponse(maxCap uint32) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.pendingResp) == 0 {
		return nil, true
	}
	if len(c.pendingResp) > int(maxCap) { // #nosec G115 -- bounded by maxHostCallResponseBytes
		c.pendingResp = nil
		return nil, false
	}
	data := c.pendingResp
	c.pendingResp = nil
	return data, true
}

func registerBeamfallHostModule(ctx context.Context, rt wazero.Runtime) error {
	hostCallFn := api.GoModuleFunc(func(ctx context.Context, mod api.Module, stack []uint64) {
		reqPtr := api.DecodeU32(stack[0])
		reqLen := api.DecodeU32(stack[1])
		inv, ok := invocationContextFrom(ctx)
		if !ok || inv == nil || inv.host == nil {
			stack[0] = api.EncodeI32(-1)
			return
		}
		if reqLen == 0 || reqLen > maxHostCallRequestBytes {
			stack[0] = api.EncodeI32(-1)
			return
		}
		mem := mod.Memory()
		if mem == nil {
			stack[0] = api.EncodeI32(-1)
			return
		}
		rawReqView, readOK := mem.Read(reqPtr, reqLen)
		if !readOK {
			stack[0] = api.EncodeI32(-1)
			return
		}
		rawReq := append([]byte(nil), rawReqView...)

		respBytes := executeHostCall(ctx, inv, rawReq)
		if len(respBytes) > maxHostCallResponseBytes {
			respBytes, _ = json.Marshal(HostCallResponse{
				OK:    false,
				Error: fmt.Sprintf("host call response exceeded %d bytes", maxHostCallResponseBytes),
			})
			if len(respBytes) > maxHostCallResponseBytes {
				stack[0] = api.EncodeI32(-1)
				return
			}
		}
		inv.setPendingResponse(respBytes)
		stack[0] = api.EncodeI32(int32(len(respBytes))) // #nosec G115 -- bounded by maxHostCallResponseBytes
	})

	hostReadFn := api.GoModuleFunc(func(ctx context.Context, mod api.Module, stack []uint64) {
		dstPtr := api.DecodeU32(stack[0])
		dstCap := api.DecodeU32(stack[1])
		inv, ok := invocationContextFrom(ctx)
		if !ok || inv == nil {
			stack[0] = api.EncodeI32(-1)
			return
		}
		data, fits := inv.takePendingResponse(dstCap)
		if !fits {
			stack[0] = api.EncodeI32(-1)
			return
		}
		if len(data) == 0 {
			stack[0] = api.EncodeI32(0)
			return
		}
		mem := mod.Memory()
		if mem == nil || !mem.Write(dstPtr, data) {
			stack[0] = api.EncodeI32(-1)
			return
		}
		stack[0] = api.EncodeI32(int32(len(data))) // #nosec G115 -- bounded by maxHostCallResponseBytes
	})

	_, err := rt.NewHostModuleBuilder("beamfall_host").
		NewFunctionBuilder().
		WithGoModuleFunction(hostCallFn, []api.ValueType{api.ValueTypeI32, api.ValueTypeI32}, []api.ValueType{api.ValueTypeI32}).
		Export("host_call").
		NewFunctionBuilder().
		WithGoModuleFunction(hostReadFn, []api.ValueType{api.ValueTypeI32, api.ValueTypeI32}, []api.ValueType{api.ValueTypeI32}).
		Export("host_read").
		Instantiate(ctx)
	return err
}

func executeHostCall(ctx context.Context, inv *invocationContext, rawReq []byte) []byte {
	var req HostCallRequest
	if err := json.Unmarshal(rawReq, &req); err != nil {
		return marshalHostError("invalid host call JSON request")
	}

	var (
		data any
		err  error
	)
	switch strings.TrimSpace(req.Method) {
	case "log":
		data, err = handleHostLog(inv, req.Payload)
	case "http.request":
		data, err = handleHostHTTPRequest(ctx, inv, req.Payload)
	case "state.get":
		data, err = handleHostStateGet(ctx, inv, req.Payload)
	case "state.put":
		data, err = handleHostStatePut(ctx, inv, req.Payload)
	case "state.delete":
		data, err = handleHostStateDelete(ctx, inv, req.Payload)
	case "state.list":
		data, err = handleHostStateList(ctx, inv, req.Payload)
	case "catalog.lookup_external_ids":
		data, err = handleHostCatalogLookupExternalIDs(ctx, inv, req.Payload)
	case "catalog.search":
		data, err = handleHostCatalogSearch(ctx, inv, req.Payload)
	case "catalog.get_media":
		data, err = handleHostCatalogGetMedia(ctx, inv, req.Payload)
	case "catalog.write_metadata":
		data, err = handleHostCatalogWriteMetadata(ctx, inv, req.Payload)
	case "catalog.create_collection":
		data, err = handleHostCatalogCreateCollection(ctx, inv, req.Payload)
	case "catalog.add_collection_media":
		data, err = handleHostCatalogAddCollectionMedia(ctx, inv, req.Payload)
	case "catalog.set_artwork":
		data, err = handleHostCatalogSetArtwork(ctx, inv, req.Payload)
	case "catalog.write_markers":
		data, err = handleHostCatalogWriteMarkers(ctx, inv, req.Payload)
	case "playback.read_state":
		data, err = handleHostPlaybackReadState(ctx, inv, req.Payload)
	case "playback.set_watched":
		data, err = handleHostPlaybackSetWatched(ctx, inv, req.Payload)
	case "extension.list":
		data, err = handleHostExtensionList(ctx, inv, req.Payload)
	case "extension.invoke":
		data, err = handleHostExtensionInvoke(ctx, inv, req.Payload)
	default:
		return marshalHostError(fmt.Sprintf("unknown host method %q", req.Method))
	}

	if err != nil {
		return marshalHostError(err.Error())
	}
	var rawData json.RawMessage
	if data != nil {
		encoded, marshalErr := json.Marshal(data)
		if marshalErr != nil {
			return marshalHostError("encode host response failed")
		}
		rawData = encoded
	}
	out, marshalErr := json.Marshal(HostCallResponse{OK: true, Data: rawData})
	if marshalErr != nil {
		return marshalHostError("encode host response envelope failed")
	}
	return out
}

func marshalHostError(msg string) []byte {
	out, _ := json.Marshal(HostCallResponse{
		OK:    false,
		Error: boundDiagnosticString(msg, maxErrorRunes),
	})
	return out
}

func handleHostLog(inv *invocationContext, payload json.RawMessage) (any, error) {
	if err := inv.bumpLog(); err != nil {
		return nil, err
	}
	var in struct {
		Level   string         `json:"level"`
		Message string         `json:"message"`
		Fields  map[string]any `json:"fields,omitempty"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, errors.New("invalid log payload")
	}
	level := normalizeLogLevel(in.Level)
	msg := pluginsurface.StripUnsafeMarkup(in.Message, maxLogMessageRunes)
	msg = boundDiagnosticString(msg, maxLogMessageRunes)
	if msg == "" {
		return nil, errors.New("log message is required")
	}
	fields := sanitizeLogFields(in.Fields)
	entry := DiagnosticEntry{
		Timestamp: time.Now().UTC(),
		Level:     level,
		Message:   msg,
		Fields:    fields,
	}
	inv.host.telemetry.recordLog(inv.pluginID, entry)
	inv.host.opts.Logger.Debug(
		"wasm plugin log",
		slog.String("pluginID", string(inv.pluginID)),
		slog.String("level", level),
		slog.String("message", msg),
	)
	return map[string]bool{"ok": true}, nil
}

func normalizeLogLevel(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug", "info", "warn", "error":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "info"
	}
}

func sanitizeLogFields(in map[string]any) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, min(len(in), maxLogFields))
	for k, v := range in {
		if len(out) >= maxLogFields {
			break
		}
		key := boundDiagnosticString(pluginsurface.StripUnsafeMarkup(k, 64), 64)
		if key == "" {
			continue
		}
		if isSensitiveLogKey(key) {
			out[key] = "[REDACTED]"
			continue
		}
		var formatted string
		switch typed := v.(type) {
		case string:
			formatted = typed
		case bool:
			formatted = strconv.FormatBool(typed)
		case float64:
			formatted = strconv.FormatFloat(typed, 'g', -1, 64)
		default:
			if raw, err := json.Marshal(typed); err == nil {
				formatted = string(raw)
			}
		}
		out[key] = boundDiagnosticString(pluginsurface.StripUnsafeMarkup(formatted, maxLogFieldRunes), maxLogFieldRunes)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func isSensitiveLogKey(key string) bool {
	lower := strings.ToLower(key)
	for _, needle := range []string{"secret", "token", "password", "apikey", "api_key", "authorization", "bearer", "credential", "private_key"} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

type httpReqEnvelope struct {
	Method        string            `json:"method"`
	URL           string            `json:"url"`
	Headers       map[string]string `json:"headers,omitempty"`
	SecretHeaders map[string]string `json:"secretHeaders,omitempty"`
	SecretQuery   map[string]string `json:"secretQuery,omitempty"`
	Body          string            `json:"body,omitempty"`
	BodyBase64    string            `json:"bodyBase64,omitempty"`
}

type httpRespEnvelope struct {
	StatusCode int               `json:"statusCode"`
	Headers    map[string]string `json:"headers,omitempty"`
	Body       string            `json:"body,omitempty"`
	BodyBase64 string            `json:"bodyBase64,omitempty"`
}

type stateGetEnvelope struct {
	Found bool                      `json:"found"`
	Entry *pluginsurface.StateEntry `json:"entry,omitempty"`
}

type extIDLookupReq struct {
	Queries []pluginsurface.ExternalIDQuery `json:"queries"`
}

type extIDLookupResp struct {
	Matches map[string]string `json:"matches"`
}

type createColEnvelope struct {
	Collection CatalogCollection `json:"collection"`
}

type extInvokeReq struct {
	ExtensionPointID string          `json:"extensionPointID"`
	ChildPluginID    string          `json:"childPluginID"`
	Interface        string          `json:"interface,omitempty"`
	Input            json.RawMessage `json:"input,omitempty"`
	Payload          json.RawMessage `json:"payload,omitempty"`
}

func handleHostHTTPRequest(ctx context.Context, inv *invocationContext, payload json.RawMessage) (any, error) {
	if !inv.caps["outbound"] {
		return nil, fmt.Errorf("%w: %s requires %q capability for http.request", ErrCapabilityDenied, inv.pluginID, "outbound")
	}
	if err := inv.bumpOutbound(); err != nil {
		return nil, err
	}
	inv.host.telemetry.recordOutbound(inv.pluginID)
	if inv.host.opts.OutboundHTTP == nil {
		return nil, errors.New("outbound HTTP proxy is not configured")
	}

	var in httpReqEnvelope
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, errors.New("invalid http.request payload")
	}
	method := strings.ToUpper(strings.TrimSpace(in.Method))
	if method == "" {
		method = http.MethodGet
	}
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead:
	default:
		return nil, fmt.Errorf("unsupported HTTP method %q", method)
	}

	parsedURL, err := url.Parse(strings.TrimSpace(in.URL))
	if err != nil || parsedURL.Host == "" || parsedURL.User != nil {
		return nil, errors.New("http.request URL must be a valid http/https URL without userinfo")
	}
	scheme := strings.ToLower(parsedURL.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("unsupported URL scheme %q", parsedURL.Scheme)
	}
	parsedURL.Scheme = scheme

	var bodyBytes []byte
	if in.Body != "" {
		if len(in.Body) > maxOutboundBodyBytes {
			return nil, fmt.Errorf("request body exceeds %d bytes", maxOutboundBodyBytes)
		}
		bodyBytes = []byte(in.Body)
	} else if in.BodyBase64 != "" {
		decoded, decErr := base64.StdEncoding.DecodeString(in.BodyBase64)
		if decErr != nil {
			return nil, errors.New("invalid bodyBase64 payload")
		}
		if len(decoded) > maxOutboundBodyBytes {
			return nil, fmt.Errorf("request body exceeds %d bytes", maxOutboundBodyBytes)
		}
		bodyBytes = decoded
	}

	hdr := make(http.Header)
	for k, v := range in.Headers {
		if err := validateHTTPHeaderPair(k, v); err != nil {
			return nil, err
		}
		hdr.Add(k, v)
	}

	// Verify outbound origin policy BEFORE resolving secrets so credentials are
	// never resolved or read for an unapproved destination.
	hasSecrets := len(in.SecretHeaders) > 0 || len(in.SecretQuery) > 0
	if hasSecrets {
		checker, ok := inv.host.opts.OutboundHTTP.(WASMOutboundChecker)
		if !ok {
			return nil, errors.New("outbound origin checker is required for secret injection")
		}
		if err := checker.CheckOutbound(ctx, string(inv.pluginID), parsedURL.String()); err != nil {
			return nil, err
		}
	} else if checker, ok := inv.host.opts.OutboundHTTP.(WASMOutboundChecker); ok {
		if err := checker.CheckOutbound(ctx, string(inv.pluginID), parsedURL.String()); err != nil {
			return nil, err
		}
	}

	var injectedSecrets []string
	if len(in.SecretHeaders) > 0 || len(in.SecretQuery) > 0 {
		if !inv.caps["plugin-secret"] {
			return nil, fmt.Errorf("%w: %s requires %q capability for outbound secrets", ErrCapabilityDenied, inv.pluginID, "plugin-secret")
		}
		if inv.host.opts.Secrets == nil {
			return nil, errors.New("secret store is not configured")
		}
		if authz, ok := inv.host.opts.Secrets.(WASMSecretAuthorizer); ok {
			if err := authz.AuthorizeSecret(ctx, inv.pluginID); err != nil {
				return nil, err
			}
		}
		for headerName, rawRef := range in.SecretHeaders {
			ref, err := validateSecretRef(rawRef)
			if err != nil {
				return nil, err
			}
			secretVal, err := inv.host.opts.Secrets.ResolveSecret(ctx, inv.pluginID, ref)
			if err != nil {
				return nil, fmt.Errorf("secret header %q unavailable", headerName)
			}
			if err := validateHTTPHeaderPair(headerName, secretVal); err != nil {
				return nil, errors.New("resolved secret value violates HTTP header syntax")
			}
			injectedSecrets = append(injectedSecrets, secretVal)
			hdr.Set(headerName, secretVal)
		}
		if len(in.SecretQuery) > 0 {
			q := parsedURL.Query()
			for paramName, rawRef := range in.SecretQuery {
				key := strings.TrimSpace(paramName)
				if key == "" || strings.ContainsAny(key, "\r\n\x00") {
					return nil, errors.New("invalid secretQuery parameter name")
				}
				ref, err := validateSecretRef(rawRef)
				if err != nil {
					return nil, err
				}
				secretVal, err := inv.host.opts.Secrets.ResolveSecret(ctx, inv.pluginID, ref)
				if err != nil {
					return nil, fmt.Errorf("secret query %q unavailable", key)
				}
				if secretVal == "" || strings.ContainsAny(secretVal, "\r\n\x00") {
					return nil, errors.New("resolved secret query value is invalid")
				}
				injectedSecrets = append(injectedSecrets, secretVal)
				q.Set(key, secretVal)
			}
			parsedURL.RawQuery = q.Encode()
		}
	}

	resp, err := inv.host.opts.OutboundHTTP.RequestOutbound(ctx, string(inv.pluginID), WASMOutboundRequest{
		Method:  method,
		URL:     parsedURL.String(),
		Headers: hdr,
		Body:    bodyBytes,
	})
	if err != nil {
		return nil, errors.New(scrubSecretStrings(err.Error(), injectedSecrets))
	}

	respHeaders := make(map[string]string, len(resp.Headers))
	for k, vals := range resp.Headers {
		if len(vals) == 0 {
			continue
		}
		lower := strings.ToLower(k)
		if lower == "set-cookie" || lower == "authorization" || lower == "proxy-authorization" {
			continue
		}
		respHeaders[k] = scrubSecretStrings(strings.Join(vals, ", "), injectedSecrets)
	}
	out := httpRespEnvelope{
		StatusCode: resp.StatusCode,
		Headers:    respHeaders,
	}
	body := resp.Body
	if len(injectedSecrets) > 0 && len(body) > 0 {
		body = scrubSecretBytes(body, injectedSecrets)
	}
	if utf8.Valid(body) {
		out.Body = string(body)
	} else if len(body) > 0 {
		out.BodyBase64 = base64.StdEncoding.EncodeToString(body)
	}
	return out, nil
}

func validateHTTPHeaderPair(k, v string) error {
	name := strings.TrimSpace(k)
	if name == "" || strings.ContainsAny(k, "\r\n\x00:") {
		return errors.New("invalid HTTP header name")
	}
	if strings.ContainsAny(v, "\r\n\x00") {
		return fmt.Errorf("HTTP header %q contains forbidden control characters", name)
	}
	switch strings.ToLower(name) {
	case "host", "content-length", "transfer-encoding", "connection":
		return fmt.Errorf("HTTP header %q is reserved by host transport", name)
	}
	return nil
}

func validateSecretRef(raw string) (string, error) {
	ref := strings.TrimSpace(raw)
	if ref == "" || len([]rune(ref)) > maxSecretRefRunes || strings.ContainsAny(ref, "\r\n\x00 \t") {
		return "", errors.New("invalid secret reference")
	}
	return ref, nil
}

func lowerASCIIHex(c byte) byte {
	if c >= 'A' && c <= 'F' {
		return c + ('a' - 'A')
	}
	return c
}

func lowerPercentEncoding(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			b.WriteByte('%')
			b.WriteByte(lowerASCIIHex(s[i+1]))
			b.WriteByte(lowerASCIIHex(s[i+2]))
			i += 2
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func secretVariants(s string) [][]byte {
	if s == "" {
		return nil
	}
	seen := map[string]struct{}{s: {}}
	variants := [][]byte{[]byte(s)}
	add := func(v string) {
		if v == "" {
			return
		}
		if _, ok := seen[v]; !ok {
			seen[v] = struct{}{}
			variants = append(variants, []byte(v))
		}
	}
	q := url.QueryEscape(s)
	p := url.PathEscape(s)
	add(q)
	add(p)
	add(lowerPercentEncoding(q))
	add(lowerPercentEncoding(p))

	htmlEsc := html.EscapeString(s)
	add(htmlEsc)
	add(strings.ReplaceAll(htmlEsc, "&#39;", "&#x27;"))
	add(strings.ReplaceAll(htmlEsc, "&#39;", "&apos;"))
	add(strings.ReplaceAll(htmlEsc, "&#34;", "&quot;"))
	add(strings.ReplaceAll(htmlEsc, "&#34;", "&#x22;"))
	add(strings.NewReplacer("&#39;", "&#x27;", "&#34;", "&quot;").Replace(htmlEsc))
	add(strings.NewReplacer("&#39;", "&apos;", "&#34;", "&#x22;").Replace(htmlEsc))
	if strings.ContainsAny(s, `'"`) {
		add(strings.ReplaceAll(s, `'`, "&#x27;"))
		add(strings.ReplaceAll(s, `"`, "&#34;"))
		add(strings.NewReplacer(`'`, "&#x27;", `"`, "&#34;").Replace(s))
	}

	if rawJSON, err := json.Marshal(s); err == nil && len(rawJSON) >= 2 {
		add(string(rawJSON[1 : len(rawJSON)-1]))
	}

	// Guard encoded variants against short-secret false-positive corruption.
	if len(s) >= 4 {
		dq := url.QueryEscape(q)
		dp := url.PathEscape(p)
		add(dq)
		add(dp)
		add(lowerPercentEncoding(dq))
		add(lowerPercentEncoding(dp))

		raw := []byte(s)
		add(base64.StdEncoding.EncodeToString(raw))
		add(base64.RawStdEncoding.EncodeToString(raw))
		add(base64.URLEncoding.EncodeToString(raw))
		add(base64.RawURLEncoding.EncodeToString(raw))

		hexLower := hex.EncodeToString(raw)
		add(hexLower)
		add(strings.ToUpper(hexLower))
	}

	// Replace longest variants first so shorter forms (e.g. raw base64 or
	// single percent-encoding) do not leave trailing padding or escape prefixes.
	sort.SliceStable(variants, func(i, j int) bool {
		return len(variants[i]) > len(variants[j])
	})
	return variants
}

func scrubSecretBytes(data []byte, secrets []string) []byte {
	if len(data) == 0 || len(secrets) == 0 {
		return data
	}
	out := data
	redacted := []byte("[REDACTED]")
	for _, s := range secrets {
		for _, variant := range secretVariants(s) {
			out = bytes.ReplaceAll(out, variant, redacted)
		}
	}
	return out
}

func scrubSecretStrings(text string, secrets []string) string {
	if text == "" || len(secrets) == 0 {
		return text
	}
	out := text
	for _, s := range secrets {
		for _, variant := range secretVariants(s) {
			out = strings.ReplaceAll(out, string(variant), "[REDACTED]")
		}
	}
	return out
}

func handleHostStateGet(ctx context.Context, inv *invocationContext, payload json.RawMessage) (any, error) {
	if err := checkStateAccess(inv); err != nil {
		return nil, err
	}
	var in struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, errors.New("invalid state.get payload")
	}
	key, err := validateStateKey(in.Key)
	if err != nil {
		return nil, err
	}
	entry, found, err := inv.host.opts.State.GetPluginState(ctx, string(inv.pluginID), key)
	if err != nil {
		return nil, err
	}
	out := stateGetEnvelope{Found: found}
	if found {
		out.Entry = &entry
	}
	return out, nil
}

func handleHostStatePut(ctx context.Context, inv *invocationContext, payload json.RawMessage) (any, error) {
	if err := checkStateAccess(inv); err != nil {
		return nil, err
	}
	var in struct {
		Key   string          `json:"key"`
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, errors.New("invalid state.put payload")
	}
	key, err := validateStateKey(in.Key)
	if err != nil {
		return nil, err
	}
	if len(in.Value) == 0 || len(in.Value) > maxStateValueBytes || !json.Valid(in.Value) {
		return nil, fmt.Errorf("state value must be valid JSON <= %d bytes", maxStateValueBytes)
	}
	entry, err := inv.host.opts.State.PutPluginState(ctx, string(inv.pluginID), key, in.Value)
	if err != nil {
		return nil, err
	}
	return struct {
		Entry pluginsurface.StateEntry `json:"entry"`
	}{Entry: entry}, nil
}

func handleHostStateDelete(ctx context.Context, inv *invocationContext, payload json.RawMessage) (any, error) {
	if err := checkStateAccess(inv); err != nil {
		return nil, err
	}
	var in struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, errors.New("invalid state.delete payload")
	}
	key, err := validateStateKey(in.Key)
	if err != nil {
		return nil, err
	}
	if err := inv.host.opts.State.DeletePluginState(ctx, string(inv.pluginID), key); err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
}

func handleHostStateList(ctx context.Context, inv *invocationContext, payload json.RawMessage) (any, error) {
	if err := checkStateAccess(inv); err != nil {
		return nil, err
	}
	var in struct {
		Prefix string `json:"prefix,omitempty"`
		Limit  int    `json:"limit,omitempty"`
	}
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, errors.New("invalid state.list payload")
		}
	}
	prefix := strings.TrimSpace(in.Prefix)
	if len([]rune(prefix)) > maxStateKeyRunes || strings.ContainsAny(prefix, "\x00\r\n") {
		return nil, errors.New("invalid state prefix")
	}
	limit := in.Limit
	if limit <= 0 {
		limit = defaultStateListLimit
	}
	if limit > maxStateListLimit {
		limit = maxStateListLimit
	}
	entries, err := inv.host.opts.State.ListPluginState(ctx, string(inv.pluginID), prefix, limit)
	if err != nil {
		return nil, err
	}
	return struct {
		Entries []pluginsurface.StateEntry `json:"entries"`
	}{Entries: entries}, nil
}

func checkStateAccess(inv *invocationContext) error {
	if !inv.caps["state"] {
		return fmt.Errorf("%w: %s requires %q capability for state operations", ErrCapabilityDenied, inv.pluginID, "state")
	}
	if err := inv.bumpStateOp(); err != nil {
		return err
	}
	inv.host.telemetry.recordStateOp(inv.pluginID)
	if inv.host.opts.State == nil {
		return errors.New("plugin state store is not configured")
	}
	return nil
}

func validateStateKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "" || len([]rune(key)) > maxStateKeyRunes || strings.ContainsAny(key, "\x00\r\n") {
		return "", errors.New("state key must be non-empty <= 256 characters without control characters")
	}
	return key, nil
}

func handleHostCatalogLookupExternalIDs(ctx context.Context, inv *invocationContext, payload json.RawMessage) (any, error) {
	if !inv.caps["read-catalog"] {
		return nil, fmt.Errorf("%w: %s requires %q capability for catalog lookup", ErrCapabilityDenied, inv.pluginID, "read-catalog")
	}
	if err := inv.bumpCatalogOp(); err != nil {
		return nil, err
	}
	inv.host.telemetry.recordCatalogOp(inv.pluginID)
	if inv.host.opts.ExternalIDLookup == nil {
		return nil, errors.New("catalog external-ID lookup is not configured")
	}
	if strings.TrimSpace(inv.profileID) == "" {
		return nil, errors.New("catalog lookup requires profile scope")
	}
	var in extIDLookupReq
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, errors.New("invalid catalog.lookup_external_ids payload")
	}
	if len(in.Queries) > maxLookupQueries {
		return nil, fmt.Errorf("catalog lookup supports at most %d queries per call", maxLookupQueries)
	}
	matches, err := inv.host.opts.ExternalIDLookup.LookupExternalIDs(ctx, inv.pluginID, inv.profileID, in.Queries)
	if err != nil {
		return nil, err
	}
	return extIDLookupResp{Matches: matches}, nil
}

func checkCatalogAccess(inv *invocationContext, requiredCap, op string) error {
	if !inv.caps[requiredCap] {
		return fmt.Errorf("%w: %s requires %q capability for %s", ErrCapabilityDenied, inv.pluginID, requiredCap, op)
	}
	if err := inv.bumpCatalogOp(); err != nil {
		return err
	}
	inv.host.telemetry.recordCatalogOp(inv.pluginID)
	if inv.host.opts.Catalog == nil {
		return fmt.Errorf("catalog bridge is not configured for %s", op)
	}
	return inv.requireProfileScope(op)
}

func handleHostCatalogSearch(ctx context.Context, inv *invocationContext, payload json.RawMessage) (any, error) {
	if err := checkCatalogAccess(inv, "read-catalog", "catalog.search"); err != nil {
		return nil, err
	}
	var in struct {
		Query string `json:"query"`
		Limit int    `json:"limit,omitempty"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, errors.New("invalid catalog.search payload")
	}
	query := strings.TrimSpace(in.Query)
	if query == "" || len([]rune(query)) > 200 {
		return nil, errors.New("catalog.search query must be 1-200 characters")
	}
	limit := in.Limit
	if limit <= 0 {
		limit = defaultCatalogSearchLimit
	}
	if limit > maxCatalogSearchLimit {
		limit = maxCatalogSearchLimit
	}
	items, err := inv.host.opts.Catalog.SearchMedia(ctx, inv.pluginID, inv.profileID, query, limit)
	if err != nil {
		return nil, err
	}
	return struct {
		Items []CatalogMediaItem `json:"items"`
	}{Items: items}, nil
}

func handleHostCatalogGetMedia(ctx context.Context, inv *invocationContext, payload json.RawMessage) (any, error) {
	if err := checkCatalogAccess(inv, "read-catalog", "catalog.get_media"); err != nil {
		return nil, err
	}
	var in struct {
		MediaID string `json:"mediaID"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, errors.New("invalid catalog.get_media payload")
	}
	mediaID := pluginsurface.SanitizeMediaID(in.MediaID)
	if mediaID == "" {
		return nil, errors.New("catalog.get_media requires a valid mediaID")
	}
	item, found, err := inv.host.opts.Catalog.GetMedia(ctx, inv.pluginID, inv.profileID, mediaID)
	if err != nil {
		return nil, err
	}
	out := struct {
		Found bool              `json:"found"`
		Media *CatalogMediaItem `json:"media,omitempty"`
	}{Found: found}
	if found {
		out.Media = &item
	}
	return out, nil
}

func handleHostCatalogWriteMetadata(ctx context.Context, inv *invocationContext, payload json.RawMessage) (any, error) {
	if err := checkCatalogAccess(inv, "write-metadata", "catalog.write_metadata"); err != nil {
		return nil, err
	}
	var in struct {
		MediaID  string                 `json:"mediaID,omitempty"`
		MediaIDs []string               `json:"mediaIDs,omitempty"`
		Fields   []CatalogMetadataField `json:"fields"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, errors.New("invalid catalog.write_metadata payload")
	}
	rawIDs := in.MediaIDs
	if len(rawIDs) == 0 && strings.TrimSpace(in.MediaID) != "" {
		rawIDs = []string{in.MediaID}
	}
	if len(rawIDs) == 0 || len(rawIDs) > maxWriteMediaIDs {
		return nil, fmt.Errorf("catalog.write_metadata requires 1-%d mediaIDs", maxWriteMediaIDs)
	}
	cleanIDs := make([]string, len(rawIDs))
	for i, raw := range rawIDs {
		id := pluginsurface.SanitizeMediaID(raw)
		if id == "" {
			return nil, errors.New("catalog.write_metadata contains invalid mediaID")
		}
		cleanIDs[i] = id
	}
	if len(in.Fields) == 0 || len(in.Fields) > maxMetadataFields {
		return nil, fmt.Errorf("catalog.write_metadata requires 1-%d fields", maxMetadataFields)
	}
	seenFields := make(map[string]struct{}, len(in.Fields))
	for _, f := range in.Fields {
		name := strings.TrimSpace(f.Name)
		if name == "" {
			return nil, errors.New("catalog.write_metadata field name is required")
		}
		if _, dup := seenFields[name]; dup {
			return nil, fmt.Errorf("catalog.write_metadata duplicate field %q", name)
		}
		seenFields[name] = struct{}{}
		switch f.Type {
		case "text", "number", "flag":
		case "url":
			rawURL := strings.TrimSpace(f.Text)
			if rawURL == "" {
				return nil, fmt.Errorf("catalog.write_metadata url field %q requires non-empty URL", name)
			}
			parsed, err := url.Parse(rawURL)
			if err != nil || parsed.Host == "" {
				return nil, fmt.Errorf("catalog.write_metadata url field %q must be a valid http/https URL", name)
			}
			scheme := strings.ToLower(parsed.Scheme)
			if scheme != "http" && scheme != "https" {
				return nil, fmt.Errorf("catalog.write_metadata url field %q has unsupported scheme %q", name, parsed.Scheme)
			}
		case "date":
			if f.Date == nil || f.Date.IsZero() {
				return nil, fmt.Errorf("catalog.write_metadata date field %q requires date", name)
			}
		default:
			return nil, fmt.Errorf("catalog.write_metadata unknown field type %q", f.Type)
		}
	}
	batchID, err := inv.host.opts.Catalog.WriteMetadata(ctx, inv.pluginID, inv.profileID, cleanIDs, in.Fields)
	if err != nil {
		return nil, err
	}
	return struct {
		OK      bool   `json:"ok"`
		BatchID string `json:"batchID,omitempty"`
	}{OK: true, BatchID: batchID}, nil
}

func handleHostCatalogCreateCollection(ctx context.Context, inv *invocationContext, payload json.RawMessage) (any, error) {
	if err := checkCatalogAccess(inv, "write-collections", "catalog.create_collection"); err != nil {
		return nil, err
	}
	var in struct {
		LibraryID string `json:"libraryID"`
		Name      string `json:"name"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, errors.New("invalid catalog.create_collection payload")
	}
	libID := pluginsurface.SanitizeID(in.LibraryID)
	if libID == "" {
		return nil, errors.New("catalog.create_collection requires a valid libraryID")
	}
	name := pluginsurface.StripUnsafeMarkup(in.Name, maxCollectionNameLen)
	if name == "" || len(name) > maxCollectionNameLen {
		return nil, fmt.Errorf("catalog.create_collection name must be 1-%d bytes", maxCollectionNameLen)
	}
	col, err := inv.host.opts.Catalog.CreateCollection(ctx, inv.pluginID, inv.profileID, libID, name)
	if err != nil {
		return nil, err
	}
	return createColEnvelope{Collection: col}, nil
}

func handleHostCatalogAddCollectionMedia(ctx context.Context, inv *invocationContext, payload json.RawMessage) (any, error) {
	if err := checkCatalogAccess(inv, "write-collections", "catalog.add_collection_media"); err != nil {
		return nil, err
	}
	var in struct {
		CollectionID string   `json:"collectionID"`
		MediaIDs     []string `json:"mediaIDs"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, errors.New("invalid catalog.add_collection_media payload")
	}
	colID := pluginsurface.SanitizeID(in.CollectionID)
	if colID == "" {
		return nil, errors.New("catalog.add_collection_media requires a valid collectionID")
	}
	if len(in.MediaIDs) == 0 || len(in.MediaIDs) > maxWriteMediaIDs {
		return nil, fmt.Errorf("catalog.add_collection_media requires 1-%d mediaIDs", maxWriteMediaIDs)
	}
	cleanIDs := make([]string, len(in.MediaIDs))
	for i, raw := range in.MediaIDs {
		id := pluginsurface.SanitizeMediaID(raw)
		if id == "" {
			return nil, errors.New("catalog.add_collection_media contains invalid mediaID")
		}
		cleanIDs[i] = id
	}
	col, err := inv.host.opts.Catalog.AddCollectionMedia(ctx, inv.pluginID, inv.profileID, colID, cleanIDs)
	if err != nil {
		return nil, err
	}
	return struct {
		Collection CatalogCollection `json:"collection"`
	}{Collection: col}, nil
}

type catalogSetArtworkRequest struct {
	MediaID     string `json:"mediaID"`
	Slot        string `json:"slot"`
	ImageBase64 string `json:"imageBase64"`
}

func handleHostCatalogSetArtwork(ctx context.Context, inv *invocationContext, payload json.RawMessage) (any, error) {
	if err := checkCatalogAccess(inv, "write-artwork", "catalog.set_artwork"); err != nil {
		return nil, err
	}
	var in catalogSetArtworkRequest
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, errors.New("invalid catalog.set_artwork payload")
	}
	mediaID := pluginsurface.SanitizeMediaID(in.MediaID)
	if mediaID == "" {
		return nil, errors.New("catalog.set_artwork requires a valid mediaID")
	}
	slot := strings.TrimSpace(in.Slot)
	if slot == "" || len(slot) > 64 || strings.Contains(slot, "..") || strings.ContainsAny(slot, "\x00\r\n/\\") || !slices.Contains(sdk.ArtworkSlots(), slot) {
		return nil, errors.New("catalog.set_artwork requires a valid artwork slot")
	}
	if strings.TrimSpace(in.ImageBase64) == "" {
		return nil, errors.New("catalog.set_artwork requires imageBase64")
	}
	imageBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.ImageBase64))
	if err != nil {
		return nil, errors.New("catalog.set_artwork invalid imageBase64")
	}
	if len(imageBytes) == 0 || len(imageBytes) > maxArtworkBytes {
		return nil, fmt.Errorf("catalog.set_artwork image must be 1-%d bytes", maxArtworkBytes)
	}
	if err := inv.host.opts.Catalog.SetArtwork(ctx, inv.pluginID, inv.profileID, mediaID, slot, imageBytes); err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
}

func handleHostCatalogWriteMarkers(ctx context.Context, inv *invocationContext, payload json.RawMessage) (any, error) {
	if err := checkCatalogAccess(inv, "write-markers", "catalog.write_markers"); err != nil {
		return nil, err
	}
	var in struct {
		MediaID string          `json:"mediaID"`
		Method  string          `json:"method,omitempty"`
		Markers []CatalogMarker `json:"markers"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, errors.New("invalid catalog.write_markers payload")
	}
	mediaID := pluginsurface.SanitizeMediaID(in.MediaID)
	if mediaID == "" {
		return nil, errors.New("catalog.write_markers requires a valid mediaID")
	}
	if len(in.Markers) > maxMarkersPerCall {
		return nil, fmt.Errorf("catalog.write_markers supports at most %d markers per call", maxMarkersPerCall)
	}
	method := strings.TrimSpace(in.Method)
	if method == "" {
		method = "wasm:" + string(inv.pluginID)
	} else {
		cleanMethod := pluginsurface.SanitizeID(method)
		if cleanMethod == "" {
			return nil, errors.New("catalog.write_markers invalid method identifier")
		}
		method = "wasm:" + string(inv.pluginID) + ":" + cleanMethod
	}
	sanitized := make([]CatalogMarker, 0, len(in.Markers))
	for _, m := range in.Markers {
		if math.IsNaN(m.StartSeconds) || math.IsInf(m.StartSeconds, 0) || m.StartSeconds < 0 {
			return nil, errors.New("catalog.write_markers startSeconds must be finite and >= 0")
		}
		var endCopy *float64
		if m.EndSeconds != nil {
			ev := *m.EndSeconds
			if math.IsNaN(ev) || math.IsInf(ev, 0) || ev < m.StartSeconds {
				return nil, errors.New("catalog.write_markers endSeconds must be finite and >= startSeconds")
			}
			endCopy = &ev
		}
		segKind := strings.TrimSpace(m.SegmentKind)
		switch segKind {
		case "", "intro", "recap", "credits":
		default:
			return nil, fmt.Errorf("catalog.write_markers unsupported segmentKind %q", segKind)
		}
		title := pluginsurface.StripUnsafeMarkup(m.Title, pluginsurface.MaxTitleRunes)
		var tags []string
		for _, tag := range m.Tags {
			if len(tags) >= 16 {
				break
			}
			cleanTag := pluginsurface.StripUnsafeMarkup(tag, 64)
			if cleanTag != "" {
				tags = append(tags, cleanTag)
			}
		}
		sanitized = append(sanitized, CatalogMarker{
			Title:        title,
			SegmentKind:  segKind,
			StartSeconds: m.StartSeconds,
			EndSeconds:   endCopy,
			Tags:         tags,
		})
	}
	if err := inv.host.opts.Catalog.WriteMarkers(ctx, inv.pluginID, inv.profileID, mediaID, method, sanitized); err != nil {
		return nil, err
	}
	return struct {
		OK    bool `json:"ok"`
		Count int  `json:"count"`
	}{OK: true, Count: len(sanitized)}, nil
}

func checkPlaybackAccess(inv *invocationContext, requiredCap, op string) error {
	if !inv.caps[requiredCap] {
		return fmt.Errorf("%w: %s requires %q capability for %s", ErrCapabilityDenied, inv.pluginID, requiredCap, op)
	}
	if err := inv.bumpPlaybackOp(); err != nil {
		return err
	}
	inv.host.telemetry.recordPlaybackOp(inv.pluginID)
	if inv.host.opts.Playback == nil {
		return fmt.Errorf("playback bridge is not configured for %s", op)
	}
	return inv.requireProfileScope(op)
}

func handleHostPlaybackReadState(ctx context.Context, inv *invocationContext, payload json.RawMessage) (any, error) {
	if err := checkPlaybackAccess(inv, "read-playback-state", "playback.read_state"); err != nil {
		return nil, err
	}
	var in struct {
		MediaID string `json:"mediaID"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, errors.New("invalid playback.read_state payload")
	}
	mediaID := pluginsurface.SanitizeMediaID(in.MediaID)
	if mediaID == "" {
		return nil, errors.New("playback.read_state requires a valid mediaID")
	}
	return inv.host.opts.Playback.ReadPlaybackState(ctx, inv.pluginID, inv.profileID, mediaID)
}

func handleHostPlaybackSetWatched(ctx context.Context, inv *invocationContext, payload json.RawMessage) (any, error) {
	if err := checkPlaybackAccess(inv, "write-watch-state", "playback.set_watched"); err != nil {
		return nil, err
	}
	var in struct {
		MediaID string `json:"mediaID"`
		Watched bool   `json:"watched"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, errors.New("invalid playback.set_watched payload")
	}
	mediaID := pluginsurface.SanitizeMediaID(in.MediaID)
	if mediaID == "" {
		return nil, errors.New("playback.set_watched requires a valid mediaID")
	}
	if err := inv.host.opts.Playback.SetWatched(ctx, inv.pluginID, inv.profileID, mediaID, in.Watched); err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
}

type extensionListRequest struct {
	ExtensionPointID string `json:"extensionPointID,omitempty"`
}

type extensionListResult struct {
	Extensions []WASMExtensionBinding `json:"extensions"`
}

func handleHostExtensionList(ctx context.Context, inv *invocationContext, payload json.RawMessage) (any, error) {
	if !inv.caps["extension"] {
		return nil, fmt.Errorf("%w: %s requires %q capability for extensions", ErrCapabilityDenied, inv.pluginID, "extension")
	}
	if inv.extensionDepth > 0 {
		return nil, errors.New("extension calls disallowed inside child extension execution (depth-1 invariant)")
	}
	if err := inv.bumpExtCall(); err != nil {
		return nil, err
	}
	var in extensionListRequest
	if len(payload) != 0 && json.Unmarshal(payload, &in) != nil {
		return nil, errors.New("invalid extension.list payload")
	}
	var (
		bindings []WASMExtensionBinding
		err      error
	)
	if inv.host.opts.Extensions != nil {
		bindings, err = inv.host.opts.Extensions.ListExtensions(ctx, string(inv.pluginID))
	} else {
		bindings = inv.host.ListWASMExtensionBindings(string(inv.pluginID))
	}
	if err != nil {
		return nil, err
	}
	if in.ExtensionPointID != "" {
		filtered := make([]WASMExtensionBinding, 0, len(bindings))
		for _, binding := range bindings {
			if binding.ExtensionPointID == in.ExtensionPointID {
				filtered = append(filtered, binding)
			}
		}
		bindings = filtered
	}
	return extensionListResult{Extensions: bindings}, nil
}

func handleHostExtensionInvoke(ctx context.Context, inv *invocationContext, payload json.RawMessage) (any, error) {
	if !inv.caps["extension"] {
		return nil, fmt.Errorf("%w: %s requires %q capability for extensions", ErrCapabilityDenied, inv.pluginID, "extension")
	}
	if inv.extensionDepth > 0 {
		return nil, errors.New("extension invocation blocked at depth > 1 (depth-1 invariant)")
	}
	if err := inv.bumpExtCall(); err != nil {
		return nil, err
	}
	inv.host.telemetry.recordExtensionCall(inv.pluginID)

	var in extInvokeReq
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, errors.New("invalid extension.invoke payload")
	}
	extPointID := strings.TrimSpace(in.ExtensionPointID)
	childID := strings.TrimSpace(in.ChildPluginID)
	if extPointID == "" || childID == "" {
		return nil, errors.New("extensionPointID and childPluginID are required")
	}
	if childID == string(inv.pluginID) {
		return nil, errors.New("plugin cannot invoke itself as an extension")
	}
	input := in.Input
	if len(input) == 0 && len(in.Payload) > 0 {
		input = in.Payload
	}
	if len(input) > plugin.MaxExtensionPayloadBytes {
		return nil, fmt.Errorf("extension input exceeds %d bytes", plugin.MaxExtensionPayloadBytes)
	}
	if len(input) > 0 && !json.Valid(input) {
		return nil, errors.New("extension input must be valid JSON")
	}

	childCtx := withExtensionDepth(ctx, inv.extensionDepth+1)
	req := WASMExtensionInvokeRequest{
		ParentPluginID:   string(inv.pluginID),
		ExtensionPointID: extPointID,
		ChildPluginID:    childID,
		Interface:        strings.TrimSpace(in.Interface),
		Input:            input,
	}

	var (
		resp WASMExtensionInvokeResponse
		err  error
	)
	if inv.host.opts.Extensions != nil {
		resp, err = inv.host.opts.Extensions.InvokeExtension(childCtx, req)
	} else {
		resp, err = inv.host.InvokeWASMExtension(childCtx, req)
	}
	if err != nil {
		return nil, err
	}
	if len(resp.Output) > plugin.MaxExtensionPayloadBytes {
		return nil, fmt.Errorf("extension output exceeds %d bytes", plugin.MaxExtensionPayloadBytes)
	}
	return resp, nil
}
