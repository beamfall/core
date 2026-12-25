// Package ingest polls Library-level feed Subscriptions and downloads new
// enclosures into the Library's folder. It is deliberately
// thin: a durable job fetches each Subscription's feed (conditional GET
// through the hardened scrape engine — ADR-0012 §9), detects new entries by
// GUID, streams enclosures to disk, then enqueues the standard Library scan
// — downloaded files enter through the one import pipeline, no
// parallel ingest machinery.
//
// Subscription feed URLs can embed private-feed credentials (invariant 5):
// nothing in this package logs a feed or enclosure URL, and errors from the
// scrape engine are already URL-sanitized.
//
// Downloads are crash-durable. Each enclosure lands through a staged
// protocol — write to a GUID-keyed partial, file sync, atomic rename to a
// staged name, directory sync — before the seen-entry receipt commits, and
// publication binds the receipt's exact source GUID bytes (never normalized)
// to the visible destination. Every crash point is resumed or
// compensated idempotently on the next poll: incomplete partials are
// deleted and re-downloaded, acknowledged staged payloads are published,
// unacknowledged staged payloads are reused when the feed still lists their
// entry and swept after the next fully clean poll.
package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

// PollJobKind is the durable job that polls every Subscription.
const PollJobKind store.JobKind = "subscription-poll"

// DefaultPollInterval is how long a healthy Subscription waits between polls
// (ADR-0030 §7: hourly default), clamped to [MinPollInterval,
// MaxPollInterval]. The poll job itself runs every MinPollInterval and polls
// only the Subscriptions that are due (ADR-0238 §2.2).
const DefaultPollInterval = time.Hour

// PollDownloadBudget caps the enclosure bytes one Subscription poll
// downloads (ADR-0238 §2.1): four enclosures at the per-enclosure limit.
// Entries past it wait for the next poll.
const PollDownloadBudget = 4 * scrape.EnclosureDownloadLimit

// Poller fetches Subscription feeds and downloads new enclosures.
type Poller struct {
	store                  *store.Store
	engine                 *scrape.Engine
	logger                 *slog.Logger
	testLoadEntryPollDates func(context.Context, store.SubscriptionID) ([]store.SubscriptionEntry, error)
	// fault, when non-nil, is a test-only crash seam: returning an error
	// from a named protocol boundary abandons the entry mid-protocol with no
	// cleanup — the same on-disk and receipt state a process kill at that
	// boundary leaves behind.
	fault func(point string) error
	link  func(oldpath, newpath string) error
	// now and jitter are the poll clock and backoff jitter source. Tests replace them.
	now    func() time.Time
	jitter func() float64
	// inflight holds the Subscriptions being polled, each mapped to whether
	// another poll was requested while it ran; background tracks
	// PollSubscriptionNow goroutines.
	inflightMu sync.Mutex
	inflight   map[store.SubscriptionID]bool
	background sync.WaitGroup
	// certification resolves a follower's ceilings when new entries are
	// routed to its Play Queue; nil disables routing.
	certification func([]store.ProfileCertificationCeiling) []store.CertificationConstraint
	// containers publishes the feed's container container and artwork after each
	// catalogue upsert; nil disables it.
	containers       ContainerPublisher
	notifyNewEntries func(context.Context, []store.Notification)
	// documents fetches the remote documents feed items link (chapters,
	// transcripts) after each catalogue upsert; nil disables it.
	documents DocumentPublisher
	// enclosureCipher encrypts an Encrypted Library's downloads; nil makes
	// those downloads fail closed (CORE-3811).
	enclosureCipher store.SubscriptionEnclosureCipher
	// pollBudget is PollDownloadBudget; tests lower it.
	pollBudget int64
}

// ContainerPublisher turns a polled feed into its container Entity and
// artwork (CORE-3524). It is best-effort: an error (including an incomplete
// artwork pass) is logged and the poller drops the feed validators so the next
// poll refetches the full feed and retries. ContainerMissing reports whether
// the Subscription's plugin declares a container kind whose container Entity
// does not exist yet, so a 304 drops feed validators and the next poll
// refetches and publishes it (CORE-3555).
type ContainerPublisher interface {
	PublishContainer(ctx context.Context, subscription store.Subscription, document scrape.FeedDocument, entries []scrape.FeedEntry) error
	ContainerMissing(ctx context.Context, subscription store.Subscription) (bool, error)
}

// SetContainerPublisher wires the container publisher. Call before polling starts.
func (p *Poller) SetContainerPublisher(containers ContainerPublisher) { p.containers = containers }

// DocumentPublisher stores the remote documents a polled feed's items link
// for their Media (CORE-2965). data is the fetched feed body. Like
// ContainerPublisher it is best-effort: an error is logged and the poller
// drops the feed validators so the next poll refetches and retries.
type DocumentPublisher interface {
	PublishDocuments(ctx context.Context, subscription store.Subscription, data []byte, document scrape.FeedDocument) error
}

// documentAvailability is an optional DocumentPublisher capability: false means
// the publisher cannot repair this Subscription now (its Library's plugin is
// unavailable), so a pending body must not force a full feed download.
type documentAvailability interface {
	DocumentsAvailable(ctx context.Context, subscription store.Subscription) bool
}

// SetDocumentPublisher wires the document publisher. Call before polling starts.
func (p *Poller) SetDocumentPublisher(documents DocumentPublisher) { p.documents = documents }

// SetEnclosureCipher wires the cipher that keeps an Encrypted Library's feed
// downloads encrypted at rest. Call before polling starts.
func (p *Poller) SetEnclosureCipher(cipher store.SubscriptionEnclosureCipher) {
	p.enclosureCipher = cipher
}

// SetNewEntryNotifier wires best-effort delivery of committed inbox events.
// Call before polling starts.
func (p *Poller) SetNewEntryNotifier(notify func(context.Context, []store.Notification)) {
	p.notifyNewEntries = notify
}

// SetCertificationResolver wires the resolver used when new entries are
// routed to followers' Play Queues (CORE-2958). Call before polling starts.
func (p *Poller) SetCertificationResolver(resolve func([]store.ProfileCertificationCeiling) []store.CertificationConstraint) {
	p.certification = resolve
}

// NewPoller creates a Poller over the shared hardened scrape engine.
func NewPoller(st *store.Store, engine *scrape.Engine) *Poller {
	return &Poller{
		store: st, engine: engine, logger: slog.Default(),
		link:       os.Link,
		now:        func() time.Time { return time.Now().UTC() },
		pollBudget: PollDownloadBudget,
		jitter:     rand.Float64, //nolint:gosec // G404: backoff jitter spreads retries; it is not a secret.
	}
}

// SetLogger overrides the default logger; nil restores slog.Default().
func (p *Poller) SetLogger(logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	p.logger = logger
}

type pollPayload struct {
	Version int `json:"version"`
}

type pollCheckpoint struct {
	Version int    `json:"version"`
	LastID  string `json:"last_id,omitempty"`
	// PrivatePolled counts the Encrypted Library Subscriptions after LastID
	// this walk already polled. Their IDs never enter the shared job
	// checkpoint (CORE-3811), so the walk resumes past them by count.
	PrivatePolled int `json:"private_polled,omitempty"`
	Downloaded    int `json:"downloaded"`
	Failed        int `json:"failed"`
}

// NewPollJob builds the deduped background job that polls every Subscription.
func NewPollJob(createdAt time.Time) (store.Job, error) {
	payload, err := json.Marshal(pollPayload{Version: 1})
	if err != nil {
		return store.Job{}, err
	}
	return store.Job{
		Kind:      PollJobKind,
		Class:     store.JobClassBackground,
		DedupeKey: string(PollJobKind),
		Payload:   payload,
		CreatedAt: createdAt,
	}, nil
}

// Handler returns the poll job handler: one due Subscription per claim
// (including a retired feed after manual refresh), walked in ID
// order and checkpointed by Subscription ID so a preempted poll resumes where
// it stopped. Per-Subscription failures are counted, never fatal — one dead
// feed must not starve the rest.
func Handler(p *Poller) jobs.Handler {
	return func(ctx context.Context, job store.Job) (jobs.Result, error) {
		var checkpoint pollCheckpoint
		if len(job.Checkpoint) > 0 {
			if err := json.Unmarshal(job.Checkpoint, &checkpoint); err != nil {
				return jobs.Result{}, err
			}
		}
		subscriptions, err := p.store.AllSubscriptions(ctx)
		if err != nil {
			return jobs.Result{}, err
		}
		remaining := false
		privateSeen := 0
		for _, subscription := range subscriptions {
			if checkpoint.LastID != "" && string(subscription.ID) <= checkpoint.LastID {
				continue
			}
			if subscription.Encrypted {
				privateSeen++
				if privateSeen <= checkpoint.PrivatePolled {
					continue
				}
			}
			if ctx.Err() != nil {
				break
			}
			if !subscription.Health.Due(p.now()) {
				continue
			}
			downloaded, err := p.pollGuarded(ctx, subscription.ID)
			checkpoint.Downloaded += downloaded
			if err != nil {
				checkpoint.Failed++
				if subscription.Encrypted {
					p.logger.WarnContext(ctx, "subscription poll failed", "library_encrypted", true)
				} else {
					p.logger.WarnContext(ctx, "subscription poll failed", "subscription", string(subscription.ID))
				}
			}
			if subscription.Encrypted {
				checkpoint.PrivatePolled = privateSeen
			} else {
				checkpoint.LastID = string(subscription.ID)
				checkpoint.PrivatePolled = 0
			}
			remaining = true
			break // one Subscription per claim keeps runs short and preemptible
		}
		checkpoint.Version = 1
		data, err := json.Marshal(checkpoint)
		if err != nil {
			return jobs.Result{}, err
		}
		progress := store.JobProgress{
			Current: int64(checkpoint.Downloaded),
			Unit:    "downloads",
			Message: "Polling subscriptions",
		}
		if err := p.store.UpdateJobCheckpoint(ctx, job.ID, job.LeaseOwner, data, progress, time.Now().UTC()); err != nil {
			return jobs.Result{}, err
		}
		if remaining || ctx.Err() != nil {
			return jobs.Result{Checkpoint: data}, jobs.ErrYielded
		}
		return jobs.Result{}, nil
	}
}

// pollSubscription fetches one feed, records every entry in the file-less
// catalogue, downloads the entries the Subscription's policy selects into
// its root, and enqueues the standard Library scan when anything new
// arrived. It persists feed health (success, or a classified failure with
// backoff) and feed-move observations. Returns how many enclosures were
// published, resumed crash residue included.
func (p *Poller) pollSubscription(ctx context.Context, subscription store.Subscription) (int, error) {
	// An Encrypted Library's feed entries cannot be recorded without reaching
	// the shared catalog (CORE-0706): refuse before any fetch or download.
	if err := p.store.SubscriptionPrivacyCheck(ctx, subscription.ID); err != nil {
		return 0, err
	}
	// Only a plaintext Library stages downloads in its root. Staging this
	// Subscription left there before its Library turned Encrypted is
	// plaintext, so it goes before anything else (CORE-3811).
	if subscription.Encrypted {
		if err := store.DiscardSubscriptionStaging(subscription.Root, subscription.ID); err != nil {
			return 0, err
		}
	}
	now := p.now()
	root, err := filepath.Abs(subscription.Root)
	if err != nil {
		return 0, err
	}
	subscription.Root = root
	// Resolve the private-feed Authorization header from the secure store via
	// the stored ref (invariant #5): the literal credential never lives in the
	// catalog DB. An anonymous feed has an empty ref and resolves to "".
	authHeader, err := p.engine.Credential(subscription.AuthRef)
	if err != nil {
		return 0, p.recordFeedFailure(ctx, subscription, store.FeedErrorAuth, err, now)
	}
	seen, err := p.store.SubscriptionSeenGUIDs(ctx, subscription.ID)
	if err != nil {
		return 0, err
	}
	// Resume before the conditional fetch: a payload staged and acknowledged
	// by a crashed run must reach its destination even when the feed now
	// answers 304 and the entry loop never runs.
	// An Encrypted Library's downloads never stage plaintext, so only a
	// plaintext Library has staged payloads to resume.
	published := 0
	if !subscription.Encrypted {
		published, err = p.resumeStagedPayloads(ctx, subscription, seen, now)
		if err != nil {
			return 0, err
		}
	}
	// Container entities and item documents are shared-plane features; an
	// Encrypted Library's feed publishes neither.
	containers, documents := p.containers, p.documents
	if subscription.Encrypted {
		containers, documents = nil, nil
	}
	prevState, hasPrevState, err := p.store.SubscriptionPollState(ctx, subscription.ID)
	if err != nil {
		return published, err
	}
	stateBound := pollStateMatchesSubscription(prevState, hasPrevState, subscription)
	requestETag, requestLastModified := subscription.ETag, subscription.LastModified
	// Existing validators may predate document ingest. Only a full pass
	// makes them safe to use when the publisher is enabled.
	if !stateBound || (documents != nil && !prevState.DocumentsPublished) {
		requestETag, requestLastModified = "", ""
	}
	if documents != nil && (requestETag != "" || requestLastModified != "") {
		// Older passes could report success while leaving off-feed bodies unpublished.
		pending := false
		if gate, ok := documents.(documentAvailability); !ok || gate.DocumentsAvailable(ctx, subscription) {
			var err error
			pending, err = p.store.HasUnpublishedSubscriptionDocuments(ctx, subscription.ID)
			if err != nil {
				return published, err
			}
		}
		if pending {
			requestETag, requestLastModified = "", ""
		}
	}
	result, err := p.engine.FetchFeed(ctx, subscription.FeedURL, requestETag, requestLastModified, authHeader)
	if err != nil {
		if ctx.Err() != nil {
			return published, err
		}
		return published, p.recordFeedFailure(ctx, subscription, ClassifyFeedError(err), err, now)
	}
	var document scrape.FeedDocument
	if !result.NotModified {
		document, err = scrape.ParseFeed(result.Data)
		if err != nil {
			return published, p.recordFeedFailure(ctx, subscription, store.FeedErrorParse, err, now)
		}
	}
	candidate, moved, err := p.observeMove(ctx, subscription, result, document, now)
	if err != nil {
		return published, err
	}
	etag, lastModified := result.ETag, result.LastModified
	// Another observation needs the full feed. A validator from a temporary
	// destination also cannot validate the canonical URL on the next poll.
	if candidate || result.RedirectedTemporarily {
		etag, lastModified = "", ""
	}
	nextFor := func(preEntries []store.SubscriptionEntry) (time.Time, *store.SubscriptionPollState, error) {
		if moved {
			return now, nil, nil
		}
		interval, nextState, err := p.planPollSchedule(ctx, subscription, prevState, stateBound, preEntries, result, document, now)
		if err != nil {
			return time.Time{}, nil, err
		}
		return now.Add(interval), nextState, nil
	}
	if result.NotModified {
		next, nextState, err := nextFor(nil)
		if err != nil {
			return published, err
		}
		if containers != nil {
			// Best-effort like PublishContainer: an error is logged and also
			// drops the validators so the next poll refetches the feed. An
			// Encrypted Library's feed has no shared container to check.
			missing, err := containers.ContainerMissing(ctx, subscription)
			if err != nil {
				p.logger.Warn("container existence check failed", "subscription", subscription.ID, "error", err)
			}
			if missing || err != nil {
				etag, lastModified = "", ""
			}
		}
		return published, p.store.RecordSubscriptionPollSuccessWithState(ctx, subscription, etag, lastModified, nextState, now, next)
	}
	var preEntries []store.SubscriptionEntry
	if !moved {
		preEntries, err = p.loadEntryPollDates(ctx, subscription.ID)
		if err != nil {
			return published, err
		}
	}
	// Older pollers used the enclosure URL for entries without a GUID. Alias
	// those receipts to the derived GUID before the catalogue binds entries,
	// so a legacy download keeps its Media instead of gaining a file-less
	// second one (CORE-3038). The original receipt stays for rollback.
	for _, entry := range document.Entries {
		if entry.DerivedGUID && entry.EnclosureURL != "" && !seen[entry.GUID] && seen[entry.EnclosureURL] {
			if err := p.store.AliasSubscriptionEntryGUID(ctx, subscription.ID, entry.EnclosureURL, entry.GUID); err != nil {
				return published, err
			}
			seen[entry.GUID] = true
		}
	}
	selected, offFeed, catalogued, err := p.catalogue(ctx, subscription, document, now)
	if err != nil {
		return published, err
	}
	next, nextState, err := nextFor(preEntries)
	if err != nil {
		return published, err
	}
	if catalogued && containers != nil {
		if err := containers.PublishContainer(ctx, subscription, document, catalogueEntries(document)); err != nil {
			p.logger.Warn("container publication incomplete", "subscription", subscription.ID, "error", err)
			// An unconditional refetch next poll: a 304 would skip the
			// retry and leave the container or its artwork missing.
			etag, lastModified = "", ""
		}
	}
	if documents != nil {
		var publishErr error
		if catalogued {
			publishErr = documents.PublishDocuments(ctx, subscription, result.Data, document)
		}
		if publishErr != nil {
			p.logger.Warn("item documents incomplete", "subscription", subscription.ID, "error", publishErr)
			etag, lastModified = "", ""
		} else if nextState != nil {
			// Without a catalogue there are no Media to publish documents for.
			nextState.DocumentsPublished = true
		}
	}
	// A Subscription imported without a title takes the feed's own title;
	// a stored title is never overwritten.
	if subscription.Title == "" && document.Title != "" {
		if _, err := p.store.FillSubscriptionTitle(ctx, subscription.ID, document.Title); err != nil {
			return published, err
		}
	}
	downloaded := 0
	var firstErr error
	var spent int64
	overBudget := false
	// Catalogue-only entries follow the feed's own, so their receipt
	// positions sort after every entry the feed still lists.
	for position, entry := range slices.Concat(document.Entries, offFeed) {
		if ctx.Err() != nil {
			return published + downloaded, ctx.Err()
		}
		if entry.EnclosureURL == "" || seen[entry.GUID] {
			continue
		}
		if !selected[entry.GUID] {
			continue
		}
		// The poll stops at its byte budget; an entry whose declared length
		// would cross it waits too, unless nothing has downloaded yet.
		// Declared lengths are untrusted, so the budget counts fetched bytes.
		if spent >= p.pollBudget || (spent > 0 && entry.EnclosureLength > p.pollBudget-spent) {
			overBudget = true
			break
		}
		var fetched int64
		var entryErr error
		if subscription.Encrypted {
			fetched, entryErr = p.ingestEncryptedEntry(ctx, subscription, entry, authHeader, now, position)
		} else {
			fetched, entryErr = p.ingestEntry(ctx, subscription, entry, authHeader, catalogued, now, position)
		}
		spent += fetched
		if entryErr == nil {
			downloaded++
		}
		if entryErr != nil {
			if firstErr == nil {
				firstErr = entryErr
			}
			continue
		}
		// Mirror the persisted receipt in the in-memory set so entries
		// sharing an exact GUID do not re-download in this poll.
		seen[entry.GUID] = true
	}
	// A partial poll keeps the healthy feed due and clears the validators,
	// so a 304 cannot suppress retrying the entries that failed this time.
	if firstErr != nil {
		return published + downloaded, errors.Join(firstErr, p.store.RecordSubscriptionPollSuccessWithState(ctx, subscription, "", "", nextState, now, now))
	}
	// Entries past the budget download next poll, which must refetch the
	// feed: a 304 would skip the entry loop (CORE-3043).
	if overBudget {
		etag, lastModified = "", ""
	}
	// Only a fully clean poll sweeps: any owned staging artifact still
	// present after recovery and this poll is no longer needed.
	if !subscription.Encrypted {
		if err := sweepStaleArtifacts(subscription.Root, subscription.ID); err != nil {
			return published + downloaded, err
		}
	}
	return published + downloaded, p.store.RecordSubscriptionPollSuccessWithState(ctx, subscription, etag, lastModified, nextState, now, next)
}

// ingestEntry lands one feed entry crash-durably. The payload stages first
// (write → file sync → atomic rename → directory sync), then the receipt
// acknowledges the staged payload by exact source GUID. The destination is
// recorded once the payload is published. Every boundary in between either
// resumes from the staged payload or retries the download on the next poll.
func (p *Poller) ingestEntry(ctx context.Context, subscription store.Subscription, entry scrape.FeedEntry, authHeader string, catalogued bool, now time.Time, position int) (int64, error) {
	var fetched int64
	if err := os.MkdirAll(subscription.Root, 0o755); err != nil {
		return fetched, err
	}
	key := stageKey(subscription.ID, entry.GUID)
	staged, err := findStagedPayload(subscription.Root, key)
	if err != nil {
		return fetched, err
	}
	if catalogued {
		if err := p.store.SetSubscriptionEntryDownload(ctx, subscription.ID, entry.GUID, store.EntryDownloadQueued, ""); err != nil {
			return fetched, discardOrphanedStage(subscription.Root, key, err)
		}
	}
	if staged == "" {
		// The feed credential is scoped to the feed origin: the enclosure URL
		// comes from the feed document, so another host or port gets an
		// anonymous request. Redirects off the enclosure's own origin are
		// refused by the scrape client.
		enclosureAuth := ""
		if scrape.SameOrigin(subscription.FeedURL, entry.EnclosureURL) {
			enclosureAuth = authHeader
		}
		target := availablePath(subscription.Root, entryFilename(entry))
		staged, fetched, err = p.downloadToStage(ctx, subscription.Root, key, filepath.Base(target), entry, enclosureAuth)
		if err != nil {
			if catalogued {
				// Best effort: the poll already reports err, and a failed
				// entry stays a download candidate.
				_ = p.store.SetSubscriptionEntryDownload(ctx, subscription.ID, entry.GUID, store.EntryDownloadFailed, "")
			}
			return fetched, discardOrphanedStage(subscription.Root, key, err)
		}
	}
	// Acknowledge the durable stage without exposing a path to scan or retention.
	if err := p.store.MarkSubscriptionFeedEntrySeen(ctx, subscription.ID, entry.GUID, "", now, position); err != nil {
		return fetched, discardOrphanedStage(subscription.Root, key, err)
	}
	if err := p.faultAt("receipt-recorded"); err != nil {
		return fetched, err
	}
	return fetched, p.publishStagedPayload(ctx, subscription, entry.GUID, staged, now)
}

// downloadToStage streams the enclosure into a GUID-keyed partial file and
// promotes it to a staged payload: write → file sync → atomic rename →
// directory sync. Only the staged form is ever treated as complete; a
// leftover partial from a crashed or failed attempt is deleted here and
// re-downloaded.
func (p *Poller) downloadToStage(ctx context.Context, root, key, base string, entry scrape.FeedEntry, authHeader string) (string, int64, error) {
	var written int64
	if err := removeStageArtifacts(root, key, partialSuffix); err != nil {
		return "", written, err
	}
	partial := filepath.Join(root, stageArtifactName(key, base, partialSuffix))
	// The partial path is confined by construction: root is the
	// Subscription's configured folder, the key contains only hex and a dot,
	// and the base comes from sanitizeFilename/enclosureExtension's
	// conservative charset with no path separators.
	file, err := os.OpenFile(partial, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644) // #nosec G304 G302 -- path components are a hex-and-dot key + sanitized base joined under the Subscription root; 0644 because the payload becomes an ordinary Library media file other processes read
	if err != nil {
		return "", written, err
	}
	// The abort paths below discard the close error deliberately: the
	// partial is abandoned before the durable point, and the next attempt
	// deletes and re-downloads it, so durability never depends on this close.
	writer, err := newStageWriter(file, partial)
	if err != nil {
		_ = file.Close() // #nosec G104 -- abandoning a pre-durable partial; next attempt deletes it
		return "", written, err
	}
	written, err = p.engine.DownloadResourceAuth(ctx, entry.EnclosureURL, writer, scrape.EnclosureDownloadLimit, authHeader)
	if err != nil {
		_ = file.Close() // #nosec G104 -- abandoning a pre-durable partial; next attempt deletes it
		return "", written, err
	}
	if err := p.faultAt("enclosure-written"); err != nil {
		_ = file.Close() // #nosec G104 -- abandoning a pre-durable partial; next attempt deletes it
		return "", written, err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close() // #nosec G104 -- abandoning a pre-durable partial; next attempt deletes it
		return "", written, err
	}
	if err := file.Close(); err != nil {
		return "", written, err
	}
	if err := p.faultAt("enclosure-synced"); err != nil {
		return "", written, err
	}
	staged := filepath.Join(root, stageArtifactName(key, base, stagedSuffix))
	if err := os.Rename(partial, staged); err != nil {
		return "", written, err
	}
	if err := syncDir(root); err != nil {
		return "", written, err
	}
	if err := p.faultAt("payload-staged"); err != nil {
		return "", written, err
	}
	return staged, written, nil
}

// publishStagedPayload keeps the stage until both paths and the scan job are
// durable. A retry can recognize a link created before an interrupted commit.
func (p *Poller) publishStagedPayload(ctx context.Context, subscription store.Subscription, guid, staged string, now time.Time) error {
	root := subscription.Root
	err := p.store.PublishSubscriptionEntry(ctx, subscription.ID, guid, func() (string, error) {
		path, err := linkStagedPayload(root, &staged, p.link)
		if err != nil {
			return "", err
		}
		return path, p.faultAt("payload-linked")
	})
	if err != nil {
		return discardOrphanedStage(root, stageKey(subscription.ID, guid), err)
	}
	if err := p.enqueueScan(ctx, subscription, now); err != nil {
		return err
	}
	if staged != "" {
		if err := os.Remove(staged); err != nil {
			return err
		}
	}
	if err := syncDir(root); err != nil {
		return err
	}
	return p.faultAt("payload-published")
}

// linkStagedPayload encodes any diverted destination in the staged name
// before linking. The staged inode then identifies our visible file on retry.
func linkStagedPayload(root string, staged *string, link func(string, string) error) (string, error) {
	key, base, ok := parseStageArtifact(filepath.Base(*staged), stagedSuffix)
	if !ok {
		return "", errors.New("ingest: malformed staged payload name")
	}
	info, err := os.Lstat(*staged)
	if err != nil {
		return "", err
	}
	target := filepath.Join(root, base)
	if existing, err := os.Lstat(target); err == nil && os.SameFile(info, existing) {
		return target, syncDir(root)
	}
	target = availablePath(root, base)
	stageForTarget := filepath.Join(root, stageArtifactName(key, filepath.Base(target), stagedSuffix))
	if stageForTarget != *staged {
		if err := os.Rename(*staged, stageForTarget); err != nil {
			return "", err
		}
		*staged = stageForTarget
		if err := syncDir(root); err != nil {
			return "", err
		}
	}
	// Link refuses a concurrent claimant and leaves the stage for the next poll.
	if err := link(*staged, target); err != nil {
		if !errors.Is(err, syscall.EOPNOTSUPP) && !errors.Is(err, syscall.ENOTSUP) &&
			!errors.Is(err, syscall.EPERM) && !errors.Is(err, syscall.EXDEV) && !errors.Is(err, syscall.EMLINK) {
			return "", err
		}
		// No hard links: copy into an exclusively created target so a
		// concurrent claimant is never overwritten, then drop the stage.
		if err := copyExclusive(*staged, target); err != nil {
			return "", err
		}
		if err := os.Remove(*staged); err != nil {
			return "", err
		}
		*staged = ""
	}
	return target, syncDir(root)
}

// resumeStagedPayloads publishes staged payloads whose receipt is already
// durable — a crash landed between acknowledgement and publication. A
// staged payload with no receipt stays put: its entry is still unseen, so
// the entry loop reuses it while the feed lists it, and the post-poll sweep
// clears it once the feed has dropped it.
func (p *Poller) resumeStagedPayloads(ctx context.Context, subscription store.Subscription, seen map[string]bool, now time.Time) (int, error) {
	staged, err := listStageArtifacts(subscription.Root, stagedSuffix)
	if err != nil {
		return 0, err
	}
	if len(staged) == 0 {
		return 0, nil
	}
	seenKeys := make(map[string]string, len(seen))
	for guid := range seen {
		seenKeys[stageKey(subscription.ID, guid)] = guid
	}
	published := 0
	for _, name := range staged {
		key, _, ok := parseStageArtifact(name, stagedSuffix)
		guid, seen := seenKeys[key]
		if !ok || !seen {
			continue
		}
		if err := p.publishStagedPayload(ctx, subscription, guid, filepath.Join(subscription.Root, name), now); err != nil {
			return published, err
		}
		published++
	}
	return published, nil
}

// faultAt is the crash seam described on Poller.fault; production leaves
// fault nil and every boundary is a no-op.
func (p *Poller) faultAt(point string) error {
	if p.fault == nil {
		return nil
	}
	return p.fault(point)
}

// enqueueScan hands the new files to the standard pipeline: the deduped
// Library scan over the Subscription root imports them like any other file.
func (p *Poller) enqueueScan(ctx context.Context, subscription store.Subscription, now time.Time) error {
	job, err := scan.NewJob(scan.JobRequest{
		LibraryID: subscription.LibraryID,
		Root:      subscription.Root,
		CreatedAt: now,
	})
	if err != nil {
		return err
	}
	// A scan already under way may have walked past the new file.
	_, err = p.store.EnqueueJobForChange(ctx, job)
	return err
}

// entryFilename derives a safe on-disk name from the entry title (sanitized)
// plus an extension from the declared MIME type or the enclosure URL path.
func entryFilename(entry scrape.FeedEntry) string {
	name := sanitizeFilename(entry.Title)
	if name == "" {
		sum := sha256.Sum256([]byte(entry.GUID))
		name = "entry-" + hex.EncodeToString(sum[:6])
	}
	return name + "." + enclosureExtension(entry)
}

// mimeExtensions maps the common enclosure MIME types to file extensions.
var mimeExtensions = map[string]string{
	"audio/mpeg":  "mp3",
	"audio/mp3":   "mp3",
	"audio/mp4":   "m4a",
	"audio/x-m4a": "m4a",
	"audio/aac":   "aac",
	"audio/ogg":   "ogg",
	"audio/opus":  "opus",
	"audio/flac":  "flac",
	"audio/wav":   "wav",
	"video/mp4":   "mp4",
	"video/x-m4v": "m4v",
	"video/webm":  "webm",
	"video/mpeg":  "mpg",
}

func enclosureExtension(entry scrape.FeedEntry) string {
	mimeType, _, _ := strings.Cut(entry.EnclosureType, ";")
	if ext, ok := mimeExtensions[strings.ToLower(strings.TrimSpace(mimeType))]; ok {
		return ext
	}
	ext := strings.TrimPrefix(filepath.Ext(urlPathBase(entry.EnclosureURL)), ".")
	if ext != "" && len(ext) <= 5 && isAlphanumeric(ext) {
		return strings.ToLower(ext)
	}
	return "bin"
}

// urlPathBase returns the last path segment of a URL, ignoring the query
// (where private-feed tokens live — never part of a filename).
func urlPathBase(rawURL string) string {
	withoutQuery, _, _ := strings.Cut(rawURL, "?")
	withoutQuery, _, _ = strings.Cut(withoutQuery, "#")
	return filepath.Base(withoutQuery)
}

func isAlphanumeric(text string) bool {
	for _, r := range text {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// sanitizeFilename keeps a conservative character set so a feed-supplied
// title can never traverse paths or smuggle control characters.
func sanitizeFilename(title string) string {
	const maxLen = 120
	var b strings.Builder
	lastDash := false
	for _, r := range strings.TrimSpace(title) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if b.Len()+utf8.RuneLen(r) > maxLen {
				return strings.Trim(b.String(), "-. ")
			}
			b.WriteRune(r)
			lastDash = false
		case r == ' ', r == '-', r == '_', r == '.':
			if b.Len()+1 > maxLen {
				return strings.Trim(b.String(), "-. ")
			}
			if !lastDash {
				b.WriteRune(r)
				lastDash = r != ' '
			}
		default:
			if b.Len()+1 > maxLen {
				return strings.Trim(b.String(), "-. ")
			}
			if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-. ")
}

// availablePath returns dir/name, suffixing "-2", "-3", … before the
// extension when the name is taken — distinct entries with the same title
// must not clobber each other.
func availablePath(dir, name string) string {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	candidate := filepath.Join(dir, name)
	for suffix := 2; ; suffix++ {
		_, targetErr := os.Lstat(candidate)
		_, partialErr := os.Lstat(candidate + ".partial")
		if errors.Is(targetErr, os.ErrNotExist) && errors.Is(partialErr, os.ErrNotExist) {
			return candidate
		}
		candidate = filepath.Join(dir, stem+"-"+strconv.Itoa(suffix)+ext)
		if suffix > 10000 {
			return candidate // pathological; let the open fail loudly
		}
	}
}

// Staging artifacts live beside their destination as dotfiles whose
// suffixes are never media extensions, so the scan pipeline ignores them.
// The name encodes the Subscription owner, GUID key, and destination base
// name — the filesystem itself is the durable owner + GUID → destination
// binding a resumed poll reads back after a crash.
const (
	stagePrefix    = store.SubscriptionStagePrefix
	stageSeparator = store.SubscriptionStageSeparator
	partialSuffix  = store.SubscriptionStagePartialSuffix
	stagedSuffix   = store.SubscriptionStageSuffix
)

// stageKey derives a Subscription-owned staging namespace. The owner tag is
// 128 bits and the GUID digest uses all 256 bits; the exact GUID bytes are
// hashed without normalization.
func stageKey(subscriptionID store.SubscriptionID, guid string) string {
	return store.SubscriptionStageKey(subscriptionID, guid)
}

func stageKeyOwnedBy(key string, subscriptionID store.SubscriptionID) bool {
	owner, guidDigest, ok := strings.Cut(key, ".")
	if !ok {
		return false
	}
	if owner != store.SubscriptionStageOwner(subscriptionID) {
		return false
	}
	decodedGUID, err := hex.DecodeString(guidDigest)
	return err == nil && len(decodedGUID) == sha256.Size && hex.EncodeToString(decodedGUID) == guidDigest
}

func stageArtifactName(key, targetBase, suffix string) string {
	return store.SubscriptionStageName(key, targetBase, suffix)
}

// parseStageArtifact splits a staging artifact name into its GUID key and
// destination base name. sanitizeFilename collapses separator runs and
// enclosure extensions are alphanumeric, so the separator can never occur
// inside a destination base.
func parseStageArtifact(name, suffix string) (key, targetBase string, ok bool) {
	trimmed := strings.TrimPrefix(name, stagePrefix)
	if trimmed == name || !strings.HasSuffix(trimmed, suffix) {
		return "", "", false
	}
	trimmed = strings.TrimSuffix(trimmed, suffix)
	key, targetBase, found := strings.Cut(trimmed, stageSeparator)
	if !found || key == "" || targetBase == "" {
		return "", "", false
	}
	return key, targetBase, true
}

// listStageArtifacts returns the staging artifact names with the given
// suffix in root; a root that does not exist yet has none.
func listStageArtifacts(root, suffix string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		info, err := os.Lstat(filepath.Join(root, entry.Name()))
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if _, _, ok := parseStageArtifact(entry.Name(), suffix); ok {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}

// findStagedPayload returns the staged payload path for the GUID key, or ""
// when no completed download is staged for it.
func findStagedPayload(root, key string) (string, error) {
	names, err := listStageArtifacts(root, stagedSuffix)
	if err != nil {
		return "", err
	}
	for _, name := range names {
		parsedKey, _, _ := parseStageArtifact(name, stagedSuffix)
		if parsedKey == key {
			return filepath.Join(root, name), nil
		}
	}
	return "", nil
}

// removeStageArtifacts deletes the GUID key's artifacts with the given
// suffix — compensation for a crashed attempt before a fresh one starts.
func removeStageArtifacts(root, key, suffix string) error {
	names, err := listStageArtifacts(root, suffix)
	if err != nil {
		return err
	}
	for _, name := range names {
		parsedKey, _, _ := parseStageArtifact(name, suffix)
		if parsedKey != key {
			continue
		}
		if err := os.Remove(filepath.Join(root, name)); err != nil {
			return err
		}
	}
	return nil
}

// sweepStaleArtifacts removes this Subscription's staging leftovers after a
// fully clean poll. Anything owned by another Subscription remains available
// for that owner's receipt-scoped resume. An owned leftover has no matching
// receipt or resume would already have published it, so its unseen entry can
// safely re-download if it returns to the feed.
func sweepStaleArtifacts(root string, subscriptionID store.SubscriptionID) error {
	for _, suffix := range []string{partialSuffix, stagedSuffix} {
		names, err := listStageArtifacts(root, suffix)
		if err != nil {
			return err
		}
		for _, name := range names {
			key, _, _ := parseStageArtifact(name, suffix)
			if !stageKeyOwnedBy(key, subscriptionID) {
				continue
			}
			if err := os.Remove(filepath.Join(root, name)); err != nil {
				return err
			}
		}
	}
	return nil
}

// discardOrphanedStage removes the entry's plaintext staging when err shows
// the Subscription no longer belongs to a plaintext Library: the Library
// turned Encrypted, or the Subscription was removed, while the entry was
// downloading (CORE-3811). Nothing would publish or sweep that staging
// otherwise. Any other error keeps it for the next poll to resume.
func discardOrphanedStage(root, key string, err error) error {
	if !errors.Is(err, store.ErrSubscriptionNotFound) && !errors.Is(err, store.ErrEncryptedLibrarySubscription) {
		return err
	}
	return errors.Join(err, removeStageArtifacts(root, key, partialSuffix), removeStageArtifacts(root, key, stagedSuffix))
}

// stageCheckBytes is how much a download writes between checks that its
// partial file is still in place.
const stageCheckBytes = 1 << 20

// errStageDiscarded stops a download whose partial file was removed under
// it, as the store does when the Library turns Encrypted (CORE-3811).
var errStageDiscarded = errors.New("ingest: staged download was discarded")

// stageWriter writes a download into its partial file and stops it once the
// partial no longer sits at its path, so a Library that turns Encrypted
// part-way does not keep receiving plaintext bytes.
type stageWriter struct {
	file      *os.File
	path      string
	info      os.FileInfo
	unchecked int
}

func newStageWriter(file *os.File, path string) (*stageWriter, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	return &stageWriter{file: file, path: path, info: info}, nil
}

func (w *stageWriter) Write(b []byte) (int, error) {
	if w.unchecked >= stageCheckBytes {
		current, err := os.Lstat(w.path)
		if err != nil || !os.SameFile(w.info, current) {
			return 0, errStageDiscarded
		}
		w.unchecked = 0
	}
	n, err := w.file.Write(b)
	w.unchecked += n
	return n, err
}

// syncDir flushes a directory so a completed rename survives power loss:
// the rename itself is atomic, but the updated directory entry needs its
// own sync to be durable.
func syncDir(dir string) error {
	handle, err := os.Open(dir) // #nosec G304 -- read-only open of the Subscription root this package created, solely to sync the directory
	if err != nil {
		return err
	}
	syncErr := handle.Sync()
	closeErr := handle.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

// copyExclusive copies src to a newly created dst (O_EXCL), syncing it; a
// failed copy removes the partial dst it created.
func copyExclusive(src, dst string) (err error) {
	in, err := os.Open(src) // #nosec G304 -- staged payload path under the Subscription root
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644) // #nosec G304 G302 -- sanitized target under the Subscription root; 0644 as an ordinary Library media file
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(dst)
		}
	}()
	if _, err = io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}
