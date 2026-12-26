package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/beamfall/core/internal/push"
	"github.com/beamfall/core/internal/store"
)

// notificationDeliveryWorker is owned and joined by the server jobs context.
// Retention runs even when the operator disables push.
func notificationDeliveryWorker(st *store.Store, dispatcher *push.Dispatcher, logger *slog.Logger) func(context.Context) {
	return func(ctx context.Context) {
		// Retention and provider timeouts must not starve each other.
		if !dispatcher.Configured() {
			runNotificationRetention(ctx, st, logger)
			return
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			runNotificationRetention(ctx, st, logger)
		}()
		defer func() { <-done }()
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if err := deliverNotifications(ctx, st, dispatcher, logger); err != nil && ctx.Err() == nil {
					logger.Warn("notification queue unavailable")
				}
			}
		}
	}
}

func runNotificationRetention(ctx context.Context, st *store.Store, logger *slog.Logger) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-timer.C:
			if err := st.ExpireNotifications(ctx, now); err != nil && ctx.Err() == nil {
				logger.Warn("notification expiry failed")
			}
			timer.Reset(15 * time.Minute)
		}
	}
}

func deliverNotifications(ctx context.Context, st *store.Store, dispatcher *push.Dispatcher, logger *slog.Logger) error {
	for range 32 {
		d, ok, err := st.NextNotificationDelivery(ctx, time.Now())
		if err != nil || !ok {
			return err
		}
		sendCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		sendErr := dispatcher.SendTo(sendCtx, push.PushPlatform(d.Platform), d.Token, push.Payload{Type: string(d.Kind), EventID: d.ID})
		cancel()
		if sendErr != nil && ctx.Err() == nil {
			// Provider errors can contain tokens or subscription URLs.
			logger.Warn("notification delivery failed", "event", d.ID)
		}
		if err := st.FinishNotificationDelivery(ctx, d, sendErr == nil, time.Now()); err != nil {
			return err
		}
	}
	return nil
}
