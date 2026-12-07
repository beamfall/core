package wasmrt

import (
	"encoding/json"
	"fmt"

	sdk "github.com/beamfall/plugin-sdk"
)

const (
	// ABIVersion is the wire envelope version exchanged over WASI stdin/stdout.
	ABIVersion = 1

	OpParseFilename  = "parse_filename"
	OpScoreCandidate = "score_candidate"
	OpRunAction      = "run_action"
	OpFormatWebhook  = "format_webhook"
)

var operationCapabilities = map[string]string{
	OpParseFilename:  "parser",
	OpScoreCandidate: "scorer",
	OpRunAction:      "action",
	OpFormatWebhook:  "webhook",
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

// ScoreCandidateRequest encodes inputs for OpScoreCandidate.
type ScoreCandidateRequest struct {
	Candidate sdk.Candidate   `json:"candidate"`
	Parsed    sdk.ParsedMedia `json:"parsed"`
}

// ScoreCandidateResponse encodes outputs for OpScoreCandidate.
type ScoreCandidateResponse struct {
	Score float64 `json:"score"`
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
