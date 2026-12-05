package producer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"time"
)

var (
	ErrPublicationDenied   = errors.New("producer: publication denied")
	ErrAuditReconciliation = errors.New("producer: committed publication audit needs reconciliation")
)

// AuthorizationFence is an opaque, short-lived revision returned only after
// current authority is checked. AtomicPublisher must ask the authorizer to
// consume it at the same linearization point as its commit key.
type AuthorizationFence struct {
	Revision string
}

func (f AuthorizationFence) valid() bool {
	return validText(f.Revision, MaxIdentifierBytes)
}

// String prevents accidental bearer/revision disclosure through fmt, slog and
// common error interpolation. Authorizers consume the typed value directly.
func (AuthorizationFence) String() string { return "[REDACTED]" }

func (AuthorizationFence) GoString() string { return "producer.AuthorizationFence{[REDACTED]}" }

type PublicationAuthorizer interface {
	CheckPublicationAuthority(ctx context.Context, pluginID, actionID, jobID string) error
	AcquirePublicationFence(ctx context.Context, pluginID, actionID, jobID string) (AuthorizationFence, error)
	ConsumePublicationFence(ctx context.Context, fence AuthorizationFence) error
}

// ArtifactSource opens the same immutable Core-owned staged snapshot for each
// call made during one Publish operation. It accepts only an opaque object ID.
type ArtifactSource interface {
	OpenArtifact(ctx context.Context, artifactID string) (io.ReadCloser, error)
}

type PublicationOutcome string

const (
	PublicationIntentRecorded PublicationOutcome = "intent"
	PublicationCommitted      PublicationOutcome = "committed"
	PublicationFailed         PublicationOutcome = "failed"
	PublicationReconciled     PublicationOutcome = "reconciled"
)

type PublicationAuditor interface {
	RecordPublication(ctx context.Context, record PublicationAudit) error
}

// AtomicPublisher owns private staging and commit-key durability. PublishAtomic
// stages bytes, calls consumeFence immediately before visibility, and atomically
// makes the stable key and bytes visible only when both callbacks succeed.
type AtomicPublisher interface {
	LookupCommit(ctx context.Context, commitKey string) (PublicationReceipt, bool, error)
	PublishAtomic(ctx context.Context, intent PublicationIntent, write func(io.Writer) error, consumeFence func() error) (PublicationReceipt, error)
}

type PublicationAudit struct {
	PluginID   string
	ActionID   string
	JobID      string
	ArtifactID string
	CommitKey  string
	Outcome    PublicationOutcome
	OccurredAt time.Time
}

type PublicationReceipt struct {
	CommitID    string
	CommitKey   string
	CommittedAt time.Time
}

// PublicationCoordinator owns ordering. Durable callers also hold an exclusive
// artifact lease; after success they atomically persist the receipt and
// ObjectConsumed. Reconciliation repeats Publish with the same commit key.
type PublicationCoordinator struct {
	Authorize PublicationAuthorizer
	Source    ArtifactSource
	Audit     PublicationAuditor
	Sink      AtomicPublisher
	Now       func() time.Time
}

// CommitKey returns the stable publication identity without bearer material.
// It returns an empty string for invalid records, keeping oversized untrusted
// fields from being concatenated before the fixed record ceilings are applied.
func CommitKey(job Job, artifact StagedObject) string {
	if job.Validate() != nil || artifact.Validate() != nil {
		return ""
	}
	value := "beamfall-producer-publication/v1\x00" + job.PluginID + "\x00" + job.ActionID + "\x00" +
		job.ID + "\x00" + artifact.ID + "\x00" + artifact.ContentSHA256 + "\x00" + artifact.MediaType + "\x00" +
		fmt.Sprintf("%d", artifact.SizeBytes) + "\x00" + job.PublicationSinkSHA256
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

// NewPublicationIntent derives the commit key in Core; callers cannot choose
// an arbitrary idempotency domain. The sink bearer is intentionally not stored
// in the returned value.
func NewPublicationIntent(job Job, artifact StagedObject) (PublicationIntent, error) {
	if job.Validate() != nil || artifact.Validate() != nil || artifact.Kind != ObjectArtifact ||
		artifact.PluginID != job.PluginID || artifact.ActionID != job.ActionID || artifact.JobID != job.ID {
		return PublicationIntent{}, ErrInvalidRecord
	}
	return PublicationIntent{
		SchemaVersion: SchemaVersion,
		JobID:         job.ID, ArtifactID: artifact.ID, CommitKey: CommitKey(job, artifact),
	}, nil
}

func (c PublicationCoordinator) Publish(ctx context.Context, job Job, artifact StagedObject, artifactCapability, sinkCapability string, intent PublicationIntent) (PublicationReceipt, error) {
	if c.Authorize == nil || c.Source == nil || c.Audit == nil || c.Sink == nil {
		return PublicationReceipt{}, ErrPublicationDenied
	}
	now := time.Now().UTC()
	if c.Now != nil {
		now = c.Now().UTC()
	}
	if job.Validate() != nil || artifact.Validate() != nil || intent.Validate() != nil ||
		artifact.Kind != ObjectArtifact ||
		artifact.PluginID != job.PluginID || artifact.ActionID != job.ActionID || artifact.JobID != job.ID {
		return PublicationReceipt{}, ErrPublicationDenied
	}
	wantCommitKey := CommitKey(job, artifact)
	if intent.JobID != job.ID || intent.ArtifactID != artifact.ID || intent.CommitKey != wantCommitKey {
		return PublicationReceipt{}, ErrPublicationDenied
	}

	// Lookup is authorization-gated so commit existence is not an oracle, but it
	// does not allocate a one-shot commit fence.
	if err := c.Authorize.CheckPublicationAuthority(ctx, job.PluginID, job.ActionID, job.ID); err != nil {
		// Authorization implementations may distinguish missing, revoked and
		// foreign records internally. Do not turn those details into an oracle at
		// this package boundary.
		return PublicationReceipt{}, ErrPublicationDenied
	}
	if receipt, ok, lookupErr := c.Sink.LookupCommit(ctx, intent.CommitKey); lookupErr != nil {
		return PublicationReceipt{}, lookupErr
	} else if ok {
		if err := validateReceipt(receipt, intent.CommitKey); err != nil {
			return PublicationReceipt{}, err
		}
		auditErr := c.Audit.RecordPublication(ctx, publicationAudit(job, artifact, intent.CommitKey, PublicationReconciled, now))
		if auditErr != nil {
			return receipt, errors.Join(ErrAuditReconciliation, auditErr)
		}
		return receipt, nil
	}
	// Only creation of a new commit requires live job/object state and bearers.
	// Reconciliation above remains possible after local expiry or consumption.
	if job.State != JobRunning || artifact.State != ObjectAvailable ||
		now.Before(job.CreatedAt) || now.Before(artifact.CreatedAt) ||
		!now.Before(job.ExpiresAt) || !now.Before(artifact.ExpiresAt) ||
		CapabilityMatches(CapabilityArtifact, artifactCapability, artifact.CapabilitySHA256) != nil ||
		CapabilityMatches(CapabilitySink, sinkCapability, job.PublicationSinkSHA256) != nil {
		return PublicationReceipt{}, ErrPublicationDenied
	}

	// Acquire exactly one fence for the actual commit. The sink privately stages
	// and verifies one stream before consuming the fence and making it visible.
	fence, err := c.Authorize.AcquirePublicationFence(ctx, job.PluginID, job.ActionID, job.ID)
	if err != nil || !fence.valid() {
		return PublicationReceipt{}, ErrPublicationDenied
	}
	if err := c.Audit.RecordPublication(ctx, publicationAudit(job, artifact, intent.CommitKey, PublicationIntentRecorded, now)); err != nil {
		return PublicationReceipt{}, err
	}

	receipt, err := c.Sink.PublishAtomic(ctx, intent, func(dst io.Writer) error {
		return c.copyVerified(ctx, artifact, dst)
	}, func() error {
		return c.Authorize.ConsumePublicationFence(ctx, fence)
	})
	if err != nil {
		auditErr := c.Audit.RecordPublication(ctx, publicationAudit(job, artifact, intent.CommitKey, PublicationFailed, now))
		return PublicationReceipt{}, errors.Join(err, auditErr)
	}
	if err := validateReceipt(receipt, intent.CommitKey); err != nil {
		return PublicationReceipt{}, err
	}
	if err := c.Audit.RecordPublication(ctx, publicationAudit(job, artifact, intent.CommitKey, PublicationCommitted, now)); err != nil {
		return receipt, errors.Join(ErrAuditReconciliation, err)
	}
	return receipt, nil
}

func publicationAudit(job Job, artifact StagedObject, commitKey string, outcome PublicationOutcome, now time.Time) PublicationAudit {
	return PublicationAudit{
		PluginID: job.PluginID, ActionID: job.ActionID, JobID: job.ID,
		ArtifactID: artifact.ID, CommitKey: commitKey, Outcome: outcome, OccurredAt: now,
	}
}

func validateReceipt(receipt PublicationReceipt, commitKey string) error {
	if !validID(receipt.CommitID) || receipt.CommitKey != commitKey || receipt.CommittedAt.IsZero() ||
		receipt.CommittedAt.Location() != time.UTC {
		return fmt.Errorf("%w: invalid publication receipt", ErrPublicationDenied)
	}
	return nil
}

func (c PublicationCoordinator) copyVerified(ctx context.Context, artifact StagedObject, dst io.Writer) error {
	src, err := c.Source.OpenArtifact(ctx, artifact.ID)
	if err != nil {
		return err
	}
	defer src.Close()

	hash := sha256.New()
	limited := io.LimitReader(src, artifact.SizeBytes+1)
	written, err := io.Copy(io.MultiWriter(dst, hash), limited)
	if err != nil {
		return err
	}
	if written != artifact.SizeBytes || hex.EncodeToString(hash.Sum(nil)) != artifact.ContentSHA256 {
		return ErrArtifactMismatch
	}
	return nil
}
