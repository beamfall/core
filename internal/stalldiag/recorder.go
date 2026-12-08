package stalldiag

import (
	"sync"
	"time"
)

// Defaults and limits for the Recorder.
const (
	DefaultInterval  = 15 * time.Second
	DefaultRetention = 6 * time.Hour
	MinInterval      = 5 * time.Second
	MaxInterval      = 5 * time.Minute
	MinRetention     = time.Minute
	MaxRetention     = 72 * time.Hour

	// MaxTicks, MaxReports and MaxStreamsPerTick bound memory whatever the
	// retention: the oldest entries go first.
	MaxTicks          = 20_000
	MaxReports        = 100_000
	MaxStreamsPerTick = 64
)

// Config is the Recorder's configuration. UploadCapacity is in bits per
// second; zero means unset.
type Config struct {
	Enabled        bool
	Interval       time.Duration
	Retention      time.Duration
	UploadCapacity float64
}

// DefaultConfig is sampling on, every 15 seconds, for 6 hours.
func DefaultConfig() Config {
	return Config{Enabled: true, Interval: DefaultInterval, Retention: DefaultRetention}
}

// Recorder holds a bounded in-memory Timeline. A nil or disabled Recorder
// records nothing. It is safe for concurrent use.
type Recorder struct {
	cfg     Config
	mu      sync.Mutex
	ticks   []Tick
	reports []Report
}

// NewRecorder returns a Recorder for cfg, clamping the interval and
// retention to their limits.
func NewRecorder(cfg Config) *Recorder {
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultInterval
	}
	if cfg.Retention <= 0 {
		cfg.Retention = DefaultRetention
	}
	cfg.Interval = min(max(cfg.Interval, MinInterval), MaxInterval)
	cfg.Retention = min(max(cfg.Retention, MinRetention), MaxRetention)
	return &Recorder{cfg: cfg}
}

// Config returns the Recorder's configuration; a nil Recorder reports
// disabled.
func (r *Recorder) Config() Config {
	if r == nil {
		return Config{}
	}
	return r.cfg
}

func (r *Recorder) enabled() bool { return r != nil && r.cfg.Enabled }

// ObserveReport records one progress report.
func (r *Recorder) ObserveReport(rep Report) {
	if !r.enabled() || rep.Stream.SessionID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reports = append(r.reports, rep)
	r.pruneLocked(rep.At)
}

// Record records one tick, keeping at most MaxStreamsPerTick streams.
func (r *Recorder) Record(tk Tick) {
	if !r.enabled() {
		return
	}
	if len(tk.Streams) > MaxStreamsPerTick {
		tk.Streams = tk.Streams[:MaxStreamsPerTick]
	}
	tk.Streams = append([]StreamSample(nil), tk.Streams...)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ticks = append(r.ticks, tk)
	r.pruneLocked(tk.At)
}

// Timeline returns a copy of what is held as of now, after dropping what
// has passed the retention window.
func (r *Recorder) Timeline(now time.Time) Timeline {
	if !r.enabled() {
		return Timeline{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(now)
	return Timeline{
		Ticks:   append([]Tick(nil), r.ticks...),
		Reports: append([]Report(nil), r.reports...),
	}
}

// Settings returns the analysis settings for the Recorder's configuration.
func (r *Recorder) Settings() Settings {
	return Settings{UploadCapacity: r.Config().UploadCapacity}
}

// pruneLocked drops entries older than the retention window before now and
// any past the count limits. Ticks and reports arrive in time order from
// one clock, so the oldest are at the front.
func (r *Recorder) pruneLocked(now time.Time) {
	cutoff := now.Add(-r.cfg.Retention)
	i := 0
	for i < len(r.ticks) && (r.ticks[i].At.Before(cutoff) || len(r.ticks)-i > MaxTicks) {
		i++
	}
	clear(r.ticks[:i])
	r.ticks = r.ticks[i:]
	j := 0
	for j < len(r.reports) && (r.reports[j].At.Before(cutoff) || len(r.reports)-j > MaxReports) {
		j++
	}
	clear(r.reports[:j])
	r.reports = r.reports[j:]
}
