//go:build !io_e2e

package app

import (
	"context"

	"github.com/beamfall/core/internal/scrape"
)

// scrapeEngineTestOptions returns no extra options outside io_e2e builds; see
// scrape_loopback_on.go.
func scrapeEngineTestOptions(context.Context) []scrape.Option { return nil }
