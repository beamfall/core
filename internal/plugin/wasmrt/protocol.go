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

	OpParseFilename        = "parse_filename"
	OpParseFilenameBatch   = "parse_filename_batch"
	OpScoreCandidate       = "score_candidate"
	OpScoreCandidateBatch  = "score_candidate_batch"
	OpRunAction            = "run_action"
	OpFormatWebhook        = "format_webhook"
	OpSurfaceQuery         = "surface_query"
	OpSurfaceAction        = "surface_action"
	OpHandleExtension      = "handle_extension"
	OpSubtitleSearch       = "subtitle_search"
	OpSubtitleDownload     = "subtitle_download"
	OpRunScheduledTask     = "run_scheduled_task"
	OpOnEvent              = "on_event"
	OpMetadataSearch       = "metadata_search"
	OpMetadataFetch        = "metadata_fetch"
	OpWriteSidecar         = "write_sidecar"
	OpValidateLibrarySetup = "validate_library_setup"
	OpApplyLibrarySetup    = "apply_library_setup"
	OpLiveLineup           = "live_lineup"
	OpLiveSchedule         = "live_schedule"
	OpLiveResolve          = "live_resolve"
	OpScrobbleSubmit       = "scrobble_submit"
	OpImportItems          = "import_items"
)

var operationCapabilities = map[string]string{
	OpParseFilename:        "parser",
	OpParseFilenameBatch:   "parser",
	OpScoreCandidate:       "scorer",
	OpScoreCandidateBatch:  "scorer",
	OpRunAction:            "action",
	OpFormatWebhook:        "webhook",
	OpSurfaceQuery:         "surface",
	OpSurfaceAction:        "surface",
	OpHandleExtension:      "extension",
	OpSubtitleSearch:       "subtitle",
	OpSubtitleDownload:     "subtitle",
	OpRunScheduledTask:     "schedule",
	OpOnEvent:              "event",
	OpMetadataSearch:       "metadata",
	OpMetadataFetch:        "metadata",
	OpWriteSidecar:         "write-metadata",
	OpValidateLibrarySetup: "library-setup",
	OpApplyLibrarySetup:    "library-setup",
	OpLiveLineup:           "live-source",
	OpLiveSchedule:         "live-source",
	OpLiveResolve:          "live-source",
	OpScrobbleSubmit:       "scrobble",
	OpImportItems:          "importer",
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
	Path  string         `json:"path"`
	Probe sdk.ParseProbe `json:"probe"`
}

// ParseFilenameResponse encodes outputs for OpParseFilename.
type ParseFilenameResponse struct {
	Matched bool            `json:"matched"`
	Parsed  sdk.ParsedMedia `json:"parsed"`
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

// WriteSidecarRequest encodes inputs for OpWriteSidecar.
type WriteSidecarRequest struct {
	MediaID         string         `json:"mediaID,omitempty"`
	Path            string         `json:"path"`
	SidecarPath     string         `json:"sidecarPath,omitempty"`
	Format          string         `json:"format,omitempty"`
	Fields          map[string]any `json:"fields,omitempty"`
	ExistingContent string         `json:"existingContent,omitempty"`
}

// WriteSidecarResponse encodes outputs for OpWriteSidecar.
// Either Content (UTF-8 text) or ContentBase64 (base64-encoded bytes) may be populated.
type WriteSidecarResponse struct {
	OK            bool   `json:"ok"`
	Content       string `json:"content,omitempty"`
	ContentBase64 string `json:"contentBase64,omitempty"`
	Format        string `json:"format,omitempty"`
	Summary       string `json:"summary,omitempty"`
}

// LibrarySetupHeaderInput encodes one header-list entry for library setup ops.
type LibrarySetupHeaderInput struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// LibrarySetupFieldInput encodes one field value for library setup ops.
type LibrarySetupFieldInput struct {
	Name    string                    `json:"name"`
	Value   string                    `json:"value,omitempty"`
	Values  []string                  `json:"values,omitempty"`
	Headers []LibrarySetupHeaderInput `json:"headers,omitempty"`
}

// LibrarySetupRefusal encodes one field refusal returned by library setup ops.
type LibrarySetupRefusal struct {
	Field string `json:"field"`
	Index int    `json:"index"`
	Code  string `json:"code"`
}

// ValidateLibrarySetupRequest encodes inputs for OpValidateLibrarySetup.
type ValidateLibrarySetupRequest struct {
	TypeID  string                   `json:"typeID"`
	Folders []string                 `json:"folders,omitempty"`
	Values  []LibrarySetupFieldInput `json:"values,omitempty"`
}

// ValidateLibrarySetupResponse encodes outputs for OpValidateLibrarySetup.
type ValidateLibrarySetupResponse struct {
	Refusals []LibrarySetupRefusal `json:"refusals,omitempty"`
}

// ApplyLibrarySetupRequest encodes inputs for OpApplyLibrarySetup.
type ApplyLibrarySetupRequest struct {
	LibraryID string                   `json:"libraryID"`
	TypeID    string                   `json:"typeID"`
	Folders   []string                 `json:"folders,omitempty"`
	Values    []LibrarySetupFieldInput `json:"values,omitempty"`
}

// ApplyLibrarySetupResponse encodes outputs for OpApplyLibrarySetup.
type ApplyLibrarySetupResponse struct {
	Applied  bool                  `json:"applied"`
	Refusals []LibrarySetupRefusal `json:"refusals,omitempty"`
	Summary  string                `json:"summary,omitempty"`
}

// LiveLineupRequest encodes inputs for OpLiveLineup.
type LiveLineupRequest struct {
	LibraryID string `json:"libraryID,omitempty"`
}

// LiveLineupResponse encodes outputs for OpLiveLineup.
type LiveLineupResponse struct {
	Sources []sdk.LiveSource `json:"sources"`
}

// LiveScheduleRequest encodes inputs for OpLiveSchedule.
type LiveScheduleRequest struct {
	LibraryID string    `json:"libraryID,omitempty"`
	From      time.Time `json:"from"`
	To        time.Time `json:"to"`
}

// LiveScheduleResponse encodes outputs for OpLiveSchedule.
type LiveScheduleResponse struct {
	Slots []sdk.ScheduleSlot `json:"slots"`
}

// LiveResolveRequest encodes inputs for OpLiveResolve.
type LiveResolveRequest struct {
	LibraryID string `json:"libraryID,omitempty"`
	Locator   string `json:"locator"`
}

// LiveOriginHeader encodes one HTTP header returned by OpLiveResolve.
type LiveOriginHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// LiveResolveResponse encodes outputs for OpLiveResolve.
type LiveResolveResponse struct {
	URL           string             `json:"url,omitempty"`
	PeerBindingID string             `json:"peerBindingID,omitempty"`
	RequestTarget string             `json:"requestTarget,omitempty"`
	Headers       []LiveOriginHeader `json:"headers,omitempty"`
}

// ScrobbleSubmitRequest encodes inputs for OpScrobbleSubmit.
type ScrobbleSubmitRequest struct {
	Event       string            `json:"event"`
	MediaID     string            `json:"mediaID,omitempty"`
	ProfileID   string            `json:"profileID,omitempty"`
	Title       string            `json:"title,omitempty"`
	Year        int               `json:"year,omitempty"`
	ExternalIDs map[string]string `json:"externalIDs,omitempty"`
	Progress    float64           `json:"progress,omitempty"`
	DurationSec int               `json:"durationSec,omitempty"`
	OccurredAt  time.Time         `json:"occurredAt"`
}

// ScrobbleSubmitResponse encodes outputs for OpScrobbleSubmit.
type ScrobbleSubmitResponse struct {
	Accepted bool   `json:"accepted"`
	Status   string `json:"status,omitempty"`
	Summary  string `json:"summary,omitempty"`
}

// ImportItemInput encodes one item descriptor for OpImportItems.
type ImportItemInput struct {
	ExternalID  string            `json:"externalID,omitempty"`
	Title       string            `json:"title"`
	MediaClass  string            `json:"mediaClass,omitempty"`
	Year        int               `json:"year,omitempty"`
	Played      bool              `json:"played,omitempty"`
	Progress    float64           `json:"progress,omitempty"`
	Starred     bool              `json:"starred,omitempty"`
	ExternalIDs map[string]string `json:"externalIDs,omitempty"`
	Fields      map[string]any    `json:"fields,omitempty"`
}

// ImportItemsRequest encodes inputs for OpImportItems.
type ImportItemsRequest struct {
	ImporterID string   `json:"importerID"`
	SourcePath string   `json:"sourcePath,omitempty"`
	Categories []string `json:"categories,omitempty"`
	Cursor     string   `json:"cursor,omitempty"`
	Limit      int      `json:"limit,omitempty"`
	DryRun     bool     `json:"dryRun,omitempty"`
}

// ImportItemsResponse encodes outputs for OpImportItems.
type ImportItemsResponse struct {
	Items      []ImportItemInput `json:"items,omitempty"`
	NextCursor string            `json:"nextCursor,omitempty"`
	HasMore    bool              `json:"hasMore,omitempty"`
	Summary    string            `json:"summary,omitempty"`
}
