package pluginsurface

import (
	"encoding/json"
	"time"
)

// Placement constants define the closed set of generic host UI slots an
// Integration Worker or WASM package may declare via manifest ViewerSurfaces.
const (
	PlacementSearch       = "search"
	PlacementWorkflow     = "workflow"
	PlacementEntityDetail = "entity-detail"
)

// Closed UI tone constants enforced on worker responses before reaching clients.
const (
	ActionToneDefault = "default"
	ActionTonePrimary = "primary"
	ActionToneDanger  = "danger"

	BadgeToneNeutral = "neutral"
	BadgeToneAccent  = "accent"
	BadgeToneSuccess = "success"
	BadgeToneWarning = "warning"
	BadgeToneDanger  = "danger"
)

// SurfaceDescriptor advertises one active Integration Worker's declared Viewer
// surface to clients.
type SurfaceDescriptor struct {
	PluginID          string `json:"pluginID"`
	SurfaceID         string `json:"surfaceID"`
	Placement         string `json:"placement"`
	Slot              string `json:"slot,omitempty"`
	Title             string `json:"title"`
	NavLabel          string `json:"navLabel,omitempty"`
	Icon              string `json:"icon,omitempty"`
	Order             int    `json:"order,omitempty"`
	Badge             string `json:"badge,omitempty"`
	Description       string `json:"description,omitempty"`
	EmptyMessage      string `json:"emptyMessage,omitempty"`
	SearchPlaceholder string `json:"searchPlaceholder,omitempty"`
	Searchable        bool   `json:"searchable"`
	AdminOnly         bool   `json:"adminOnly"`
	Healthy           bool   `json:"healthy"`
	OfficialSigned    bool   `json:"officialSigned"`
	PluginProvenance  string `json:"pluginProvenance,omitempty"`
	PluginTrustState  string `json:"pluginTrustState,omitempty"`
	StoreSensitivity  string `json:"storeSensitivity,omitempty"`
}

// CallerContext carries server-verified acting Profile and privilege facts
// stamped by Core from auth.Scope before forwarding a surface call to a worker.
type CallerContext struct {
	ProfileID   string `json:"profileID"`
	ProfileName string `json:"profileName,omitempty"`
	IsOwner     bool   `json:"isOwner"`
	IsAdmin     bool   `json:"isAdmin"`
	Locale      string `json:"locale,omitempty"`
}

// QueryRequest asks one Integration Worker or WASM addon to populate a declared surface.
type QueryRequest struct {
	SurfaceID string        `json:"surfaceID"`
	Query     string        `json:"query,omitempty"`
	Filter    string        `json:"filter,omitempty"`
	MediaID   string        `json:"mediaID,omitempty"`
	EntityID  string        `json:"entityID,omitempty"`
	Limit     int           `json:"limit,omitempty"`
	Caller    CallerContext `json:"caller"`
}

// ActionRequest delivers one user-initiated interactive surface action to a worker or WASM addon.
type ActionRequest struct {
	SurfaceID string          `json:"surfaceID"`
	ActionID  string          `json:"actionID"`
	MediaID   string          `json:"mediaID,omitempty"`
	EntityID  string          `json:"entityID,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	Note      string          `json:"note,omitempty"`
	Caller    CallerContext   `json:"caller"`
}

// FilterOption defines one selectable filter pill returned by a worker query.
type FilterOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Count *int   `json:"count,omitempty"`
}

// MetaField displays one bounded plain-text key/value detail badge on an item.
type MetaField struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// ItemAction renders one interactive host button on a surface item or header.
type ItemAction struct {
	ID                string          `json:"id"`
	Label             string          `json:"label"`
	Tone              string          `json:"tone,omitempty"`
	Style             string          `json:"style,omitempty"`
	Disabled          bool            `json:"disabled,omitempty"`
	ConfirmMessage    string          `json:"confirmMessage,omitempty"`
	PromptLabel       string          `json:"promptLabel,omitempty"`
	PromptPlaceholder string          `json:"promptPlaceholder,omitempty"`
	Payload           json.RawMessage `json:"payload,omitempty"`
	Params            json.RawMessage `json:"params,omitempty"`
}

// HeaderToggle renders one host-managed switch at the top of a surface.
type HeaderToggle struct {
	ID          string          `json:"id"`
	Label       string          `json:"label"`
	Description string          `json:"description,omitempty"`
	Checked     bool            `json:"checked"`
	ActionID    string          `json:"actionID"`
	Payload     json.RawMessage `json:"payload,omitempty"`
}

// SurfaceItem represents one plain-text card rendered by the host UI.
type SurfaceItem struct {
	ID          string       `json:"id"`
	Title       string       `json:"title"`
	Subtitle    string       `json:"subtitle,omitempty"`
	Description string       `json:"description,omitempty"`
	ImageURL    string       `json:"imageURL,omitempty"`
	BadgeLabel  string       `json:"badgeLabel,omitempty"`
	Badge       string       `json:"badge,omitempty"`
	BadgeTone   string       `json:"badgeTone,omitempty"`
	MediaID     string       `json:"mediaID,omitempty"`
	Meta        []MetaField  `json:"meta,omitempty"`
	Actions     []ItemAction `json:"actions,omitempty"`
}

// QueryResponse is the worker's structured, host-sanitized surface state.
type QueryResponse struct {
	Title             string         `json:"title,omitempty"`
	Subtitle          string         `json:"subtitle,omitempty"`
	EmptyMessage      string         `json:"emptyMessage,omitempty"`
	WorkflowSurfaceID string         `json:"workflowSurfaceID,omitempty"`
	ActiveFilter      string         `json:"activeFilter,omitempty"`
	NextCursor        string         `json:"nextCursor,omitempty"`
	Filters           []FilterOption `json:"filters,omitempty"`
	HeaderToggles     []HeaderToggle `json:"headerToggles,omitempty"`
	HeaderActions     []ItemAction   `json:"headerActions,omitempty"`
	Items             []SurfaceItem  `json:"items"`
}

// ActionResponse is the worker's structured, host-sanitized action reply.
type ActionResponse struct {
	OK      bool            `json:"ok"`
	Message string          `json:"message,omitempty"`
	Refresh bool            `json:"refresh"`
	MediaID string          `json:"mediaID,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Item    *SurfaceItem    `json:"item,omitempty"`
}

// ExternalIDQuery identifies an item in external catalogs for Reveal-filtered
// Core library availability lookup (`lookup-external-ids`).
type ExternalIDQuery struct {
	Scheme string `json:"scheme"`
	Value  string `json:"value"`
}

// StateEntry holds one plugin-scoped JSON record stored via `state-*` Host calls.
type StateEntry struct {
	Key       string          `json:"key"`
	Value     json.RawMessage `json:"value"`
	UpdatedAt time.Time       `json:"updatedAt"`
}
