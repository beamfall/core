package sourcehealth

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func TestTrackerScenarios(t *testing.T) {
	start := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)

	type step struct {
		advance time.Duration
		record  *bool
		forget  bool
		want    Status
		retry   *bool
	}

	okVal := true
	failVal := false
	boolPtr := func(v bool) *bool { return &v }

	cases := []struct {
		name  string
		id    string
		steps []step
	}{
		{
			name: "unknown source reports not known and allows retry",
			id:   "/media/films",
			steps: []step{
				{
					want:  Status{},
					retry: boolPtr(true),
				},
			},
		},
		{
			name: "first failure sets FailingSince and 30s backoff",
			id:   "/media/nas",
			steps: []step{
				{
					record: &okVal,
					want: Status{
						Known:       true,
						Healthy:     true,
						LastSuccess: start,
					},
					retry: boolPtr(true),
				},
				{
					advance: 5 * time.Minute,
					record:  &failVal,
					want: Status{
						Known:               true,
						Healthy:             false,
						LastSuccess:         start,
						FailingSince:        start.Add(5 * time.Minute),
						ConsecutiveFailures: 1,
						NextRetry:           start.Add(5*time.Minute + 30*time.Second),
					},
					retry: boolPtr(false),
				},
			},
		},
		{
			name: "consecutive failures double backoff until 30m cap and preserve FailingSince",
			id:   "plugin.remote",
			steps: []step{
				{
					record: &failVal, // #1: 30s
					want: Status{
						Known:               true,
						Healthy:             false,
						FailingSince:        start,
						ConsecutiveFailures: 1,
						NextRetry:           start.Add(30 * time.Second),
					},
				},
				{
					advance: 30 * time.Second,
					record:  &failVal, // #2: 1m
					want: Status{
						Known:               true,
						Healthy:             false,
						FailingSince:        start,
						ConsecutiveFailures: 2,
						NextRetry:           start.Add(30*time.Second + time.Minute),
					},
				},
				{
					advance: time.Minute,
					record:  &failVal, // #3: 2m
					want: Status{
						Known:               true,
						Healthy:             false,
						FailingSince:        start,
						ConsecutiveFailures: 3,
						NextRetry:           start.Add(90*time.Second + 2*time.Minute),
					},
				},
				{
					advance: 2 * time.Minute,
					record:  &failVal, // #4: 4m
					want: Status{
						Known:               true,
						Healthy:             false,
						FailingSince:        start,
						ConsecutiveFailures: 4,
						NextRetry:           start.Add(210*time.Second + 4*time.Minute),
					},
				},
				{
					advance: 4 * time.Minute,
					record:  &failVal, // #5: 8m
					want: Status{
						Known:               true,
						Healthy:             false,
						FailingSince:        start,
						ConsecutiveFailures: 5,
						NextRetry:           start.Add(450*time.Second + 8*time.Minute),
					},
				},
				{
					advance: 8 * time.Minute,
					record:  &failVal, // #6: 16m
					want: Status{
						Known:               true,
						Healthy:             false,
						FailingSince:        start,
						ConsecutiveFailures: 6,
						NextRetry:           start.Add(930*time.Second + 16*time.Minute),
					},
				},
				{
					advance: 16 * time.Minute,
					record:  &failVal, // #7: 32m -> capped at 30m
					want: Status{
						Known:               true,
						Healthy:             false,
						FailingSince:        start,
						ConsecutiveFailures: 7,
						NextRetry:           start.Add(1890*time.Second + 30*time.Minute),
					},
				},
				{
					advance: 30 * time.Minute,
					record:  &failVal, // #8: stays capped at 30m
					want: Status{
						Known:               true,
						Healthy:             false,
						FailingSince:        start,
						ConsecutiveFailures: 8,
						NextRetry:           start.Add(1890*time.Second + 60*time.Minute),
					},
				},
			},
		},
		{
			name: "recovery resets failures, FailingSince and backoff; next failure starts a fresh run",
			id:   "https://remote.example",
			steps: []step{
				{
					record: &failVal,
					want: Status{
						Known:               true,
						Healthy:             false,
						FailingSince:        start,
						ConsecutiveFailures: 1,
						NextRetry:           start.Add(30 * time.Second),
					},
				},
				{
					advance: 30 * time.Second,
					record:  &failVal,
					want: Status{
						Known:               true,
						Healthy:             false,
						FailingSince:        start,
						ConsecutiveFailures: 2,
						NextRetry:           start.Add(90 * time.Second),
					},
				},
				{
					advance: 2 * time.Minute,
					record:  &okVal,
					want: Status{
						Known:       true,
						Healthy:     true,
						LastSuccess: start.Add(150 * time.Second),
					},
					retry: boolPtr(true),
				},
				{
					advance: 10 * time.Second,
					record:  &failVal,
					want: Status{
						Known:               true,
						Healthy:             false,
						LastSuccess:         start.Add(150 * time.Second),
						FailingSince:        start.Add(160 * time.Second),
						ConsecutiveFailures: 1,
						NextRetry:           start.Add(190 * time.Second),
					},
					retry: boolPtr(false),
				},
			},
		},
		{
			name: "never-succeeded source keeps zero LastSuccess",
			id:   "/mnt/offline",
			steps: []step{
				{
					record: &failVal,
					want: Status{
						Known:               true,
						Healthy:             false,
						FailingSince:        start,
						ConsecutiveFailures: 1,
						NextRetry:           start.Add(30 * time.Second),
					},
				},
				{
					advance: 30 * time.Second,
					record:  &failVal,
					want: Status{
						Known:               true,
						Healthy:             false,
						FailingSince:        start,
						ConsecutiveFailures: 2,
						NextRetry:           start.Add(90 * time.Second),
					},
				},
			},
		},
		{
			name: "ShouldRetry gates strictly until now >= NextRetry",
			id:   "/media/gate",
			steps: []step{
				{
					record: &failVal,
					want: Status{
						Known:               true,
						Healthy:             false,
						FailingSince:        start,
						ConsecutiveFailures: 1,
						NextRetry:           start.Add(30 * time.Second),
					},
					retry: boolPtr(false),
				},
				{
					advance: 29*time.Second + 999*time.Millisecond,
					want: Status{
						Known:               true,
						Healthy:             false,
						FailingSince:        start,
						ConsecutiveFailures: 1,
						NextRetry:           start.Add(30 * time.Second),
					},
					retry: boolPtr(false),
				},
				{
					advance: time.Millisecond,
					want: Status{
						Known:               true,
						Healthy:             false,
						FailingSince:        start,
						ConsecutiveFailures: 1,
						NextRetry:           start.Add(30 * time.Second),
					},
					retry: boolPtr(true),
				},
				{
					advance: time.Second,
					want: Status{
						Known:               true,
						Healthy:             false,
						FailingSince:        start,
						ConsecutiveFailures: 1,
						NextRetry:           start.Add(30 * time.Second),
					},
					retry: boolPtr(true),
				},
			},
		},
		{
			name: "Forget clears tracked state and re-enables immediate retry",
			id:   "/media/removed",
			steps: []step{
				{
					record: &failVal,
					want: Status{
						Known:               true,
						Healthy:             false,
						FailingSince:        start,
						ConsecutiveFailures: 1,
						NextRetry:           start.Add(30 * time.Second),
					},
					retry: boolPtr(false),
				},
				{
					forget: true,
					want:   Status{},
					retry:  boolPtr(true),
				},
				{
					advance: time.Minute,
					record:  &failVal,
					want: Status{
						Known:               true,
						Healthy:             false,
						FailingSince:        start.Add(time.Minute),
						ConsecutiveFailures: 1,
						NextRetry:           start.Add(90 * time.Second),
					},
					retry: boolPtr(false),
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clock := newFakeClock(start)
			tr := NewTracker(Options{Now: clock.Now})

			for i, st := range tc.steps {
				if st.advance != 0 {
					clock.Advance(st.advance)
				}
				if st.record != nil {
					tr.Record(tc.id, *st.record)
				}
				if st.forget {
					tr.Forget(tc.id)
				}

				got := tr.Status(tc.id)
				if got != st.want {
					t.Fatalf("step %d: Status(%q) = %+v, want %+v", i, tc.id, got, st.want)
				}
				if st.retry != nil {
					if gotRetry := tr.ShouldRetry(tc.id); gotRetry != *st.retry {
						t.Fatalf("step %d: ShouldRetry(%q) = %v, want %v", i, tc.id, gotRetry, *st.retry)
					}
				}
			}
		})
	}
}

func TestTrackerConcurrentRecord(t *testing.T) {
	clock := newFakeClock(time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC))
	tr := NewTracker(Options{Now: clock.Now})

	const workers = 16
	const iterations = 100

	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func(worker int) {
			defer wg.Done()
			id := fmt.Sprintf("source-%d", worker%4)
			for i := 0; i < iterations; i++ {
				clock.Advance(time.Second)
				tr.Record(id, i%3 == 0)
				_ = tr.Status(id)
				_ = tr.ShouldRetry(id)
				if i%25 == 0 {
					tr.Forget(fmt.Sprintf("ephemeral-%d", worker))
				}
			}
		}(w)
	}
	wg.Wait()

	for i := 0; i < 4; i++ {
		id := fmt.Sprintf("source-%d", i)
		st := tr.Status(id)
		if !st.Known {
			t.Fatalf("expected %q to be known after concurrent Record calls", id)
		}
		if st.Healthy && st.ConsecutiveFailures != 0 {
			t.Fatalf("healthy source %q has ConsecutiveFailures = %d", id, st.ConsecutiveFailures)
		}
		if !st.Healthy && (st.ConsecutiveFailures == 0 || st.FailingSince.IsZero() || st.NextRetry.IsZero()) {
			t.Fatalf("unhealthy source %q has inconsistent status %+v", id, st)
		}
	}
}
