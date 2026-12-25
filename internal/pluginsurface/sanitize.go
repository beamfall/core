package pluginsurface

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

const (
	// MaxSurfaceItems bounds the number of cards a worker may return in one query.
	MaxSurfaceItems = 50
	// MaxSurfaceFilters bounds filter pills per surface response.
	MaxSurfaceFilters = 12
	// MaxMetaFields bounds metadata chips per item card.
	MaxMetaFields = 8
	// MaxItemActions bounds interactive action buttons per item card.
	MaxItemActions = 4
	// MaxHeaderToggles bounds header switches per surface response.
	MaxHeaderToggles = 4
	// MaxHeaderActions bounds header action buttons per surface response.
	MaxHeaderActions = 4
	// MaxActionPayloadBytes bounds serialized JSON payloads passed to actions.
	MaxActionPayloadBytes = 16 << 10
	// MaxActionNoteRunes bounds optional user-entered note text.
	MaxActionNoteRunes = 500
	// MaxTitleRunes bounds heading/title strings.
	MaxTitleRunes = 240
	// MaxLabelRunes bounds button, pill, and badge labels.
	MaxLabelRunes = 100
	// MaxBodyRunes bounds description/message copy.
	MaxBodyRunes = 600
)

var (
	// ErrInvalidInput reports malformed client action or query input.
	ErrInvalidInput = errors.New("pluginsurface: invalid input")

	slugOrIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	slugPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	rawTagPattern   = regexp.MustCompile(`<[^>]*>`)
)

// ValidateActionInput validates interactive surface action parameters before
// dispatching them to an Integration Worker.
func ValidateActionInput(surfaceID, actionID string, payload json.RawMessage, note string) error {
	if !slugPattern.MatchString(strings.TrimSpace(surfaceID)) {
		return fmt.Errorf("%w: surfaceID must be a lowercase slug", ErrInvalidInput)
	}
	if !slugPattern.MatchString(strings.TrimSpace(actionID)) {
		return fmt.Errorf("%w: actionID must be a lowercase slug", ErrInvalidInput)
	}
	if len(payload) > MaxActionPayloadBytes {
		return fmt.Errorf("%w: payload exceeds %d bytes", ErrInvalidInput, MaxActionPayloadBytes)
	}
	if len(payload) > 0 && !json.Valid(payload) {
		return fmt.Errorf("%w: payload must be valid JSON", ErrInvalidInput)
	}
	if len([]rune(strings.TrimSpace(note))) > MaxActionNoteRunes {
		return fmt.Errorf("%w: note exceeds %d characters", ErrInvalidInput, MaxActionNoteRunes)
	}
	return nil
}

// SanitizeQueryRequest normalizes optional MediaID and EntityID targets on a
// Viewer surface query before forwarding it to a plugin runtime.
func SanitizeQueryRequest(req QueryRequest) QueryRequest {
	req.SurfaceID = strings.TrimSpace(req.SurfaceID)
	req.Query = strings.TrimSpace(req.Query)
	req.Filter = strings.TrimSpace(req.Filter)
	req.MediaID = SanitizeMediaID(req.MediaID)
	req.EntityID = sanitizeID(req.EntityID)
	return req
}

// SanitizeActionRequest normalizes optional MediaID and EntityID targets on a
// Viewer surface action before forwarding it to a plugin runtime.
func SanitizeActionRequest(req ActionRequest) ActionRequest {
	req.SurfaceID = strings.TrimSpace(req.SurfaceID)
	req.ActionID = strings.TrimSpace(req.ActionID)
	req.MediaID = SanitizeMediaID(req.MediaID)
	req.EntityID = sanitizeID(req.EntityID)
	req.Note = strings.TrimSpace(req.Note)
	return req
}

// SanitizeID validates an opaque identifier (such as an EntityID or filter ID)
// against the safe slug/ID character class.
func SanitizeID(raw string) string {
	return sanitizeID(raw)
}

// SanitizeQueryResponse enforces cardinality caps, plain-text copy stripping,
// safe URLs, safe MediaIDs, and closed UI tone vocabularies on worker output.
func SanitizeQueryResponse(resp QueryResponse) QueryResponse {
	out := QueryResponse{
		Title:        StripUnsafeMarkup(resp.Title, MaxTitleRunes),
		Subtitle:     StripUnsafeMarkup(resp.Subtitle, MaxTitleRunes),
		EmptyMessage: StripUnsafeMarkup(resp.EmptyMessage, MaxBodyRunes),
		ActiveFilter: sanitizeID(resp.ActiveFilter),
		NextCursor:   sanitizeCursor(resp.NextCursor),
		Items:        make([]SurfaceItem, 0, min(len(resp.Items), MaxSurfaceItems)),
	}
	if slugPattern.MatchString(strings.TrimSpace(resp.WorkflowSurfaceID)) {
		out.WorkflowSurfaceID = strings.TrimSpace(resp.WorkflowSurfaceID)
	}
	if len(resp.Filters) > 0 {
		filters := make([]FilterOption, 0, min(len(resp.Filters), MaxSurfaceFilters))
		for _, f := range resp.Filters {
			if len(filters) >= MaxSurfaceFilters {
				break
			}
			id := strings.TrimSpace(f.ID)
			label := StripUnsafeMarkup(f.Label, MaxLabelRunes)
			if id == "" || label == "" || !slugOrIDPattern.MatchString(id) {
				continue
			}
			opt := FilterOption{ID: id, Label: label}
			if f.Count != nil && *f.Count >= 0 {
				c := *f.Count
				opt.Count = &c
			}
			filters = append(filters, opt)
		}
		out.Filters = filters
	}
	if len(resp.HeaderToggles) > 0 {
		toggles := make([]HeaderToggle, 0, min(len(resp.HeaderToggles), MaxHeaderToggles))
		for _, tg := range resp.HeaderToggles {
			if len(toggles) >= MaxHeaderToggles {
				break
			}
			id := strings.TrimSpace(tg.ID)
			actionID := strings.TrimSpace(tg.ActionID)
			label := StripUnsafeMarkup(tg.Label, MaxLabelRunes)
			if !slugOrIDPattern.MatchString(id) || !slugPattern.MatchString(actionID) || label == "" {
				continue
			}
			toggles = append(toggles, HeaderToggle{
				ID:          id,
				Label:       label,
				Description: StripUnsafeMarkup(tg.Description, MaxBodyRunes),
				Checked:     tg.Checked,
				ActionID:    actionID,
				Payload:     sanitizePayload(tg.Payload),
			})
		}
		out.HeaderToggles = toggles
	}
	if len(resp.HeaderActions) > 0 {
		out.HeaderActions = sanitizeActions(resp.HeaderActions, MaxHeaderActions)
	}
	for _, it := range resp.Items {
		if len(out.Items) >= MaxSurfaceItems {
			break
		}
		sanitized := SanitizeSurfaceItem(it)
		if sanitized.Title == "" {
			continue
		}
		out.Items = append(out.Items, sanitized)
	}
	return out
}

// SanitizeActionResponse enforces closed vocabularies and safe output fields on
// action replies returned by workers.
func SanitizeActionResponse(resp ActionResponse) ActionResponse {
	out := ActionResponse{
		OK:      resp.OK,
		Message: StripUnsafeMarkup(resp.Message, MaxBodyRunes),
		Refresh: resp.Refresh,
		MediaID: SanitizeMediaID(resp.MediaID),
		Payload: sanitizePayload(resp.Payload),
	}
	if resp.Item != nil {
		item := SanitizeSurfaceItem(*resp.Item)
		if item.Title != "" {
			out.Item = &item
		}
	}
	return out
}

// SanitizeSurfaceItem normalizes and bounds one worker-returned card.
func SanitizeSurfaceItem(it SurfaceItem) SurfaceItem {
	badge := StripUnsafeMarkup(it.BadgeLabel, MaxLabelRunes)
	if badge == "" {
		badge = StripUnsafeMarkup(it.Badge, MaxLabelRunes)
	}
	out := SurfaceItem{
		ID:          sanitizeID(it.ID),
		Title:       StripUnsafeMarkup(it.Title, MaxTitleRunes),
		Subtitle:    StripUnsafeMarkup(it.Subtitle, MaxTitleRunes),
		Description: StripUnsafeMarkup(it.Description, MaxBodyRunes),
		ImageURL:    SanitizeImageURL(it.ImageURL),
		BadgeLabel:  badge,
		Badge:       badge,
		MediaID:     SanitizeMediaID(it.MediaID),
	}
	if badge != "" {
		out.BadgeTone = SanitizeBadgeTone(it.BadgeTone)
	}
	if len(it.Meta) > 0 {
		meta := make([]MetaField, 0, min(len(it.Meta), MaxMetaFields))
		for _, m := range it.Meta {
			if len(meta) >= MaxMetaFields {
				break
			}
			label := StripUnsafeMarkup(m.Label, MaxLabelRunes)
			val := StripUnsafeMarkup(m.Value, MaxLabelRunes)
			if label == "" || val == "" {
				continue
			}
			meta = append(meta, MetaField{Label: label, Value: val})
		}
		out.Meta = meta
	}
	if len(it.Actions) > 0 {
		out.Actions = sanitizeActions(it.Actions, MaxItemActions)
	}
	return out
}

func sanitizeActions(actions []ItemAction, maxCount int) []ItemAction {
	out := make([]ItemAction, 0, min(len(actions), maxCount))
	for _, act := range actions {
		if len(out) >= maxCount {
			break
		}
		id := strings.TrimSpace(act.ID)
		label := StripUnsafeMarkup(act.Label, MaxLabelRunes)
		if !slugPattern.MatchString(id) || label == "" {
			continue
		}
		rawTone := strings.TrimSpace(act.Tone)
		if rawTone == "" {
			rawTone = strings.TrimSpace(act.Style)
		}
		tone := SanitizeActionTone(rawTone)
		payload := sanitizePayload(act.Payload)
		if len(payload) == 0 {
			payload = sanitizePayload(act.Params)
		}
		var params json.RawMessage
		if len(payload) > 0 {
			params = json.RawMessage(append([]byte(nil), payload...))
		}
		out = append(out, ItemAction{
			ID:                id,
			Label:             label,
			Tone:              tone,
			Style:             tone,
			Disabled:          act.Disabled,
			ConfirmMessage:    StripUnsafeMarkup(act.ConfirmMessage, MaxBodyRunes),
			PromptLabel:       StripUnsafeMarkup(act.PromptLabel, MaxLabelRunes),
			PromptPlaceholder: StripUnsafeMarkup(act.PromptPlaceholder, MaxLabelRunes),
			Payload:           payload,
			Params:            params,
		})
	}
	return out
}

func sanitizePayload(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || len(raw) > MaxActionPayloadBytes || !json.Valid(raw) {
		return nil
	}
	return json.RawMessage(append([]byte(nil), raw...))
}

func sanitizeID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if slugOrIDPattern.MatchString(trimmed) {
		return trimmed
	}
	return ""
}

func sanitizeCursor(raw string) string {
	cleaned := StripUnsafeMarkup(raw, MaxTitleRunes)
	if cleaned == "" {
		return ""
	}
	cleaned = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, cleaned)
	return strings.TrimSpace(cleaned)
}

// SanitizeMediaID permits safe opaque local Media IDs without path traversal.
func SanitizeMediaID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, `/\`) {
		return ""
	}
	if !slugOrIDPattern.MatchString(trimmed) {
		return ""
	}
	return trimmed
}

// SanitizeImageURL strips external http/https and unsafe schemes so Viewer
// clients never fetch raw third-party origins directly; only safe same-origin
// relative paths (starting with "/" and not "//") are permitted.
func SanitizeImageURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "//") || strings.Contains(trimmed, "..") || strings.Contains(trimmed, `\`) {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" || parsed.User != nil {
		return ""
	}
	if !strings.HasPrefix(parsed.Path, "/") {
		return ""
	}
	lowerRawPath := strings.ToLower(parsed.EscapedPath())
	if strings.Contains(lowerRawPath, "%2e") || strings.Contains(lowerRawPath, "%2f") || strings.Contains(lowerRawPath, "%5c") {
		return ""
	}
	if strings.HasPrefix(parsed.Path, "//") || strings.Contains(parsed.Path, `\`) {
		return ""
	}
	for _, seg := range strings.Split(parsed.Path, "/") {
		if seg == ".." {
			return ""
		}
	}
	return parsed.String()
}

// StripUnsafeMarkup strips XML/HTML tags, collapses surrounding whitespace, and
// caps length to maxRunes runes.
func StripUnsafeMarkup(raw string, maxRunes int) string {
	cleaned := rawTagPattern.ReplaceAllString(raw, "")
	cleaned = strings.TrimSpace(cleaned)
	if maxRunes <= 0 || cleaned == "" {
		return cleaned
	}
	runes := []rune(cleaned)
	if len(runes) > maxRunes {
		return strings.TrimSpace(string(runes[:maxRunes]))
	}
	return cleaned
}

// SanitizeActionTone normalizes button tone to the closed host vocabulary.
func SanitizeActionTone(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ActionTonePrimary:
		return ActionTonePrimary
	case ActionToneDanger:
		return ActionToneDanger
	default:
		return ActionToneDefault
	}
}

// SanitizeBadgeTone normalizes badge tone to the closed host vocabulary.
func SanitizeBadgeTone(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case BadgeToneAccent:
		return BadgeToneAccent
	case BadgeToneSuccess:
		return BadgeToneSuccess
	case BadgeToneWarning:
		return BadgeToneWarning
	case BadgeToneDanger:
		return BadgeToneDanger
	default:
		return BadgeToneNeutral
	}
}
