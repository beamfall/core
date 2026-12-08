package stalldiag

import (
	"slices"
	"testing"
	"time"
)

var (
	t0    = time.Date(2026, 12, 8, 20, 0, 0, 0, time.UTC)
	key   = StreamKey{SessionID: "s1", MediaID: "m1"}
	other = StreamKey{SessionID: "s2", MediaID: "m2"}
)

func at(sec float64) time.Time { return t0.Add(time.Duration(sec * float64(time.Second))) }

// pos is one report: seconds after t0, position, paused.
type pos struct {
	sec, position float64
	paused        bool
}

func reports(k StreamKey, ps ...pos) []Report {
	out := make([]Report, len(ps))
	for i, p := range ps {
		out[i] = Report{Stream: k, At: at(p.sec), PositionSeconds: p.position, Paused: p.paused}
	}
	return out
}

// steady returns reports every step seconds from from to to, advancing in
// real time from position start.
func steady(from, to, step, start float64) []pos {
	var ps []pos
	for s := from; s <= to; s += step {
		ps = append(ps, pos{sec: s, position: start + (s - from)})
	}
	return ps
}

func TestDetectInference(t *testing.T) {
	cases := []struct {
		name string
		ps   []pos
		want []Incident
	}{
		{
			name: "position stands still while playing",
			ps:   append(steady(0, 60, 10, 0), pos{70, 60, false}, pos{80, 60, false}, pos{90, 70, false}, pos{100, 80, false}),
			want: []Incident{{From: at(60), To: at(80), Lost: 20 * time.Second, Source: SourceInferred}},
		},
		{
			name: "slow progress loses the shortfall",
			ps:   append(steady(0, 60, 10, 0), pos{70, 62, false}, pos{80, 64, false}, pos{90, 66, false}, pos{100, 76, false}),
			want: []Incident{{From: at(60), To: at(90), Lost: 24 * time.Second, Source: SourceInferred}},
		},
		{
			name: "frequent reports fold into longer intervals",
			ps: func() []pos {
				ps := steady(0, 60, 2, 0)
				for s := 62.0; s <= 80; s += 2 {
					ps = append(ps, pos{s, 60, false})
				}
				return append(ps, pos{82, 62, false}, pos{84, 64, false})
			}(),
			// Reports under 5 s apart fold into 6 s intervals: 60-66-72-78.
			want: []Incident{{From: at(60), To: at(78), Lost: 18 * time.Second, Source: SourceInferred}},
		},
		{
			name: "short stalls within a minute merge",
			ps: []pos{
				{0, 0, false}, {10, 10, false}, {20, 20, false}, {30, 30, false}, {40, 40, false},
				{50, 40, false}, {60, 50, false}, {70, 60, false}, {80, 70, false}, {90, 70, false}, {100, 80, false},
			},
			want: []Incident{{From: at(40), To: at(90), Lost: 20 * time.Second, Source: SourceInferred}},
		},
		{
			name: "a single short stall is ignored",
			ps:   append(steady(0, 60, 10, 0), pos{70, 60, false}, pos{80, 70, false}),
		},
		{
			name: "paused",
			ps:   append(steady(0, 60, 10, 0), pos{70, 60, true}, pos{80, 60, true}, pos{90, 60, true}, pos{100, 70, false}),
		},
		{
			name: "startup grace",
			ps:   []pos{{0, 0, false}, {10, 0, false}, {20, 0, false}, {30, 0, false}, {40, 10, false}, {50, 20, false}},
		},
		{
			name: "a new play after a long gap has its own startup grace",
			ps:   append(steady(0, 30, 10, 0), pos{200, 30, false}, pos{210, 30, false}, pos{220, 30, false}, pos{230, 40, false}),
		},
		{
			name: "seek backwards then rebuffer in the seek grace",
			ps:   append(steady(0, 60, 10, 0), pos{70, 5, false}, pos{80, 5, false}, pos{90, 15, false}, pos{100, 25, false}),
		},
		{
			name: "seek forwards",
			ps:   append(steady(0, 60, 10, 0), pos{70, 600, false}, pos{80, 600, false}, pos{90, 610, false}),
		},
		{
			name: "interval longer than 90 seconds",
			ps:   append(steady(0, 60, 10, 0), pos{160, 60, false}, pos{170, 70, false}),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Detect(Timeline{Reports: reports(key, tc.ps...)})
			assertIncidents(t, got, tc.want)
		})
	}
}

func TestDetectClientReports(t *testing.T) {
	rs := reports(key, steady(0, 200, 10, 0)...)
	for i := range rs {
		rs[i].RebufferReported = true
	}
	// Position stands still, but the client reports no rebuffer there: a
	// reporting client is never inferred.
	rs[7].PositionSeconds, rs[8].PositionSeconds = rs[6].PositionSeconds, rs[6].PositionSeconds
	rs[4].Rebuffer = 4 * time.Second
	rs[15].Rebuffer = 2 * time.Second // too short, and too far to merge

	got := Detect(Timeline{Reports: rs})
	assertIncidents(t, got, []Incident{{From: at(36), To: at(40), Lost: 4 * time.Second, Source: SourceClient}})
}

func TestDetectStreamsIndependentlyAndNewestIDsStable(t *testing.T) {
	rs := append(
		reports(key, append(steady(0, 60, 10, 0), pos{70, 60, false}, pos{80, 60, false}, pos{90, 70, false})...),
		reports(other, steady(0, 90, 10, 0)...)...,
	)
	got := Detect(Timeline{Reports: rs})
	if len(got) != 1 || got[0].Stream != key {
		t.Fatalf("incidents = %+v, want one on %v", got, key)
	}
	again := Detect(Timeline{Reports: rs})
	if got[0].ID == "" || got[0].ID != again[0].ID {
		t.Fatalf("incident IDs %q and %q, want stable and non-empty", got[0].ID, again[0].ID)
	}
}

func TestCoveringAndOperatorIncident(t *testing.T) {
	inc := Incident{ID: "a", Stream: key, From: at(60), To: at(80)}
	if _, ok := Covering([]Incident{inc}, key, at(70)); !ok {
		t.Fatal("Covering missed an incident holding the time")
	}
	if _, ok := Covering([]Incident{inc}, key, at(90)); ok {
		t.Fatal("Covering matched outside the incident")
	}
	if _, ok := Covering([]Incident{inc}, other, at(70)); ok {
		t.Fatal("Covering matched another stream")
	}
	op := OperatorIncident(key, at(300))
	if op.Source != SourceOperator || !op.From.Equal(at(240)) || !op.To.Equal(at(300)) || op.Stream != key {
		t.Fatalf("OperatorIncident = %+v", op)
	}
}

func assertIncidents(t *testing.T, got, want []Incident) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d incidents %+v, want %d %+v", len(got), got, len(want), want)
	}
	for i := range want {
		g, w := got[i], want[i]
		if !g.From.Equal(w.From) || !g.To.Equal(w.To) || g.Lost != w.Lost || g.Source != w.Source {
			t.Errorf("incident %d = from %v to %v lost %v source %s, want from %v to %v lost %v source %s",
				i, g.From.Sub(t0), g.To.Sub(t0), g.Lost, g.Source, w.From.Sub(t0), w.To.Sub(t0), w.Lost, w.Source)
		}
	}
}

// ticks returns a tick every 15 seconds from -300 s to +300 s, each made by
// fn from its offset in seconds.
func ticks(fn func(sec float64) Tick) []Tick {
	var out []Tick
	for s := -300.0; s <= 300; s += 15 {
		tk := fn(s)
		tk.At = at(s)
		out = append(out, tk)
	}
	return out
}

func healthy(cpu, sent float64, latency time.Duration, streams ...StreamSample) Tick {
	return Tick{
		Host:    Host{CPUPercent: cpu, CPUKnown: true, SentBitsPerSecond: sent, SentKnown: true},
		Server:  Server{Known: true, OK: true, Latency: latency},
		Streams: streams,
	}
}

func direct(k StreamKey, remote bool, bps int) StreamSample {
	return StreamSample{Stream: k, Remote: remote, Method: "direct", BitsPerSecond: bps}
}

func transcode(k StreamKey, speed float64, lead time.Duration) StreamSample {
	return StreamSample{
		Stream: k, Method: "transcode", BitsPerSecond: 8_000_000,
		EncodeSpeed: speed, EncodeSpeedKnown: true, EncodeLead: lead, EncodeLeadKnown: true,
	}
}

// inStall reports whether sec falls in the near window of the incident
// used by TestAnalyse (from 60 s to 80 s).
func inStall(sec float64) bool { return sec >= 30 && sec <= 80 }

func TestAnalyse(t *testing.T) {
	inc := Incident{ID: "i", Stream: key, From: at(60), To: at(80), Lost: 20 * time.Second, Source: SourceInferred}
	ms := time.Millisecond
	cases := []struct {
		name       string
		ticks      []Tick
		settings   Settings
		top        Cause
		confidence float64 // of the top finding; negative for unknown
		evidence   []string
		fixes      []string
		absent     []Cause
	}{
		{
			name: "slow transcode",
			ticks: ticks(func(s float64) Tick {
				if inStall(s) {
					return healthy(60, 10e6, 20*ms, transcode(key, 0.7, 4*time.Second))
				}
				return healthy(60, 10e6, 20*ms, transcode(key, 1.4, 40*time.Second))
			}),
			top: CauseTranscodeSlow, confidence: 0.9,
			evidence: []string{EvidenceEncodeSpeed, EvidenceEncodeLeadSeconds},
			fixes:    []string{FixEnableHardwareTranscode},
			absent:   []Cause{CauseClient},
		},
		{
			name: "an encoder paused because it is ahead is never slow",
			ticks: ticks(func(float64) Tick {
				st := transcode(key, 0.5, 4*time.Second)
				st.EncoderPaused = true
				return healthy(30, 10e6, 20*ms, st)
			}),
			top: CauseClient, confidence: -1,
			absent: []Cause{CauseTranscodeSlow},
		},
		{
			name: "CPU saturated by transcodes",
			ticks: ticks(func(s float64) Tick {
				cpu := 40.0
				if inStall(s) {
					cpu = 97
				}
				return healthy(cpu, 10e6, 20*ms, transcode(key, 1.3, 30*time.Second), transcode(other, 1.1, 30*time.Second))
			}),
			top: CauseCPUSaturated, confidence: 0.8,
			evidence: []string{EvidenceCPUPercent, EvidenceConcurrentTranscodes},
			fixes:    []string{FixReduceConcurrentTranscodes},
		},
		{
			name: "CPU spikes outside the window are ignored",
			ticks: ticks(func(s float64) Tick {
				if s == -300 {
					return healthy(99, 10e6, 20*ms, direct(key, false, 8e6))
				}
				return healthy(30, 10e6, 20*ms, direct(key, false, 8e6))
			}),
			top: CauseClient, confidence: -1,
			absent: []Cause{CauseCPUSaturated},
		},
		{
			name: "full upload for a remote viewer",
			ticks: ticks(func(s float64) Tick {
				sent := 8e6
				if inStall(s) {
					sent = 19e6
				}
				return healthy(30, sent, 20*ms, direct(key, true, 8e6), direct(other, true, 10e6))
			}),
			settings: Settings{UploadCapacity: 20e6},
			top:      CauseUploadSaturated, confidence: 0.75,
			evidence: []string{EvidenceUploadBPS, EvidenceUploadCapacityBPS, EvidenceRemoteStreams},
			fixes:    []string{FixLowerRemoteBitrate},
		},
		{
			name: "full upload against an estimated capacity",
			ticks: ticks(func(s float64) Tick {
				sent := 8e6
				if inStall(s) {
					sent = 19e6
				}
				return healthy(30, sent, 20*ms, direct(key, true, 8e6), direct(other, true, 10e6))
			}),
			top: CauseUploadSaturated, confidence: 0.65,
			fixes: []string{FixSetUploadCapacity},
		},
		{
			name: "a full upload does not explain a local viewer",
			ticks: ticks(func(float64) Tick {
				return healthy(30, 19e6, 20*ms, direct(key, false, 8e6))
			}),
			settings: Settings{UploadCapacity: 20e6},
			top:      CauseClient, confidence: -1,
			absent: []Cause{CauseUploadSaturated},
		},
		{
			name: "bitrate over the remote path",
			ticks: ticks(func(float64) Tick {
				return healthy(30, 15e6, 20*ms, direct(key, true, 15e6))
			}),
			settings: Settings{UploadCapacity: 20e6},
			top:      CauseBitrateOverPath, confidence: 0.55,
			evidence: []string{EvidenceStreamBitrateBPS, EvidenceUploadCapacityBPS},
			fixes:    []string{FixLowerRemoteBitrate},
			absent:   []Cause{CauseUploadSaturated},
		},
		{
			name: "bitrate over a local path",
			ticks: ticks(func(float64) Tick {
				return healthy(30, 90e6, 20*ms, direct(key, false, 90e6))
			}),
			top: CauseBitrateOverPath, confidence: 0.45,
			fixes: []string{FixUseWiredConnection},
		},
		{
			name: "server unavailable",
			ticks: ticks(func(s float64) Tick {
				tk := healthy(30, 8e6, 20*ms, direct(key, false, 8e6))
				if s == 60 {
					tk.Server = Server{Known: true, OK: false}
				}
				return tk
			}),
			top: CauseServerUnavailable, confidence: 0.75,
			evidence: []string{EvidenceFailedChecks},
		},
		{
			name: "server latency spike",
			ticks: ticks(func(s float64) Tick {
				latency := 20 * ms
				if s == 75 {
					latency = 2 * time.Second
				}
				return healthy(30, 8e6, latency, direct(key, false, 8e6))
			}),
			top: CauseServerSlow, confidence: 0.5,
			evidence: []string{EvidenceServerLatencyMS, EvidenceServerLatencyMedianMS},
			absent:   []Cause{CauseClient},
		},
		{
			name: "no server cause falls back to the client",
			ticks: ticks(func(float64) Tick {
				return healthy(30, 8e6, 20*ms, direct(key, false, 8e6))
			}),
			top: CauseClient, confidence: -1,
			fixes: []string{FixCheckClientNetwork},
		},
		{
			name: "no samples at all falls back to the client",
			top:  CauseClient, confidence: -1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := Analyse(Timeline{Ticks: tc.ticks}, inc, tc.settings)
			if a.Incident.ID != inc.ID {
				t.Fatalf("analysis incident = %+v", a.Incident)
			}
			if len(a.Findings) == 0 {
				t.Fatal("no findings")
			}
			top := a.Findings[0]
			if top.Cause != tc.top {
				t.Fatalf("top finding = %s, want %s (all: %+v)", top.Cause, tc.top, a.Findings)
			}
			if tc.confidence < 0 {
				if top.ConfidenceKnown {
					t.Errorf("top confidence = %v, want unknown", top.Confidence)
				}
			} else if !top.ConfidenceKnown || !near(top.Confidence, tc.confidence) {
				t.Errorf("top confidence = %v (known %v), want %v", top.Confidence, top.ConfidenceKnown, tc.confidence)
			}
			for _, k := range tc.evidence {
				if !slices.ContainsFunc(top.Evidence, func(e Evidence) bool { return e.Key == k }) {
					t.Errorf("top finding lacks evidence %q: %+v", k, top.Evidence)
				}
			}
			for _, f := range tc.fixes {
				if !slices.Contains(top.Fixes, f) {
					t.Errorf("top finding lacks fix %q: %v", f, top.Fixes)
				}
			}
			if len(top.Fixes) == 0 {
				t.Error("top finding has no fixes")
			}
			for _, c := range tc.absent {
				if slices.ContainsFunc(a.Findings, func(f Finding) bool { return f.Cause == c }) {
					t.Errorf("finding %s present, want absent: %+v", c, a.Findings)
				}
			}
			for i := 1; i < len(a.Findings); i++ {
				prev, cur := a.Findings[i-1], a.Findings[i]
				if cur.ConfidenceKnown && (!prev.ConfidenceKnown || prev.Confidence < cur.Confidence) {
					t.Errorf("findings out of order: %+v", a.Findings)
				}
			}
		})
	}
}

func TestAnalyseCountsOtherStreams(t *testing.T) {
	inc := Incident{Stream: key, From: at(60), To: at(80)}
	a := Analyse(Timeline{Ticks: ticks(func(float64) Tick {
		return healthy(30, 8e6, 0, direct(key, false, 8e6), direct(other, false, 8e6))
	})}, inc, Settings{})
	if a.OtherStreams != 1 {
		t.Fatalf("OtherStreams = %d, want 1", a.OtherStreams)
	}
	if !a.UploadCapacityEstimated || a.UploadCapacity != 8e6 {
		t.Fatalf("upload capacity = %v estimated %v, want 8e6 estimated", a.UploadCapacity, a.UploadCapacityEstimated)
	}
}

func near(a, b float64) bool { return a-b < 1e-9 && b-a < 1e-9 }

func TestStreamAt(t *testing.T) {
	base := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	a := StreamKey{SessionID: "s", MediaID: "a"}
	b := StreamKey{SessionID: "s", MediaID: "b"}
	other := StreamKey{SessionID: "x", MediaID: "a"}
	tl := Timeline{
		Reports: []Report{{Stream: a, At: base}, {Stream: other, At: base.Add(50 * time.Second)}},
		Ticks:   []Tick{{At: base.Add(30 * time.Second), Streams: []StreamSample{{Stream: b}}}},
	}
	cases := []struct {
		at   time.Time
		want StreamKey
		ok   bool
	}{
		{at: base.Add(-time.Second)},
		{at: base.Add(10 * time.Second), want: a, ok: true},
		{at: base.Add(time.Minute), want: b, ok: true},
	}
	for _, tc := range cases {
		got, ok := StreamAt(tl, "s", tc.at)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("StreamAt(%v) = %+v %v, want %+v %v", tc.at, got, ok, tc.want, tc.ok)
		}
	}

	// The session moved from z-old to a-current while its z-old grant is
	// still active: samples list both, sorted, and the reports decide.
	old := StreamKey{SessionID: "s", MediaID: "z-old"}
	current := StreamKey{SessionID: "s", MediaID: "a-current"}
	switched := Timeline{
		Reports: []Report{{Stream: old, At: base}, {Stream: current, At: base.Add(20 * time.Second)}},
		Ticks:   []Tick{{At: base.Add(30 * time.Second), Streams: []StreamSample{{Stream: current}, {Stream: old}}}},
	}
	if got, ok := StreamAt(switched, "s", base.Add(time.Minute)); !ok || got != current {
		t.Fatalf("StreamAt after a switch = %+v %v, want %+v", got, ok, current)
	}
}
