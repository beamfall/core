package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/push"
	"github.com/beamfall/core/internal/store"
)

// watchlistArrivalInterval spaces watchlist-arrival passes. Arrivals are a
// digest, not a live feed, so a pass every few minutes is enough.
const watchlistArrivalInterval = 2 * time.Minute

// watchlistArrivalPass returns one watchlist-arrival pass: it records inbox
// notifications for new children of watchlisted containers and pushes those
// the recipient's preferences allow (CORE-4257).
func watchlistArrivalPass(graphHandler *graph.Handler, st *store.Store, dispatcher *push.Dispatcher, logger *slog.Logger) func(context.Context) {
	return func(ctx context.Context) {
		notifications, err := graphHandler.RecordWatchlistArrivals(ctx, time.Now())
		if err != nil {
			if ctx.Err() == nil {
				logger.Warn("watchlist arrival pass failed", "error", err.Error())
			}
			return
		}
		sendSubscriptionNotifications(ctx, st, dispatcher, logger, notifications)
	}
}

// runWatchlistArrivals runs pass every interval until ctx is done. The first
// pass waits one interval so startup work is not contended.
func runWatchlistArrivals(ctx context.Context, interval time.Duration, pass func(context.Context)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pass(ctx)
		}
	}
}
