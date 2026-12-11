//go:build io_e2e

package app

import (
	"context"
	"time"

	"github.com/beamfall/core/internal/ingest"
	"github.com/beamfall/core/internal/scrape"
)

type insecureLoopbackScrapeKey struct{}

// WithInsecureLoopbackScrape marks ctx so app.New passes
// scrape.WithInsecureLoopback() to its scrape.Engine (the same test seam used
// by internal/ioe2e/egress_scrape_test.go). Compiled only under the io_e2e
// build tag so production binaries never carry a loopback SSRF opt-out.
func WithInsecureLoopbackScrape(ctx context.Context) context.Context {
	return context.WithValue(ctx, insecureLoopbackScrapeKey{}, true)
}

func scrapeEngineTestOptions(ctx context.Context) []scrape.Option {
	if allow, _ := ctx.Value(insecureLoopbackScrapeKey{}).(bool); allow {
		return []scrape.Option{scrape.WithInsecureLoopback()}
	}
	return nil
}

// EnqueueSubscriptionPoll enqueues the durable ingest.PollJobKind job so
// io_e2e journeys can drive subscription polling synchronously through
// App.RunPendingJobs without running the background scheduler loop.
func (a *App) EnqueueSubscriptionPoll(ctx context.Context) error {
	job, err := ingest.NewPollJob(time.Now().UTC())
	if err != nil {
		return err
	}
	_, err = a.store.EnqueueJob(ctx, job)
	return err
}
