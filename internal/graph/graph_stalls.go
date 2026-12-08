package graph

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/stalldiag"
	"github.com/beamfall/core/internal/store"
)

// Playback stall diagnosis reads (CORE-3842): Admin-Session-gated views over
// the bounded in-memory stall timeline. Nothing here is stored or sent off the
// server; incidents are detected from the timeline on each read.

const (
	playbackStallsDefaultLimit = 50
	playbackStallsMaxLimit     = 200
)

// PlaybackStallsInfo is whether stall sampling is on, how it samples, and
// the most recent incidents, newest first.
type PlaybackStallsInfo struct {
	Enabled          bool                        `json:"enabled"`
	IntervalSeconds  int                         `json:"intervalSeconds"`
	RetentionSeconds int                         `json:"retentionSeconds"`
	Incidents        []PlaybackStallIncidentInfo `json:"incidents"`
}

// PlaybackStallIncidentInfo is one stall incident. Title is empty when the
// Media is outside the caller's visibility; DeviceName and ProfileName are
// empty once the session's playback grant has gone. Cause and Confidence are
// the top finding's.
type PlaybackStallIncidentInfo struct {
	ID              string  `json:"id"`
	SessionID       string  `json:"sessionID"`
	MediaID         string  `json:"mediaID"`
	Title           string  `json:"title"`
	DeviceName      string  `json:"deviceName"`
	ProfileName     string  `json:"profileName"`
	StartedAt       string  `json:"startedAt"`
	EndedAt         string  `json:"endedAt"`
	LostSeconds     float64 `json:"lostSeconds"`
	Source          string  `json:"source"`
	Cause           string  `json:"cause"`
	Confidence      float64 `json:"confidence"`
	ConfidenceKnown bool    `json:"confidenceKnown"`
}

// PlaybackStallAnalysisInfo is an incident and its ranked findings.
type PlaybackStallAnalysisInfo struct {
	Incident                PlaybackStallIncidentInfo  `json:"incident"`
	Findings                []PlaybackStallFindingInfo `json:"findings"`
	OtherStreams            int                        `json:"otherStreams"`
	UploadCapacityBps       float64                    `json:"uploadCapacityBps"`
	UploadCapacityEstimated bool                       `json:"uploadCapacityEstimated"`
}

// PlaybackStallFindingInfo is one likely cause: a closed cause code, its
// confidence (meaningful only when ConfidenceKnown), the measured evidence
// under closed keys, and closed fix codes, most useful first.
type PlaybackStallFindingInfo struct {
	Cause           string                      `json:"cause"`
	Confidence      float64                     `json:"confidence"`
	ConfidenceKnown bool                        `json:"confidenceKnown"`
	Evidence        []PlaybackStallEvidenceInfo `json:"evidence"`
	Fixes           []string                    `json:"fixes"`
}

// PlaybackStallEvidenceInfo is one measured value behind a finding.
type PlaybackStallEvidenceInfo struct {
	Key   string  `json:"key"`
	Value float64 `json:"value"`
}

func (h *Handler) playbackStalls(ctx context.Context, scope auth.Scope, req request) (PlaybackStallsInfo, error) {
	cfg := h.stallDiagnosis.Config()
	info := PlaybackStallsInfo{
		Enabled:          cfg.Enabled,
		IntervalSeconds:  int(cfg.Interval / time.Second),
		RetentionSeconds: int(cfg.Retention / time.Second),
		Incidents:        []PlaybackStallIncidentInfo{},
	}
	if !cfg.Enabled {
		return info, nil
	}
	now := time.Now()
	timeline := h.stallDiagnosis.Timeline(now)
	incidents := stalldiag.Detect(timeline)
	limit := boundedIntVar(req, "limit", playbackStallsDefaultLimit, playbackStallsMaxLimit)
	labels, err := h.newStallLabels(ctx, scope, now)
	if err != nil {
		return PlaybackStallsInfo{}, err
	}
	settings := h.stallDiagnosis.Settings()
	// Detect orders incidents oldest first; the read is newest first.
	for i := len(incidents) - 1; i >= 0 && len(info.Incidents) < limit; i-- {
		analysis := stalldiag.Analyse(timeline, incidents[i], settings)
		row, err := labels.incident(ctx, incidents[i], analysis.Findings)
		if err != nil {
			return PlaybackStallsInfo{}, err
		}
		info.Incidents = append(info.Incidents, row)
	}
	return info, nil
}

func (h *Handler) playbackStallAnalysis(ctx context.Context, scope auth.Scope, req request) (PlaybackStallAnalysisInfo, error) {
	if !h.stallDiagnosis.Config().Enabled {
		return PlaybackStallAnalysisInfo{}, clientError("playback stall diagnosis is off")
	}
	incidentID := trimmedVariable(req, "incidentID")
	sessionID := trimmedVariable(req, "sessionID")
	atText := trimmedVariable(req, "at")
	if (incidentID == "") == (sessionID == "") {
		return PlaybackStallAnalysisInfo{}, clientError("incidentID, or sessionID with at, is required")
	}
	now := time.Now()
	timeline := h.stallDiagnosis.Timeline(now)
	incidents := stalldiag.Detect(timeline)
	var incident stalldiag.Incident
	if incidentID != "" {
		found := false
		for _, inc := range incidents {
			if inc.ID == incidentID {
				incident, found = inc, true
				break
			}
		}
		if !found {
			return PlaybackStallAnalysisInfo{}, clientError("unknown stall incident")
		}
	} else {
		at, err := time.Parse(time.RFC3339, atText)
		if err != nil {
			return PlaybackStallAnalysisInfo{}, clientError("at must be an RFC 3339 time")
		}
		key, ok := stalldiag.StreamAt(timeline, sessionID, at)
		if !ok {
			return PlaybackStallAnalysisInfo{}, clientError("playback for that session at that time not found")
		}
		if incident, ok = stalldiag.Covering(incidents, key, at); !ok {
			incident = stalldiag.OperatorIncident(key, at)
		}
	}
	analysis := stalldiag.Analyse(timeline, incident, h.stallDiagnosis.Settings())
	labels, err := h.newStallLabels(ctx, scope, now)
	if err != nil {
		return PlaybackStallAnalysisInfo{}, err
	}
	row, err := labels.incident(ctx, incident, analysis.Findings)
	if err != nil {
		return PlaybackStallAnalysisInfo{}, err
	}
	out := PlaybackStallAnalysisInfo{
		Incident:                row,
		Findings:                make([]PlaybackStallFindingInfo, 0, len(analysis.Findings)),
		OtherStreams:            analysis.OtherStreams,
		UploadCapacityBps:       analysis.UploadCapacity,
		UploadCapacityEstimated: analysis.UploadCapacityEstimated,
	}
	for _, f := range analysis.Findings {
		finding := PlaybackStallFindingInfo{
			Cause:           string(f.Cause),
			Confidence:      f.Confidence,
			ConfidenceKnown: f.ConfidenceKnown,
			Evidence:        make([]PlaybackStallEvidenceInfo, 0, len(f.Evidence)),
			Fixes:           append([]string{}, f.Fixes...),
		}
		for _, e := range f.Evidence {
			finding.Evidence = append(finding.Evidence, PlaybackStallEvidenceInfo{Key: e.Key, Value: e.Value})
		}
		out.Findings = append(out.Findings, finding)
	}
	return out, nil
}

// stallLabels names incidents for the caller: the Media title through the
// caller's visibility, and the device and Profile of a session whose playback
// grant is still live.
type stallLabels struct {
	h        *Handler
	filter   store.LibraryFilter
	sessions map[string]store.ActiveSession
	titles   map[string]string
}

func (h *Handler) newStallLabels(ctx context.Context, scope auth.Scope, now time.Time) (*stallLabels, error) {
	filter := scope.LibraryFilter()
	granted, err := h.store.GrantedSessions(ctx, now.UTC(), filter)
	if err != nil {
		return nil, err
	}
	l := &stallLabels{h: h, filter: filter, sessions: make(map[string]store.ActiveSession, len(granted)), titles: map[string]string{}}
	for _, s := range granted {
		l.sessions[string(s.SessionID)] = s
	}
	return l, nil
}

func (l *stallLabels) title(ctx context.Context, mediaID string) (string, error) {
	if t, ok := l.titles[mediaID]; ok {
		return t, nil
	}
	media, err := l.h.store.Media(ctx, store.MediaID(mediaID), l.filter)
	var invalid store.ValidationError
	switch {
	case errors.As(err, &invalid):
		media.Title = "" // hidden or gone: suppressed, not an error
	case err != nil:
		return "", err
	}
	l.titles[mediaID] = strings.TrimSpace(media.Title)
	return l.titles[mediaID], nil
}

func (l *stallLabels) incident(ctx context.Context, inc stalldiag.Incident, findings []stalldiag.Finding) (PlaybackStallIncidentInfo, error) {
	title, err := l.title(ctx, inc.Stream.MediaID)
	if err != nil {
		return PlaybackStallIncidentInfo{}, err
	}
	row := PlaybackStallIncidentInfo{
		ID:          inc.ID,
		SessionID:   inc.Stream.SessionID,
		MediaID:     inc.Stream.MediaID,
		Title:       title,
		StartedAt:   inc.From.UTC().Format(time.RFC3339),
		EndedAt:     inc.To.UTC().Format(time.RFC3339),
		LostSeconds: inc.Lost.Seconds(),
		Source:      string(inc.Source),
	}
	if s, ok := l.sessions[inc.Stream.SessionID]; ok {
		row.DeviceName, row.ProfileName = s.DeviceName, s.ProfileName
	}
	if len(findings) > 0 {
		row.Cause, row.Confidence, row.ConfidenceKnown = string(findings[0].Cause), findings[0].Confidence, findings[0].ConfidenceKnown
	}
	return row, nil
}
