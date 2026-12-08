// Package stalldiag detects playback stall incidents and ranks their likely
// causes (CORE-3842). Detect and Analyse are pure functions over a Timeline of
// progress reports and server samples, so tests and demos run them on
// synthetic data; the Recorder holds a bounded in-memory Timeline that the app
// feeds. Nothing here leaves the server.
package stalldiag

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"time"
)

// StreamKey names one playback: a Session playing a Media.
type StreamKey struct {
	SessionID string
	MediaID   string
}

// Report is one progress report as the server received it.
type Report struct {
	Stream          StreamKey
	At              time.Time
	PositionSeconds float64
	Paused          bool
	// RebufferReported is true when the client sent rebufferMS with this
	// report. Rebuffer is the time it says it spent rebuffering since its
	// previous report. A stream whose client ever reports it is diagnosed
	// from those reports alone, never by inference.
	RebufferReported bool
	Rebuffer         time.Duration
}

// Host is the host sampler's reading at a tick. SentBitsPerSecond is this
// server's own outgoing traffic.
type Host struct {
	CPUPercent        float64
	CPUKnown          bool
	SentBitsPerSecond float64
	SentKnown         bool
}

// Server is the server's own responsiveness at a tick: whether its store read
// succeeded and how long it took.
type Server struct {
	Known   bool
	OK      bool
	Latency time.Duration
}

// StreamSample is one live stream's delivery state at a tick.
type StreamSample struct {
	Stream StreamKey
	Remote bool
	// Method is the playback method: "direct", "remux" or "transcode".
	Method        string
	BitsPerSecond int
	// EncodeSpeed is the live encoder's speed as a multiple of real time;
	// EncodeLead is how much the encoder has produced past what the player
	// last fetched. EncoderPaused marks an encoder idling because it is far
	// enough ahead, which is never a slow transcode.
	EncodeSpeed      float64
	EncodeSpeedKnown bool
	EncodeLead       time.Duration
	EncodeLeadKnown  bool
	EncoderPaused    bool
}

// Tick is one sample of the server and its live streams.
type Tick struct {
	At      time.Time
	Host    Host
	Server  Server
	Streams []StreamSample
}

// Timeline is what detection and analysis read. Both slices are oldest first.
type Timeline struct {
	Ticks   []Tick
	Reports []Report
}

// Source says how an incident was found.
type Source string

const (
	// SourceClient is an incident the client reported as rebuffering.
	SourceClient Source = "client"
	// SourceInferred is an incident inferred from position reports.
	SourceInferred Source = "inferred"
	// SourceOperator is a window an operator asked about that no incident
	// covers.
	SourceOperator Source = "operator"
)

// Incident is a span of lost playback on one stream.
type Incident struct {
	ID     string
	Stream StreamKey
	From   time.Time
	To     time.Time
	Lost   time.Duration
	Source Source
}

// Detection thresholds (see the playback-stall-diagnosis spec).
const (
	stallAdvanceRatio  = 0.6
	minInterval        = 5 * time.Second
	maxInterval        = 90 * time.Second
	startupGrace       = 30 * time.Second
	seekGrace          = 15 * time.Second
	seekBackSeconds    = 5.0
	seekForwardRatio   = 3.0
	mergeGap           = 60 * time.Second
	minInferredLost    = 15 * time.Second
	minClientLost      = 3 * time.Second
	operatorWindow     = time.Minute
	analysisLeadIn     = 5 * time.Minute
	analysisTrailOut   = 2 * time.Minute
	nearLeadIn         = 30 * time.Second
	fallbackConfidence = 0.45
)

type span struct {
	from, to time.Time
	lost     time.Duration
}

// Detect returns every incident in the timeline, oldest first.
func Detect(t Timeline) []Incident {
	byStream := map[StreamKey][]Report{}
	var order []StreamKey
	for _, r := range t.Reports {
		if _, seen := byStream[r.Stream]; !seen {
			order = append(order, r.Stream)
		}
		byStream[r.Stream] = append(byStream[r.Stream], r)
	}
	var out []Incident
	for _, key := range order {
		reports := byStream[key]
		slices.SortStableFunc(reports, func(a, b Report) int { return a.At.Compare(b.At) })
		source, spans, minLost := SourceInferred, inferredSpans(reports), minInferredLost
		if slices.ContainsFunc(reports, func(r Report) bool { return r.RebufferReported }) {
			source, spans, minLost = SourceClient, clientSpans(reports), minClientLost
		}
		for _, s := range mergeSpans(spans) {
			if s.lost < minLost {
				continue
			}
			out = append(out, Incident{
				ID:     incidentID(key, s.from),
				Stream: key,
				From:   s.from,
				To:     s.to,
				Lost:   s.lost,
				Source: source,
			})
		}
	}
	slices.SortStableFunc(out, func(a, b Incident) int { return a.From.Compare(b.From) })
	return out
}

func clientSpans(reports []Report) []span {
	var spans []span
	for _, r := range reports {
		if r.RebufferReported && r.Rebuffer > 0 {
			spans = append(spans, span{from: r.At.Add(-r.Rebuffer), to: r.At, lost: r.Rebuffer})
		}
	}
	return spans
}

// inferredSpans walks a stream's reports from an anchor report. Reports
// closer than minInterval to the anchor are folded into a longer interval
// rather than skipped, so a client that reports every two seconds is still
// covered.
func inferredSpans(reports []Report) []span {
	var spans []span
	if len(reports) == 0 {
		return nil
	}
	anchor := reports[0]
	graceUntil := anchor.At.Add(startupGrace)
	for _, cur := range reports[1:] {
		dt := cur.At.Sub(anchor.At)
		switch {
		case dt > maxInterval:
			// A gap this long is a new play, with its own startup.
			graceUntil = cur.At.Add(startupGrace)
			anchor = cur
			continue
		case anchor.Paused || cur.Paused:
			anchor = cur
			continue
		case dt < minInterval:
			continue
		}
		advance := cur.PositionSeconds - anchor.PositionSeconds
		if advance < -seekBackSeconds || advance > seekForwardRatio*dt.Seconds() {
			graceUntil = cur.At.Add(seekGrace)
			anchor = cur
			continue
		}
		if anchor.At.Before(graceUntil) {
			anchor = cur
			continue
		}
		if advance < stallAdvanceRatio*dt.Seconds() {
			lost := dt - time.Duration(max(0, advance)*float64(time.Second))
			spans = append(spans, span{from: anchor.At, to: cur.At, lost: lost})
		}
		anchor = cur
	}
	return spans
}

func mergeSpans(spans []span) []span {
	if len(spans) == 0 {
		return nil
	}
	slices.SortStableFunc(spans, func(a, b span) int { return a.from.Compare(b.from) })
	out := []span{spans[0]}
	for _, s := range spans[1:] {
		last := &out[len(out)-1]
		if s.from.Sub(last.to) <= mergeGap {
			if s.to.After(last.to) {
				last.to = s.to
			}
			last.lost += s.lost
			continue
		}
		out = append(out, s)
	}
	return out
}

func incidentID(key StreamKey, from time.Time) string {
	sum := sha256.Sum256([]byte(key.SessionID + "\x00" + key.MediaID + "\x00" + from.UTC().Format(time.RFC3339Nano)))
	return hex.EncodeToString(sum[:8])
}

// OperatorIncident is the window an operator asks about when no incident
// covers a stream at a time: the minute before it.
func OperatorIncident(key StreamKey, at time.Time) Incident {
	from := at.Add(-operatorWindow)
	return Incident{ID: incidentID(key, from), Stream: key, From: from, To: at, Source: SourceOperator}
}

// Covering returns the incident on key whose span holds at, if any.
func Covering(incidents []Incident, key StreamKey, at time.Time) (Incident, bool) {
	for _, inc := range incidents {
		if inc.Stream == key && !at.Before(inc.From) && !at.After(inc.To) {
			return inc, true
		}
	}
	return Incident{}, false
}

// StreamAt is the stream of sessionID last seen at or before at, in a report
// or a sample, so an operator can name a session and a time without knowing
// which Media it was playing. A sample lists every stream the session still
// holds a grant for, so it cannot tell which one is playing: the session's
// latest report names it, and holds while the latest sample still lists it.
// Only a later sample that no longer lists it moves the answer on, to that
// sample's first stream.
func StreamAt(t Timeline, sessionID string, at time.Time) (StreamKey, bool) {
	var reported StreamKey
	var reportedAt time.Time
	for _, r := range t.Reports {
		if r.Stream.SessionID == sessionID && !r.At.After(at) && (reported == StreamKey{} || !r.At.Before(reportedAt)) {
			reported, reportedAt = r.Stream, r.At
		}
	}
	var sampled []StreamKey
	var sampledAt time.Time
	for _, tk := range t.Ticks {
		if tk.At.After(at) || (sampled != nil && tk.At.Before(sampledAt)) {
			continue
		}
		var keys []StreamKey
		for _, st := range tk.Streams {
			if st.Stream.SessionID == sessionID {
				keys = append(keys, st.Stream)
			}
		}
		if keys != nil {
			sampled, sampledAt = keys, tk.At
		}
	}
	switch {
	case sampled == nil || (reported != StreamKey{} && !sampledAt.After(reportedAt)):
		return reported, reported != StreamKey{}
	case slices.Contains(sampled, reported):
		return reported, true
	default:
		return sampled[0], true
	}
}

// sortFindings orders findings by confidence, unknown confidence last.
func sortFindings(f []Finding) {
	slices.SortStableFunc(f, func(a, b Finding) int {
		if a.ConfidenceKnown != b.ConfidenceKnown {
			if a.ConfidenceKnown {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.Confidence, a.Confidence)
	})
}
