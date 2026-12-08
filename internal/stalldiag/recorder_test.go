package stalldiag

import (
	"sync"
	"testing"
	"time"
)

func TestRecorderDisabledRecordsNothing(t *testing.T) {
	for name, r := range map[string]*Recorder{
		"nil":      nil,
		"disabled": NewRecorder(Config{Enabled: false}),
	} {
		t.Run(name, func(t *testing.T) {
			r.ObserveReport(Report{Stream: key, At: t0})
			r.Record(Tick{At: t0, Streams: []StreamSample{{Stream: key}}})
			tl := r.Timeline(t0)
			if len(tl.Ticks) != 0 || len(tl.Reports) != 0 {
				t.Fatalf("timeline = %+v, want empty", tl)
			}
			if r.Config().Enabled {
				t.Fatal("Config().Enabled = true")
			}
		})
	}
}

func TestRecorderRetention(t *testing.T) {
	r := NewRecorder(Config{Enabled: true, Interval: 15 * time.Second, Retention: time.Minute})
	r.Record(Tick{At: t0})
	r.ObserveReport(Report{Stream: key, At: t0})
	r.Record(Tick{At: t0.Add(45 * time.Second)})
	r.ObserveReport(Report{Stream: key, At: t0.Add(45 * time.Second)})

	tl := r.Timeline(t0.Add(50 * time.Second))
	if len(tl.Ticks) != 2 || len(tl.Reports) != 2 {
		t.Fatalf("within retention: %d ticks %d reports, want 2 and 2", len(tl.Ticks), len(tl.Reports))
	}
	tl = r.Timeline(t0.Add(90 * time.Second))
	if len(tl.Ticks) != 1 || len(tl.Reports) != 1 || !tl.Ticks[0].At.Equal(t0.Add(45*time.Second)) {
		t.Fatalf("after retention: %+v, want only the newer tick and report", tl)
	}
	if tl = r.Timeline(t0.Add(time.Hour)); len(tl.Ticks)+len(tl.Reports) != 0 {
		t.Fatalf("long after: %+v, want empty", tl)
	}
}

func TestRecorderCountLimits(t *testing.T) {
	r := NewRecorder(Config{Enabled: true, Retention: MaxRetention})
	streams := make([]StreamSample, MaxStreamsPerTick+10)
	for i := range streams {
		streams[i] = StreamSample{Stream: StreamKey{SessionID: "s", MediaID: string(rune('a' + i%26))}}
	}
	r.Record(Tick{At: t0, Streams: streams})
	for i := range MaxTicks + 5 {
		r.Record(Tick{At: t0.Add(time.Duration(i+1) * time.Second)})
	}
	for i := range MaxReports + 5 {
		r.ObserveReport(Report{Stream: key, At: t0.Add(time.Duration(i) * time.Millisecond)})
	}
	tl := r.Timeline(t0.Add(time.Duration(MaxTicks+5) * time.Second))
	if len(tl.Ticks) != MaxTicks || len(tl.Reports) != MaxReports {
		t.Fatalf("held %d ticks %d reports, want %d and %d", len(tl.Ticks), len(tl.Reports), MaxTicks, MaxReports)
	}

	r2 := NewRecorder(DefaultConfig())
	r2.Record(Tick{At: t0, Streams: streams})
	if got := len(r2.Timeline(t0).Ticks[0].Streams); got != MaxStreamsPerTick {
		t.Fatalf("tick holds %d streams, want %d", got, MaxStreamsPerTick)
	}
}

func TestRecorderReportsWithoutSessionAreDropped(t *testing.T) {
	r := NewRecorder(DefaultConfig())
	r.ObserveReport(Report{At: t0})
	if n := len(r.Timeline(t0).Reports); n != 0 {
		t.Fatalf("held %d reports, want 0", n)
	}
}

func TestNewRecorderClampsConfig(t *testing.T) {
	cases := []struct {
		in             Config
		interval, keep time.Duration
	}{
		{Config{Enabled: true}, DefaultInterval, DefaultRetention},
		{Config{Enabled: true, Interval: time.Second, Retention: time.Second}, MinInterval, MinRetention},
		{Config{Enabled: true, Interval: time.Hour, Retention: 1000 * time.Hour}, MaxInterval, MaxRetention},
	}
	for _, tc := range cases {
		got := NewRecorder(tc.in).Config()
		if got.Interval != tc.interval || got.Retention != tc.keep {
			t.Errorf("NewRecorder(%+v) = interval %v retention %v, want %v and %v", tc.in, got.Interval, got.Retention, tc.interval, tc.keep)
		}
	}
	if c := DefaultConfig(); !c.Enabled || c.Interval != 15*time.Second || c.Retention != 6*time.Hour {
		t.Fatalf("DefaultConfig = %+v", c)
	}
}

func TestRecorderConcurrentUse(t *testing.T) {
	r := NewRecorder(DefaultConfig())
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Go(func() {
			for i := range 200 {
				now := t0.Add(time.Duration(i) * time.Second)
				switch g {
				case 0:
					r.Record(Tick{At: now})
				case 1:
					r.ObserveReport(Report{Stream: key, At: now})
				default:
					Detect(r.Timeline(now))
				}
			}
		})
	}
	wg.Wait()
}

func TestRecorderFeedsDetection(t *testing.T) {
	r := NewRecorder(DefaultConfig())
	for _, rep := range reports(key, append(steady(0, 60, 10, 0), pos{70, 60, false}, pos{80, 60, false}, pos{90, 70, false})...) {
		r.ObserveReport(rep)
	}
	got := Detect(r.Timeline(at(90)))
	assertIncidents(t, got, []Incident{{From: at(60), To: at(80), Lost: 20 * time.Second, Source: SourceInferred}})
}
