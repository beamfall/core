//go:build !beamfall_dev_live || beamfall_appstore

package app

import (
	"context"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/proxytee"
	"github.com/beamfall/core/internal/scrape"
)

func DevelopmentBundles(bundles []plugin.Bundle, _ *Hooks) []plugin.Bundle { return bundles }
func (*App) RefreshDevelopmentLive(context.Context) error                  { return nil }
func developmentOrigin(context.Context, string) (scrape.OriginResponse, bool, error) {
	return scrape.OriginResponse{}, false, nil
}
func proxyOrigin(engine *scrape.Engine) proxytee.OriginOpener { return engine }
