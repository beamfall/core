package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/beamfall/core/internal/governor"
	"github.com/beamfall/core/internal/store"
)

// governorStateSaveInterval is how often the governor's per-kind slot state is
// saved while it changes (CORE-4184). A crash loses at most this much of the
// yield counts and waiting order; shutdown saves the rest.
const governorStateSaveInterval = 15 * time.Second

// governorStateStore saves the governor's per-kind state to the catalog.
type governorStateStore struct {
	store *store.Store
}

func (s governorStateStore) SaveGovernorKindStates(ctx context.Context, states []governor.KindState) error {
	rows := make([]store.GovernorKindState, 0, len(states))
	for _, st := range states {
		rows = append(rows, store.GovernorKindState{Kind: st.Kind, Holding: st.Holding, WaitingSince: st.WaitingSince, Yields: st.Yields})
	}
	return s.store.ReplaceGovernorKindStates(ctx, rows, time.Now().UTC())
}

// restoreGovernorState seeds the governor with the per-kind state the last
// process saved and reaps the slots it held. A read failure leaves the
// governor fresh: fair admission works without the history.
func restoreGovernorState(ctx context.Context, g *governor.Governor, st *store.Store, logger *slog.Logger) {
	rows, err := st.GovernorKindStates(ctx)
	if err != nil {
		logger.Warn("governor: saved job kind state unreadable; starting fresh", "error", err.Error())
		return
	}
	states := make([]governor.KindState, 0, len(rows))
	for _, row := range rows {
		states = append(states, governor.KindState{Kind: row.Kind, Holding: row.Holding, WaitingSince: row.WaitingSince, Yields: row.Yields})
	}
	if reaped := g.Restore(states); reaped > 0 {
		logger.Info("governor: reaped background slots held by the previous run", "slots", reaped)
	}
}

// runGovernorStateSaver saves the governor's per-kind state on a timer until
// ctx ends. saveGovernorState does the final save at shutdown.
func (a *App) runGovernorStateSaver(ctx context.Context) {
	ticker := time.NewTicker(governorStateSaveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := a.governor.SaveState(ctx, governorStateStore{store: a.store}); err != nil && ctx.Err() == nil {
				a.logger.Warn("governor: saving job kind state failed", "error", err.Error())
			}
		}
	}
}

// saveGovernorState writes the governor's per-kind state once, for shutdown.
func (a *App) saveGovernorState() error {
	if a.governor == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return a.governor.SaveState(ctx, governorStateStore{store: a.store})
}
