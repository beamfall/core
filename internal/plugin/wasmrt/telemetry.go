package wasmrt

import (
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	sdk "github.com/beamfall/plugin-sdk"
)

const (
	maxLogEntries     = 64
	maxLatencySamples = 64
	maxErrorRunes     = 512
)

// DiagnosticEntry captures one bounded, sanitized structured log emitted by a WASM plugin.
type DiagnosticEntry struct {
	Timestamp time.Time         `json:"timestamp"`
	Level     string            `json:"level"`
	Message   string            `json:"message"`
	Fields    map[string]string `json:"fields,omitempty"`
}

// PluginDiagnostics summarizes runtime metrics and bounded logs for one WASM addon.
type PluginDiagnostics struct {
	PluginID       sdk.ID            `json:"pluginID"`
	Loaded         bool              `json:"loaded"`
	Capabilities   []string          `json:"capabilities,omitempty"`
	TotalCalls     int64             `json:"totalCalls"`
	ErrorCalls     int64             `json:"errorCalls"`
	AvgLatencyMs   float64           `json:"avgLatencyMs"`
	P95LatencyMs   float64           `json:"p95LatencyMs"`
	LastLatencyMs  float64           `json:"lastLatencyMs"`
	OutboundCalls  int64             `json:"outboundCalls"`
	StateOps       int64             `json:"stateOps"`
	ExtensionCalls int64             `json:"extensionCalls"`
	CatalogOps     int64             `json:"catalogOps"`
	PlaybackOps    int64             `json:"playbackOps"`
	LastError      string            `json:"lastError,omitempty"`
	LastCallAt     *time.Time        `json:"lastCallAt,omitempty"`
	RecentLogs     []DiagnosticEntry `json:"recentLogs,omitempty"`
}

type pluginTelemetry struct {
	mu sync.Mutex

	totalCalls     int64
	errorCalls     int64
	outboundCalls  int64
	stateOps       int64
	extensionCalls int64
	catalogOps     int64
	playbackOps    int64
	lastLatencyMs  float64
	lastError      string
	lastCallAt     *time.Time

	latencies [maxLatencySamples]float64
	latHead   int
	latCount  int
	logRing   [maxLogEntries]DiagnosticEntry
	logHead   int
	logCount  int
}

func (p *pluginTelemetry) recordInvocation(duration time.Duration, err error) {
	ms := float64(duration.Microseconds()) / 1000.0
	if ms < 0 {
		ms = 0
	}
	now := time.Now().UTC()

	p.mu.Lock()
	defer p.mu.Unlock()
	p.totalCalls++
	p.lastLatencyMs = ms
	p.lastCallAt = &now
	p.latencies[p.latHead] = ms
	p.latHead = (p.latHead + 1) % maxLatencySamples
	if p.latCount < maxLatencySamples {
		p.latCount++
	}
	if err != nil {
		p.errorCalls++
		p.lastError = boundDiagnosticString(err.Error(), maxErrorRunes)
	}
}

func (p *pluginTelemetry) recordLog(entry DiagnosticEntry) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	}
	p.logRing[p.logHead] = entry
	p.logHead = (p.logHead + 1) % maxLogEntries
	if p.logCount < maxLogEntries {
		p.logCount++
	}
}

func (p *pluginTelemetry) recordOutbound() {
	p.mu.Lock()
	p.outboundCalls++
	p.mu.Unlock()
}

func (p *pluginTelemetry) recordStateOp() {
	p.mu.Lock()
	p.stateOps++
	p.mu.Unlock()
}

func (p *pluginTelemetry) recordExtensionCall() {
	p.mu.Lock()
	p.extensionCalls++
	p.mu.Unlock()
}

func (p *pluginTelemetry) recordCatalogOp() {
	p.mu.Lock()
	p.catalogOps++
	p.mu.Unlock()
}

func (p *pluginTelemetry) recordPlaybackOp() {
	p.mu.Lock()
	p.playbackOps++
	p.mu.Unlock()
}

func (p *pluginTelemetry) snapshot(pluginID sdk.ID, loaded bool, caps []string) PluginDiagnostics {
	p.mu.Lock()
	defer p.mu.Unlock()

	var avgMs, p95Ms float64
	if p.latCount > 0 {
		samples := make([]float64, p.latCount)
		start := 0
		if p.latCount == maxLatencySamples {
			start = p.latHead
		}
		var sum float64
		for i := range p.latCount {
			v := p.latencies[(start+i)%maxLatencySamples]
			samples[i] = v
			sum += v
		}
		avgMs = sum / float64(p.latCount)
		sort.Float64s(samples)
		idx := int(math.Ceil(0.95*float64(len(samples)))) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(samples) {
			idx = len(samples) - 1
		}
		p95Ms = samples[idx]
	}

	var logs []DiagnosticEntry
	if p.logCount > 0 {
		logs = make([]DiagnosticEntry, 0, p.logCount)
		start := 0
		if p.logCount == maxLogEntries {
			start = p.logHead
		}
		for i := range p.logCount {
			entry := p.logRing[(start+i)%maxLogEntries]
			if len(entry.Fields) > 0 {
				cloned := make(map[string]string, len(entry.Fields))
				for k, v := range entry.Fields {
					cloned[k] = v
				}
				entry.Fields = cloned
			}
			logs = append(logs, entry)
		}
	}

	var lastCallCopy *time.Time
	if p.lastCallAt != nil {
		ts := *p.lastCallAt
		lastCallCopy = &ts
	}

	return PluginDiagnostics{
		PluginID:       pluginID,
		Loaded:         loaded,
		Capabilities:   append([]string(nil), caps...),
		TotalCalls:     p.totalCalls,
		ErrorCalls:     p.errorCalls,
		AvgLatencyMs:   avgMs,
		P95LatencyMs:   p95Ms,
		LastLatencyMs:  p.lastLatencyMs,
		OutboundCalls:  p.outboundCalls,
		StateOps:       p.stateOps,
		ExtensionCalls: p.extensionCalls,
		CatalogOps:     p.catalogOps,
		PlaybackOps:    p.playbackOps,
		LastError:      p.lastError,
		LastCallAt:     lastCallCopy,
		RecentLogs:     logs,
	}
}

type telemetryStore struct {
	mu      sync.RWMutex
	records map[sdk.ID]*pluginTelemetry
}

func newTelemetryStore() *telemetryStore {
	return &telemetryStore{
		records: map[sdk.ID]*pluginTelemetry{},
	}
}

func (s *telemetryStore) getOrCreate(pluginID sdk.ID) *pluginTelemetry {
	s.mu.RLock()
	rec, ok := s.records[pluginID]
	s.mu.RUnlock()
	if ok {
		return rec
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if rec, ok = s.records[pluginID]; ok {
		return rec
	}
	rec = &pluginTelemetry{}
	s.records[pluginID] = rec
	return rec
}

func (s *telemetryStore) get(pluginID sdk.ID) (*pluginTelemetry, bool) {
	s.mu.RLock()
	rec, ok := s.records[pluginID]
	s.mu.RUnlock()
	return rec, ok
}

func (s *telemetryStore) recordInvocation(pluginID sdk.ID, duration time.Duration, err error) {
	if s == nil || pluginID == "" {
		return
	}
	s.getOrCreate(pluginID).recordInvocation(duration, err)
}

func (s *telemetryStore) recordLog(pluginID sdk.ID, entry DiagnosticEntry) {
	if s == nil || pluginID == "" {
		return
	}
	s.getOrCreate(pluginID).recordLog(entry)
}

func (s *telemetryStore) recordOutbound(pluginID sdk.ID) {
	if s == nil || pluginID == "" {
		return
	}
	s.getOrCreate(pluginID).recordOutbound()
}

func (s *telemetryStore) recordStateOp(pluginID sdk.ID) {
	if s == nil || pluginID == "" {
		return
	}
	s.getOrCreate(pluginID).recordStateOp()
}

func (s *telemetryStore) recordExtensionCall(pluginID sdk.ID) {
	if s == nil || pluginID == "" {
		return
	}
	s.getOrCreate(pluginID).recordExtensionCall()
}

func (s *telemetryStore) recordCatalogOp(pluginID sdk.ID) {
	if s == nil || pluginID == "" {
		return
	}
	s.getOrCreate(pluginID).recordCatalogOp()
}

func (s *telemetryStore) recordPlaybackOp(pluginID sdk.ID) {
	if s == nil || pluginID == "" {
		return
	}
	s.getOrCreate(pluginID).recordPlaybackOp()
}

// Diagnostics returns bounded runtime diagnostics and logs for pluginID.
func (h *Host) Diagnostics(pluginID sdk.ID) (PluginDiagnostics, bool) {
	if h == nil || pluginID == "" {
		return PluginDiagnostics{}, false
	}
	h.mu.RLock()
	entry, loaded := h.modules[pluginID]
	h.mu.RUnlock()

	var caps []string
	if loaded {
		caps = sortedCaps(entry.caps)
	}
	rec, recorded := h.telemetry.get(pluginID)
	if !loaded && !recorded {
		return PluginDiagnostics{}, false
	}
	if rec == nil {
		return PluginDiagnostics{
			PluginID:     pluginID,
			Loaded:       loaded,
			Capabilities: caps,
		}, true
	}
	return rec.snapshot(pluginID, loaded, caps), true
}

// AllDiagnostics returns runtime diagnostics across every loaded or previously
// invoked WASM plugin, ordered by PluginID.
func (h *Host) AllDiagnostics() []PluginDiagnostics {
	if h == nil {
		return nil
	}
	h.mu.RLock()
	loadedMap := make(map[sdk.ID][]string, len(h.modules))
	seen := make(map[sdk.ID]struct{}, len(h.modules))
	for id, entry := range h.modules {
		loadedMap[id] = sortedCaps(entry.caps)
		seen[id] = struct{}{}
	}
	h.mu.RUnlock()

	h.telemetry.mu.RLock()
	recordsCopy := make(map[sdk.ID]*pluginTelemetry, len(h.telemetry.records))
	for id, rec := range h.telemetry.records {
		recordsCopy[id] = rec
		seen[id] = struct{}{}
	}
	h.telemetry.mu.RUnlock()

	ids := make([]sdk.ID, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	out := make([]PluginDiagnostics, 0, len(ids))
	for _, id := range ids {
		caps, loaded := loadedMap[id]
		if rec := recordsCopy[id]; rec != nil {
			out = append(out, rec.snapshot(id, loaded, caps))
		} else {
			out = append(out, PluginDiagnostics{
				PluginID:     id,
				Loaded:       loaded,
				Capabilities: caps,
			})
		}
	}
	return out
}

func sortedCaps(caps map[string]bool) []string {
	if len(caps) == 0 {
		return nil
	}
	out := make([]string, 0, len(caps))
	for k, ok := range caps {
		if ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func boundDiagnosticString(raw string, maxRunes int) string {
	cleaned := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, strings.TrimSpace(raw))
	if maxRunes <= 0 || cleaned == "" {
		return cleaned
	}
	runes := []rune(cleaned)
	if len(runes) > maxRunes {
		return strings.TrimSpace(string(runes[:maxRunes]))
	}
	return cleaned
}
