package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/jobs"
	scanpkg "github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/store"
)

// IdentifyJobKind is the durable per-Library identification job (CORE-1205).
// A scan records each item it would have identified and enqueues this job,
// so the scan never waits on a provider call. The job is network-bound, so it
// is not put behind the resource governor.
const IdentifyJobKind store.JobKind = "library-identify"

// IdentifyJobProgressMessage is the progress message while the job runs.
const IdentifyJobProgressMessage = "Identifying items"

// identifyJobBatchSize bounds the requests worked per claim, so the job
// checkpoints and yields to the scheduler every few seconds.
const identifyJobBatchSize = 16

// identifyJobWorkers bounds the provider lookups one job runs at once.
const identifyJobWorkers = 4

type identifyJobPayload struct {
	Version   int    `json:"version"`
	LibraryID string `json:"library_id"`
}

type identifyJobCheckpoint struct {
	Version            int                     `json:"version"`
	Total              int                     `json:"total"`
	Identified         int                     `json:"identified"`
	NotIdentified      int                     `json:"not_identified"`
	Failed             int                     `json:"failed"`
	MissingCredentials []string                `json:"missing_credentials,omitempty"`
	Unidentified       []scanpkg.IdentifyGroup `json:"unidentified,omitempty"`
}

func (c identifyJobCheckpoint) processed() int { return c.Identified + c.NotIdentified + c.Failed }

// identifyJobStore is the store surface the identify job reads and
// checkpoints.
type identifyJobStore interface {
	IdentifyRequests(ctx context.Context, libraryID store.LibraryID, limit int) ([]store.IdentifyRequest, error)
	CountIdentifyRequests(ctx context.Context, libraryID store.LibraryID) (int, error)
	DeleteIdentifyRequest(ctx context.Context, mediaID store.MediaID, seq int64) error
	UpdateJobCheckpoint(ctx context.Context, id store.JobID, leaseOwner string, checkpoint []byte, progress store.JobProgress, now time.Time) error
	RenewJobLease(ctx context.Context, id store.JobID, leaseOwner string, now time.Time) (time.Time, error)
}

// newIdentifyJob builds the identify job for one Library. The dedupe key is
// the Library id, so every scan of a Library while its job is queued, running
// or yielded shares that one job.
func newIdentifyJob(libraryID store.LibraryID, createdAt time.Time) (store.Job, error) {
	if libraryID == "" {
		return store.Job{}, errors.New("identify job: library ID is required")
	}
	payload, err := json.Marshal(identifyJobPayload{Version: 1, LibraryID: string(libraryID)})
	if err != nil {
		return store.Job{}, err
	}
	return store.Job{
		Kind:      IdentifyJobKind,
		Class:     store.JobClassBackground,
		DedupeKey: string(libraryID),
		Payload:   payload,
		CreatedAt: createdAt,
	}, nil
}

// enqueueIdentifyAfterScan enqueues the scanned Library's identify job when
// the scan left requests for it. Best-effort: a failure is logged, and the
// requests wait for the next scan.
func enqueueIdentifyAfterScan(ctx context.Context, st *store.Store, logger *slog.Logger, wake *jobWake, scanJob store.Job) {
	libraryID, err := scanpkg.JobLibraryID(scanJob)
	if err == nil {
		var pending int
		pending, err = st.CountIdentifyRequests(ctx, libraryID)
		if err == nil && pending > 0 {
			var job store.Job
			job, err = newIdentifyJob(libraryID, time.Now().UTC())
			if err == nil {
				_, err = enqueueAndWake(ctx, st, wake, job)
			}
		}
	}
	if err != nil {
		logger.Warn("identify job enqueue failed", "error", err)
	}
}

// identifyJobHandler returns the handler that works off a Library's
// identification requests oldest first, a batch per claim, with at most
// identifyJobWorkers lookups at once. Each finished request is deleted; an
// interrupted one stays for the resumed run, so identification picks up where
// it stopped after a restart. A run that finds no request left completes the
// job and calls finish once.
func identifyJobHandler(st identifyJobStore, identifier scanpkg.OutcomeIdentifier, finish func(context.Context, store.LibraryID)) jobs.Handler {
	return func(ctx context.Context, job store.Job) (jobs.Result, error) {
		var payload identifyJobPayload
		if err := json.Unmarshal(job.Payload, &payload); err != nil {
			return jobs.Result{}, err
		}
		libraryID := store.LibraryID(payload.LibraryID)
		var checkpoint identifyJobCheckpoint
		if len(job.Checkpoint) > 0 {
			if err := json.Unmarshal(job.Checkpoint, &checkpoint); err != nil {
				return jobs.Result{}, err
			}
		}
		if checkpoint.Version == 0 {
			total, err := st.CountIdentifyRequests(ctx, libraryID)
			if err != nil {
				return jobs.Result{}, err
			}
			checkpoint.Total = total
		}
		requests, err := st.IdentifyRequests(ctx, libraryID, identifyJobBatchSize)
		if err != nil {
			return jobs.Result{}, err
		}
		if len(requests) > 0 {
			if _, err := st.RenewJobLease(ctx, job.ID, job.LeaseOwner, time.Now().UTC()); err != nil {
				return jobs.Result{}, err
			}
		}
		outcomes := identifyRequests(store.WithArtworkOwner(ctx, libraryID), st, identifier, requests)
		for _, outcome := range outcomes {
			if outcome.deleteErr != nil {
				return jobs.Result{}, outcome.deleteErr
			}
			checkpoint.note(outcome)
		}
		checkpoint.Version = 1
		checkpoint.Total = max(checkpoint.Total, checkpoint.processed())
		data, err := json.Marshal(checkpoint)
		if err != nil {
			return jobs.Result{}, err
		}
		yielded := len(requests) > 0 || ctx.Err() != nil
		progress := store.JobProgress{
			Current: int64(checkpoint.processed()),
			Total:   int64(checkpoint.Total),
			Unit:    "items",
			Message: IdentifyJobProgressMessage,
		}
		if !yielded {
			progress.Message = identifyCompleteMessage(checkpoint, identifier)
		}
		// The checkpoint write must land even when shutdown cancelled ctx; a
		// cancel still refuses it through the lost lease.
		if err := st.UpdateJobCheckpoint(context.WithoutCancel(ctx), job.ID, job.LeaseOwner, data, progress, time.Now().UTC()); err != nil {
			return jobs.Result{}, err
		}
		if yielded {
			return jobs.Result{Checkpoint: data}, jobs.ErrYielded
		}
		logIdentifyJobOutcomes(ctx, libraryID, checkpoint, identifier)
		if finish != nil {
			finish(ctx, libraryID)
		}
		return jobs.Result{}, nil
	}
}

// identifyOutcome is what one request's identification did.
type identifyOutcome struct {
	pluginID    string
	parsed      scanpkg.ParsedMedia
	outcome     scanpkg.IdentifyOutcome
	err         error
	interrupted bool
	deleteErr   error
}

// identifyRequests identifies requests with bounded workers and deletes each
// one that finished, interrupted ones excepted.
func identifyRequests(ctx context.Context, st identifyJobStore, identifier scanpkg.OutcomeIdentifier, requests []store.IdentifyRequest) []identifyOutcome {
	outcomes := make([]identifyOutcome, len(requests))
	slots := make(chan struct{}, identifyJobWorkers)
	var wg sync.WaitGroup
	for i, req := range requests {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			outcomes[i] = identifyRequest(ctx, st, identifier, req)
		}()
	}
	wg.Wait()
	return outcomes
}

func identifyRequest(ctx context.Context, st identifyJobStore, identifier scanpkg.OutcomeIdentifier, req store.IdentifyRequest) identifyOutcome {
	result := identifyOutcome{pluginID: req.PluginID}
	if ctx.Err() != nil {
		return identifyOutcome{interrupted: true}
	}
	if result.err = json.Unmarshal(req.Parsed, &result.parsed); result.err == nil {
		result.outcome, result.err = identifier.AutoIdentifyOutcome(ctx, req.MediaID, req.PluginID, req.Fingerprint, result.parsed)
		if result.err != nil && ctx.Err() != nil {
			return identifyOutcome{interrupted: true}
		}
	}
	result.deleteErr = st.DeleteIdentifyRequest(context.WithoutCancel(ctx), req.MediaID, req.Seq)
	if result.err != nil {
		var missing scanpkg.MissingCredentialError
		if !errors.As(result.err, &missing) || missing.MissingCredential() == "" {
			slog.Warn("identify job: auto-identify failed", "media", string(req.MediaID), "error", result.err.Error())
		}
	}
	return result
}

// note counts one finished request.
func (c *identifyJobCheckpoint) note(outcome identifyOutcome) {
	if outcome.interrupted {
		return
	}
	var missing scanpkg.MissingCredentialError
	switch {
	case outcome.err != nil && errors.As(outcome.err, &missing) && missing.MissingCredential() != "":
		c.NotIdentified++
		if ref := missing.MissingCredential(); !slices.Contains(c.MissingCredentials, ref) {
			c.MissingCredentials = append(c.MissingCredentials, ref)
			slices.Sort(c.MissingCredentials)
		}
	case outcome.err != nil:
		c.Failed++
	case outcome.outcome.Reason == "":
		c.Identified++
	default:
		c.NotIdentified++
		c.noteGroup(scanpkg.IdentifyGroup{
			Plugin:  outcome.pluginID,
			Scraper: outcome.outcome.ScraperID,
			Class:   outcome.parsed.Class,
			Reason:  outcome.outcome.Reason,
		})
	}
}

func (c *identifyJobCheckpoint) noteGroup(group scanpkg.IdentifyGroup) {
	for i := range c.Unidentified {
		existing := &c.Unidentified[i]
		if existing.Plugin == group.Plugin && existing.Scraper == group.Scraper && existing.Class == group.Class && existing.Reason == group.Reason {
			existing.Count++
			return
		}
	}
	group.Count = 1
	c.Unidentified = append(c.Unidentified, group)
}

// identifyNeedsAttention reports whether reason means the items can never
// match until the owner changes the setup.
func identifyNeedsAttention(reason string) bool {
	return reason == scanpkg.IdentifySkippedNoScraper || reason == scanpkg.IdentifySkippedNoBundle
}

// identifyCompleteMessage is the completed job's message: it names the
// provider credentials to add and the items that can never match as set up,
// instead of a bare "complete". It never shows an internal credential ref.
func identifyCompleteMessage(checkpoint identifyJobCheckpoint, identifier scanpkg.OutcomeIdentifier) string {
	var b strings.Builder
	b.WriteString("Identification complete")
	if len(checkpoint.MissingCredentials) > 0 {
		labels := []string{}
		for _, ref := range checkpoint.MissingCredentials {
			if label := identifyCredentialLabel(identifier, ref); !slices.Contains(labels, label) {
				labels = append(labels, label)
			}
		}
		b.WriteString("; items not identified: provider credential not configured (")
		b.WriteString(strings.Join(labels, ", "))
		b.WriteString("); add it in the console under Plugins, then rescan")
	}
	for _, group := range checkpoint.Unidentified {
		if !identifyNeedsAttention(group.Reason) {
			continue
		}
		class := group.Class
		if class == "" {
			class = "unclassified"
		}
		if group.Reason == scanpkg.IdentifySkippedNoBundle {
			fmt.Fprintf(&b, "; %d %s items not identified: the plugin is not loaded", group.Count, class)
			continue
		}
		fmt.Fprintf(&b, "; %d %s items not identified: the plugin has no scraper for them", group.Count, class)
	}
	return b.String()
}

func identifyCredentialLabel(identifier scanpkg.OutcomeIdentifier, ref string) string {
	if labeler, ok := identifier.(scanpkg.CredentialLabeler); ok {
		if label := labeler.CredentialLabel(ref); label != "" {
			return label
		}
	}
	return "a plugin's provider credential"
}

// logIdentifyJobOutcomes logs the finished job once: a warning for items that
// can never match as set up or wait on a credential, information otherwise.
func logIdentifyJobOutcomes(ctx context.Context, libraryID store.LibraryID, checkpoint identifyJobCheckpoint, identifier scanpkg.OutcomeIdentifier) {
	for _, ref := range checkpoint.MissingCredentials {
		slog.WarnContext(ctx, "identify job: provider credential not configured; items stay unidentified until it is added",
			"library", string(libraryID), "provider", identifyCredentialLabel(identifier, ref))
	}
	for _, group := range checkpoint.Unidentified {
		level := slog.LevelInfo
		if identifyNeedsAttention(group.Reason) {
			level = slog.LevelWarn
		}
		slog.Log(ctx, level, "identify job: items not identified", "library", string(libraryID),
			"scraper", group.Scraper, "class", group.Class, "reason", group.Reason, "count", group.Count)
	}
	slog.InfoContext(ctx, "identify job complete", "library", string(libraryID),
		"identified", checkpoint.Identified, "not_identified", checkpoint.NotIdentified, "failed", checkpoint.Failed)
}

// deferredScanIdentifier is the scan's Identifier in the running server
// (CORE-1205): instead of calling providers inside the scan it records each
// item as an identification request for the Library's identify job, which
// runs scanIdentifier later. Every other scan capability is scanIdentifier's.
// An Encrypted Library's requests are not kept in the shared catalog, so its
// items are identified inline as before.
type deferredScanIdentifier struct {
	*scanIdentifier
	requests interface {
		QueueIdentifyRequest(ctx context.Context, req store.IdentifyRequest, now time.Time) error
	}
}

func (d *deferredScanIdentifier) AutoIdentify(ctx context.Context, mediaID store.MediaID, pluginID, fingerprint string, parsed scanpkg.ParsedMedia) error {
	_, err := d.AutoIdentifyOutcome(ctx, mediaID, pluginID, fingerprint, parsed)
	return err
}

func (d *deferredScanIdentifier) AutoIdentifyOutcome(ctx context.Context, mediaID store.MediaID, pluginID, fingerprint string, parsed scanpkg.ParsedMedia) (scanpkg.IdentifyOutcome, error) {
	if d.service == nil {
		return scanpkg.IdentifyOutcome{}, nil
	}
	data, err := json.Marshal(parsed)
	if err != nil {
		return scanpkg.IdentifyOutcome{}, err
	}
	err = d.requests.QueueIdentifyRequest(ctx, store.IdentifyRequest{
		MediaID:     mediaID,
		PluginID:    pluginID,
		Fingerprint: fingerprint,
		Parsed:      data,
	}, time.Now())
	if errors.Is(err, store.ErrIdentifyRequestEncrypted) {
		return d.scanIdentifier.AutoIdentifyOutcome(ctx, mediaID, pluginID, fingerprint, parsed)
	}
	return scanpkg.IdentifyOutcome{}, err
}
