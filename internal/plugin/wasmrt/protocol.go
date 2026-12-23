package wasmrt

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/beamfall/core/internal/pluginsurface"
	sdk "github.com/beamfall/plugin-sdk"
)

const (
	// ABIVersion is the wire envelope version exchanged over WASI stdin/stdout.
	ABIVersion = 1

	// MaxSubtitleDownloadBytes bounds downloaded subtitle text returned by a WASM addon.
	MaxSubtitleDownloadBytes = 2 << 20

	OpParseFilename       = "parse_filename"
	OpParseFilenameBatch  = "parse_filename_batch"
	OpScoreCandidate      = "score_candidate"
	OpScoreCandidateBatch = "score_candidate_batch"
	OpRunAction           = "run_action"
	OpFormatWebhook       = "format_webhook"
	OpSurfaceQuery        = "surface_query"
	OpSurfaceAction       = "surface_action"
	OpHandleExtension     = "handle_extension"
	OpSubtitleSearch      = "subtitle_search"
	OpSubtitleDownload    = "subtitle_download"
	OpRunScheduledTask    = "run_scheduled_task"
	OpOnEvent             = "on_event"
	OpMetadataSearch      = "metadata_search"
	OpMetadataFetch       = "metadata_fetch"
)

var operationCapabilities = map[string]string{
	OpParseFilename:       "parser",
	OpParseFilenameBatch:  "parser",
	OpScoreCandidate:      "scorer",
	OpScoreCandidateBatch: "scorer",
	OpRunAction:           "action",
	OpFormatWebhook:       "webhook",
	OpSurfaceQuery:        "surface",
	OpSurfaceAction:       "surface",
	OpHandleExtension:     "extension",
	OpSubtitleSearch:      "subtitle",
	OpSubtitleDownload:    "subtitle",
	OpRunScheduledTask:    "schedule",
	OpOnEvent:             "event",
	OpMetadataSearch:      "metadata",
	OpMetadataFetch:       "metadata",
}

// CapabilityForOperation returns the .bfp manifest capability required to
// invoke operation.
func CapabilityForOperation(operation string) (string, error) {
	capName, ok := operationCapabilities[operation]
	if !ok {
		return "", fmt.Errorf("unknown WASM plugin operation %q", operation)
	}
	return capName, nil
}

// ABIRequest is written as a single JSON payload to the WASI module's stdin.
type ABIRequest struct {
	ABIVersion int               `json:"abiVersion"`
	Operation  string            `json:"operation"`
	Config     map[string]string `json:"config,omitempty"`
	Payload    json.RawMessage   `json:"payload"`
}

// ABIResponse is read as a single JSON payload from the WASI module's stdout.
type ABIResponse struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// ParseFilenameRequest encodes inputs for OpParseFilename.
type ParseFilenameRequest struct {
	Path    string         `json:"path"`
	Probe   sdk.ParseProbe `json:"probe"`
	Context ParseContext   `json:"context,omitzero"`
}

type ParseContext struct {
	DirectoryMediaFileCount sdk.DirectoryMediaFileCount `json:"directoryMediaFileCount,omitempty"`
	FamilyScope             string                      `json:"familyScope,omitempty"`
}

type ParsedTextField struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

type ParsedField struct {
	Name string    `json:"name"`
	Text string    `json:"text,omitempty"`
	Date time.Time `json:"date,omitempty"`
}

// ParseFilenameResponse encodes outputs for OpParseFilename.
type ParseFilenameResponse struct {
	Matched          bool              `json:"matched"`
	Parsed           sdk.ParsedMedia   `json:"parsed"`
	MediaFields      []ParsedTextField `json:"mediaFields,omitempty"`
	TypedMediaFields []ParsedField     `json:"typedMediaFields,omitempty"`
}

// ParseFilenameBatchRequest encodes inputs for OpParseFilenameBatch.
type ParseFilenameBatchRequest struct {
	Items []ParseFilenameRequest `json:"items"`
}

// ParseFilenameBatchResponse encodes outputs for OpParseFilenameBatch.
type ParseFilenameBatchResponse struct {
	Results []ParseFilenameResponse `json:"results"`
}

// ScoreCandidateRequest encodes inputs for OpScoreCandidate.
type ScoreCandidateRequest struct {
	Candidate sdk.Candidate   `json:"candidate"`
	Parsed    sdk.ParsedMedia `json:"parsed"`
}

// ScoreCandidateResponse encodes outputs for OpScoreCandidate.
type ScoreCandidateResponse struct {
	Score float64 `json:"score"`
}

// ScoreCandidateBatchRequest encodes inputs for OpScoreCandidateBatch.
type ScoreCandidateBatchRequest struct {
	Items []ScoreCandidateRequest `json:"items"`
}

// ScoreCandidateBatchResponse encodes outputs for OpScoreCandidateBatch.
type ScoreCandidateBatchResponse struct {
	Scores []float64 `json:"scores"`
}

// RunActionRequest encodes inputs for OpRunAction.
type RunActionRequest struct {
	ActionID string            `json:"actionID"`
	Inputs   map[string]string `json:"inputs,omitempty"`
}

// RunActionResponse encodes outputs for OpRunAction.
type RunActionResponse struct {
	Summary string         `json:"summary,omitempty"`
	Outputs map[string]any `json:"outputs,omitempty"`
}

// FormatWebhookRequest encodes inputs for OpFormatWebhook.
type FormatWebhookRequest struct {
	Event   string         `json:"event"`
	Title   string         `json:"title,omitempty"`
	Summary string         `json:"summary,omitempty"`
	Payload map[string]any `json:"payload,omitempty"`
}

// FormatWebhookResponse encodes outputs for OpFormatWebhook. Delivery URL and
// HTTP method remain owned by the Core host.
type FormatWebhookResponse struct {
	ContentType string            `json:"contentType,omitempty"`
	Body        string            `json:"body"`
	Headers     map[string]string `json:"headers,omitempty"`
}

// SurfaceQueryRequest encodes inputs for OpSurfaceQuery.
type SurfaceQueryRequest = pluginsurface.QueryRequest

// SurfaceQueryResponse encodes outputs for OpSurfaceQuery.
type SurfaceQueryResponse = pluginsurface.QueryResponse

// SurfaceActionRequest encodes inputs for OpSurfaceAction.
type SurfaceActionRequest = pluginsurface.ActionRequest

// SurfaceActionResponse encodes outputs for OpSurfaceAction.
type SurfaceActionResponse = pluginsurface.ActionResponse

// HandleExtensionRequest encodes inputs for OpHandleExtension.
type HandleExtensionRequest struct {
	ParentPluginID   string          `json:"parentPluginID"`
	ExtensionPointID string          `json:"extensionPointID"`
	Interface        string          `json:"interface,omitempty"`
	InterfaceVersion string          `json:"interfaceVersion,omitempty"`
	Input            json.RawMessage `json:"input"`
}

// HandleExtensionResponse encodes outputs for OpHandleExtension.
type HandleExtensionResponse struct {
	OK     bool            `json:"ok"`
	Error  string          `json:"error,omitempty"`
	Output json.RawMessage `json:"output,omitempty"`
}

// SubtitleSearchRequest encodes inputs for OpSubtitleSearch.
type SubtitleSearchRequest struct {
	OSHash    string   `json:"osHash,omitempty"`
	ByteSize  int64    `json:"byteSize,omitempty"`
	Title     string   `json:"title,omitempty"`
	Year      int      `json:"year,omitempty"`
	Sequence  int      `json:"sequence,omitempty"`
	Index     int      `json:"index,omitempty"`
	Languages []string `json:"languages,omitempty"`
}

// SubtitleSearchResult describes one downloadable subtitle entry returned by a WASM provider.
type SubtitleSearchResult struct {
	FileID    string  `json:"fileId"`
	Language  string  `json:"language"`
	Release   string  `json:"release,omitempty"`
	Rating    float64 `json:"rating,omitempty"`
	Downloads int     `json:"downloads,omitempty"`
	HashMatch bool    `json:"hashMatch,omitempty"`
	SDH       bool    `json:"sdh,omitempty"`
	Forced    bool    `json:"forced,omitempty"`
}

// SubtitleSearchResponse encodes outputs for OpSubtitleSearch.
type SubtitleSearchResponse struct {
	Results []SubtitleSearchResult `json:"results"`
}

// SubtitleDownloadRequest encodes inputs for OpSubtitleDownload.
type SubtitleDownloadRequest struct {
	FileID string `json:"fileId"`
}

// SubtitleDownloadResponse encodes outputs for OpSubtitleDownload.
// Either Content (UTF-8 text) or ContentBase64 (base64-encoded UTF-8 text) may be populated.
type SubtitleDownloadResponse struct {
	Content       string `json:"content,omitempty"`
	ContentBase64 string `json:"contentBase64,omitempty"`
	Format        string `json:"format,omitempty"`
}

// RunScheduledTaskRequest encodes inputs for OpRunScheduledTask.
type RunScheduledTaskRequest struct {
	ScheduleID  string          `json:"scheduleID"`
	TriggeredAt time.Time       `json:"triggeredAt"`
	Payload     json.RawMessage `json:"payload,omitempty"`
}

// RunScheduledTaskResponse encodes outputs for OpRunScheduledTask.
type RunScheduledTaskResponse struct {
	OK             bool   `json:"ok"`
	Summary        string `json:"summary,omitempty"`
	ItemsProcessed int    `json:"itemsProcessed,omitempty"`
}

// EventRequest encodes inputs for OpOnEvent.
type EventRequest struct {
	Event      string         `json:"event"`
	OccurredAt time.Time      `json:"occurredAt"`
	MediaID    string         `json:"mediaID,omitempty"`
	LibraryID  string         `json:"libraryID,omitempty"`
	ProfileID  string         `json:"profileID,omitempty"`
	Payload    map[string]any `json:"payload,omitempty"`
}

// EventResponse encodes outputs for OpOnEvent.
type EventResponse struct {
	OK      bool   `json:"ok"`
	Handled bool   `json:"handled,omitempty"`
	Summary string `json:"summary,omitempty"`
}

// MetadataSearchRequest encodes inputs for OpMetadataSearch.
type MetadataSearchRequest struct {
	Query       string            `json:"query"`
	Year        int               `json:"year,omitempty"`
	MediaClass  string            `json:"mediaClass,omitempty"`
	ExternalIDs map[string]string `json:"externalIDs,omitempty"`
	Limit       int               `json:"limit,omitempty"`
}

// MetadataCandidate represents one search candidate returned by a metadata WASM provider.
type MetadataCandidate struct {
	ExternalID string         `json:"externalID"`
	Scheme     string         `json:"scheme,omitempty"`
	Title      string         `json:"title"`
	Year       int            `json:"year,omitempty"`
	Summary    string         `json:"summary,omitempty"`
	ImageURL   string         `json:"imageURL,omitempty"`
	Score      float64        `json:"score,omitempty"`
	Fields     map[string]any `json:"fields,omitempty"`
}

// MetadataSearchResponse encodes outputs for OpMetadataSearch.
type MetadataSearchResponse struct {
	Candidates []MetadataCandidate `json:"candidates"`
}

// MetadataFetchRequest encodes inputs for OpMetadataFetch.
type MetadataFetchRequest struct {
	ExternalID string `json:"externalID"`
	Scheme     string `json:"scheme,omitempty"`
	MediaID    string `json:"mediaID,omitempty"`
	Locale     string `json:"locale,omitempty"`
}

// MetadataFetchResponse encodes outputs for OpMetadataFetch.
type MetadataFetchResponse struct {
	ExternalID  string                 `json:"externalID,omitempty"`
	Title       string                 `json:"title,omitempty"`
	Year        int                    `json:"year,omitempty"`
	Summary     string                 `json:"summary,omitempty"`
	ImageURL    string                 `json:"imageURL,omitempty"`
	ExternalIDs map[string]string      `json:"externalIDs,omitempty"`
	Fields      []CatalogMetadataField `json:"fields,omitempty"`
	Tags        []string               `json:"tags,omitempty"`
}
