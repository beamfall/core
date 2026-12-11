//go:build io_e2e

package apptest

import (
	"context"

	"github.com/beamfall/core/internal/app"
)

// WithInsecureLoopbackScrape opts the booted Harness's scrape.Engine into
// scrape.WithInsecureLoopback() so io_e2e journeys can drive feed/enclosure
// jobs against loopback httptest doubles without weakening production SSRF
// guards.
func WithInsecureLoopbackScrape() Option {
	return func(o *options) {
		prev := o.ctxWrap
		o.ctxWrap = func(ctx context.Context) context.Context {
			if prev != nil {
				ctx = prev(ctx)
			}
			return app.WithInsecureLoopbackScrape(ctx)
		}
	}
}
