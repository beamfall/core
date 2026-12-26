package app

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/beamfall/core/internal/conductor"
	"github.com/beamfall/core/internal/push"
	"github.com/beamfall/core/internal/store"
)

// notificationDeliveryWorker is owned and joined by the server jobs context.
// Retention runs even when the operator disables push.
func notificationDeliveryWorker(st *store.Store, dispatcher *push.Dispatcher, parties *conductor.Registry, logger *slog.Logger) func(context.Context) {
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
		pool := newNotificationPool(parties)
		defer pool.workers.Wait()
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if err := pool.dispatch(ctx, st, dispatcher, logger); err != nil && ctx.Err() == nil {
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

const notificationConcurrency = 8

// Sharing slots across ticks lets newly queued work start while a slow
// request from an earlier drain is still waiting for its provider.
type notificationPool struct {
	parties *conductor.Registry
	workers sync.WaitGroup
	slots   chan struct{}
}

func newNotificationPool(parties *conductor.Registry) *notificationPool {
	return &notificationPool{parties: parties, slots: make(chan struct{}, notificationConcurrency)}
}

func (p *notificationPool) dispatch(ctx context.Context, st *store.Store, dispatcher *push.Dispatcher, logger *slog.Logger) error {
	// Keep claims serial. Reserve a worker before leasing so a slow provider
	// cannot leave a checked destination sitting in a buffer behind it.
	for range 32 {
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case p.slots <- struct{}{}:
		default:
			return nil
		}
		d, ok, err := st.NextNotificationDelivery(ctx, time.Now())
		if err != nil || !ok {
			<-p.slots
			return err
		}
		p.workers.Go(func() {
			defer func() { <-p.slots }()
			// A party may end between attempts. Retire obsolete work without
			// sending the opaque wake-up or exposing a party reference.
			var sendErr error
			party := d.Kind == store.NotificationWatchPartyInvite || d.Kind == store.NotificationWatchPartyRequest
			if !party || (p.parties != nil && p.parties.PendingPartyNotification(d.Kind, d.Ref, d.Recipient)) {
				sendCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
				sendErr = dispatcher.SendTo(sendCtx, push.PushPlatform(d.Platform), d.Token, push.Payload{Type: string(d.Kind), EventID: d.ID})
				cancel()
			}
			if sendErr != nil && ctx.Err() == nil {
				// Provider errors can contain tokens or subscription URLs.
				logger.Warn("notification delivery failed", "event", d.ID)
			}
			if err := st.FinishNotificationDelivery(ctx, d, sendErr == nil, time.Now()); err != nil && ctx.Err() == nil {
				logger.Warn("notification delivery outcome unavailable", "event", d.ID)
			}
		})
	}
	return nil
}
