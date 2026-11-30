// Package liveguide is the durable guide refresh for live Libraries (ADR-0244
// D2/D3): one job per Library pulls the lineup and the rolling Schedule Slot
// window from the Library's live source provider and replaces the stored guide
// atomically. A failed refresh records a stable code on Library health and
// leaves the last good guide in place.
package liveguide

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/livesource"
	"github.com/beamfall/core/internal/redact"
	"github.com/beamfall/core/internal/store"
)

// JobKind is the per-Library guide refresh job.
const JobKind store.JobKind = "live-guide-refresh"

// DefaultInterval is the declared refresh schedule when none is configured.
const DefaultInterval = 6 * time.Hour

// providerTimeout bounds one refresh's provider calls, so a hung provider
// fails the refresh instead of holding the job lease.
const providerTimeout = 10 * time.Minute

// Failure codes recorded on Library health. They are stable and carry no
// provider text, so no origin address or credential reaches a client.
const (
	FailureProviderUnavailable = "provider-unavailable"
	FailureLineup              = "lineup-failed"
	FailureEmptyLineup         = "empty-lineup"
	FailureSchedule            = "schedule-failed"
	FailureLineupRefused       = "lineup-refused"
	FailureStore               = "store-failed"
)

// ErrNoProvider is what a Resolver returns when no active plugin provides the
// Library's guide.
var ErrNoProvider = errors.New("liveguide: no live source provider for the library")

// Provider is a live Library's guide source.
type Provider interface {
	Lineup(ctx context.Context) ([]livesource.Source, error)
	Schedule(ctx context.Context, window livesource.Window) ([]livesource.Slot, error)
}

// Resolver returns the guide Provider for a Library.
type Resolver func(ctx context.Context, libraryID store.LibraryID) (Provider, error)

// Store is the store surface the refresh writes.
type Store interface {
	ReplaceLiveLineup(ctx context.Context, libraryID store.LibraryID, sources []livesource.Source, slots []livesource.Slot, window livesource.Window) (store.LiveLineupResult, error)
	RecordLiveRefresh(ctx context.Context, libraryID store.LibraryID, at time.Time, failure string) error
}

type payload struct {
	Version   int    `json:"version"`
	LibraryID string `json:"library_id"`
}

// NewJob builds the guide refresh job for one Library. The dedupe key is the
// Library id, so a refresh requested while one is active joins it.
func NewJob(libraryID store.LibraryID, createdAt time.Time) (store.Job, error) {
	if libraryID == "" {
		return store.Job{}, errors.New("liveguide: library ID is required")
	}
	body, err := json.Marshal(payload{Version: 1, LibraryID: string(libraryID)})
	if err != nil {
		return store.Job{}, err
	}
	return store.Job{
		Kind:      JobKind,
		Class:     store.JobClassBackground,
		DedupeKey: string(libraryID),
		Payload:   body,
		CreatedAt: createdAt,
	}, nil
}

// Handler returns the refresh job handler. allowArtwork reports whether the
// remote artwork proxy would serve an address; a refused artwork reference is
// dropped before it is stored, so guide artwork reaches clients only through
// that proxy. A nil logger discards.
func Handler(st Store, resolve Resolver, allowArtwork func(string) bool, now func() time.Time, logger *slog.Logger) jobs.Handler {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return func(ctx context.Context, job store.Job) (jobs.Result, error) {
		var p payload
		if err := json.Unmarshal(job.Payload, &p); err != nil || p.LibraryID == "" {
			return jobs.Result{}, errors.New("liveguide: invalid job payload")
		}
		r := refresh{st: st, logger: logger, libraryID: store.LibraryID(p.LibraryID), at: now().UTC()}
		return jobs.Result{}, r.run(ctx, resolve, allowArtwork)
	}
}

type refresh struct {
	st        Store
	logger    *slog.Logger
	libraryID store.LibraryID
	at        time.Time
}

func (r refresh) run(ctx context.Context, resolve Resolver, allowArtwork func(string) bool) error {
	provider, err := resolve(ctx, r.libraryID)
	if err != nil {
		return r.fail(ctx, FailureProviderUnavailable, err)
	}
	callCtx, cancel := context.WithTimeout(ctx, providerTimeout)
	defer cancel()
	sources, err := provider.Lineup(callCtx)
	if err != nil {
		return r.fail(ctx, FailureLineup, err)
	}
	if len(sources) == 0 {
		// An empty answer would trash the whole lineup; treat it as a failure.
		return r.fail(ctx, FailureEmptyLineup, errors.New("provider returned an empty lineup"))
	}
	window := livesource.RollingWindow(r.at)
	slots, err := provider.Schedule(callCtx, window)
	if err != nil {
		return r.fail(ctx, FailureSchedule, err)
	}
	// Copy before clearing refused artwork: the provider owns its slices.
	sources, slots = slices.Clone(sources), slices.Clone(slots)
	dropped := dropRefusedArtwork(sources, slots, allowArtwork)
	result, err := r.st.ReplaceLiveLineup(ctx, r.libraryID, sources, slots, window)
	switch {
	case errors.Is(err, store.ErrTrashDisabledConfirmationRequired):
		// The guide is stored; only departures stay in place.
		r.logger.Info("live guide stored; departed sources kept because trash is disabled", "library", string(r.libraryID))
	case err != nil:
		var invalid store.ValidationError
		if errors.As(err, &invalid) {
			return r.fail(ctx, FailureLineupRefused, err)
		}
		return r.fail(ctx, FailureStore, err)
	}
	if err := r.st.RecordLiveRefresh(ctx, r.libraryID, r.at, ""); err != nil {
		return fmt.Errorf("liveguide: record refresh: %w", err)
	}
	r.logger.Info("live guide refreshed", "library", string(r.libraryID), "sources", result.Sources,
		"created", result.Created, "restored", result.Restored, "trashed", result.Trashed,
		"slots", result.Slots, "artworkDropped", dropped)
	return nil
}

// fail records code on Library health and returns it as the job error. The
// cause is logged redacted and never stored. A cancelled job (shutdown or a
// governor yield) records nothing: it is retried, not failed.
func (r refresh) fail(ctx context.Context, code string, cause error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	r.logger.Warn("live guide refresh failed", "library", string(r.libraryID), "failure", code, "err", redact.Secrets(cause.Error()))
	if err := r.st.RecordLiveRefresh(ctx, r.libraryID, r.at, code); err != nil {
		return fmt.Errorf("liveguide: %s; record refresh: %w", code, err)
	}
	return fmt.Errorf("liveguide: %s", code)
}

// dropRefusedArtwork clears every artwork reference allowArtwork refuses and
// reports how many it cleared. A nil allowArtwork refuses all of them.
func dropRefusedArtwork(sources []livesource.Source, slots []livesource.Slot, allowArtwork func(string) bool) int {
	allowed := func(ref string) bool { return allowArtwork != nil && allowArtwork(ref) }
	dropped := 0
	for i := range sources {
		if sources[i].ArtworkRef != "" && !allowed(sources[i].ArtworkRef) {
			sources[i].ArtworkRef = ""
			dropped++
		}
	}
	for i := range slots {
		if slots[i].ArtworkRef != "" && !allowed(slots[i].ArtworkRef) {
			slots[i].ArtworkRef = ""
			dropped++
		}
	}
	return dropped
}
