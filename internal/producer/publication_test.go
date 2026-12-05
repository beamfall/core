package producer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

type fakeAuthorizer struct {
	acquires   int
	checkErr   error
	acquireErr error
	consumeErr error
}

func (a *fakeAuthorizer) CheckPublicationAuthority(context.Context, string, string, string) error {
	return a.checkErr
}

func (a *fakeAuthorizer) AcquirePublicationFence(context.Context, string, string, string) (AuthorizationFence, error) {
	a.acquires++
	return AuthorizationFence{Revision: "revision-1"}, a.acquireErr
}
func (a *fakeAuthorizer) ConsumePublicationFence(context.Context, AuthorizationFence) error {
	return a.consumeErr
}

type fakeSource struct {
	data  []byte
	opens int
}

func (s *fakeSource) OpenArtifact(context.Context, string) (io.ReadCloser, error) {
	s.opens++
	return io.NopCloser(bytes.NewReader(s.data)), nil
}

type fakeAudit struct {
	records []PublicationAudit
	failOn  PublicationOutcome
}

func (a *fakeAudit) RecordPublication(_ context.Context, record PublicationAudit) error {
	a.records = append(a.records, record)
	if record.Outcome == a.failOn {
		return errors.New("audit unavailable")
	}
	return nil
}

type fakeSink struct {
	receipt   PublicationReceipt
	existing  bool
	publishes int
	committed []byte
}

func (s *fakeSink) LookupCommit(context.Context, string) (PublicationReceipt, bool, error) {
	return s.receipt, s.existing, nil
}
func (s *fakeSink) PublishAtomic(_ context.Context, intent PublicationIntent, write func(io.Writer) error, consumeFence func() error) (PublicationReceipt, error) {
	s.publishes++
	var dst bytes.Buffer
	if err := write(&dst); err != nil {
		return PublicationReceipt{}, err
	}
	if err := consumeFence(); err != nil {
		return PublicationReceipt{}, err
	}
	s.committed = dst.Bytes()
	return s.receipt, nil
}

func publicationFixture(t *testing.T) (Job, StagedObject, string, string, PublicationIntent, *fakeAuthorizer, *fakeSource, *fakeAudit, *fakeSink, PublicationCoordinator) {
	t.Helper()
	job, sinkCapability := validJob(t)
	artifact, artifactCapability := validObject(t, ObjectArtifact)
	artifact.JobID, artifact.PluginID, artifact.ActionID = job.ID, job.PluginID, job.ActionID
	artifact.Name, artifact.Filename, artifact.MediaType = "media", "result.bin", "application/octet-stream"
	intent, err := NewPublicationIntent(job, artifact)
	if err != nil {
		t.Fatal(err)
	}
	authorize := &fakeAuthorizer{}
	source := &fakeSource{data: []byte("hello")}
	audit := &fakeAudit{}
	sink := &fakeSink{receipt: PublicationReceipt{CommitID: "commit-1", CommitKey: intent.CommitKey, CommittedAt: testNow.Add(time.Minute)}}
	coordinator := PublicationCoordinator{Authorize: authorize, Source: source, Audit: audit, Sink: sink, Now: func() time.Time { return testNow.Add(time.Minute) }}
	return job, artifact, artifactCapability, sinkCapability, intent, authorize, source, audit, sink, coordinator
}

func TestPublishStreamsOnceFencesAuditsAndCommits(t *testing.T) {
	job, artifact, artifactCap, sinkCap, intent, auth, source, audit, sink, coordinator := publicationFixture(t)
	receipt, err := coordinator.Publish(context.Background(), job, artifact, artifactCap, sinkCap, intent)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.CommitKey != intent.CommitKey || auth.acquires != 1 || source.opens != 1 || sink.publishes != 1 || string(sink.committed) != "hello" {
		t.Fatalf("publication state: receipt=%#v acquires=%d opens=%d publishes=%d bytes=%q", receipt, auth.acquires, source.opens, sink.publishes, sink.committed)
	}
	if len(audit.records) != 2 || audit.records[0].Outcome != PublicationIntentRecorded || audit.records[1].Outcome != PublicationCommitted {
		t.Fatalf("audits = %#v", audit.records)
	}
}

func TestCommitKeyBindsImmutableContentIdentity(t *testing.T) {
	job, artifact, _, _, intent, _, _, _, _, _ := publicationFixture(t)
	changed := artifact
	changed.ContentSHA256 = strings.Repeat("a", 64)
	if CommitKey(job, changed) == intent.CommitKey {
		t.Fatal("commit key ignored content digest")
	}
	changed = artifact
	changed.SizeBytes++
	if CommitKey(job, changed) == intent.CommitKey {
		t.Fatal("commit key ignored content size")
	}
	changed = artifact
	changed.MediaType = "application/pdf"
	if CommitKey(job, changed) == intent.CommitKey {
		t.Fatal("commit key ignored media type")
	}
}

func TestCommitKeyRejectsInvalidRecordsBeforeCanonicalization(t *testing.T) {
	job, artifact, _, _, _, _, _, _, _, _ := publicationFixture(t)
	artifact.Filename = strings.Repeat("x", MaxFilenameBytes+1)
	if key := CommitKey(job, artifact); key != "" {
		t.Fatalf("invalid record produced commit key %q", key)
	}
}

func TestPublishRejectsMismatchBeforeVisibility(t *testing.T) {
	job, artifact, artifactCap, sinkCap, intent, _, source, _, sink, coordinator := publicationFixture(t)
	source.data = []byte("altered")
	if _, err := coordinator.Publish(context.Background(), job, artifact, artifactCap, sinkCap, intent); !errors.Is(err, ErrArtifactMismatch) {
		t.Fatalf("Publish = %v", err)
	}
	if sink.publishes != 1 || len(sink.committed) != 0 {
		t.Fatal("mismatched artifact became visible")
	}
}

func TestPublishFenceRevocationPreventsCommit(t *testing.T) {
	job, artifact, artifactCap, sinkCap, intent, auth, _, audit, sink, coordinator := publicationFixture(t)
	auth.consumeErr = errors.New("revoked")
	if _, err := coordinator.Publish(context.Background(), job, artifact, artifactCap, sinkCap, intent); err == nil {
		t.Fatal("Publish succeeded after revocation")
	}
	if len(sink.committed) != 0 || audit.records[len(audit.records)-1].Outcome != PublicationFailed {
		t.Fatalf("committed=%q audits=%#v", sink.committed, audit.records)
	}
}

func TestPublishReconcilesLostResponseWithoutRepublishing(t *testing.T) {
	job, artifact, artifactCap, sinkCap, intent, _, source, audit, sink, coordinator := publicationFixture(t)
	sink.existing = true
	receipt, err := coordinator.Publish(context.Background(), job, artifact, artifactCap, sinkCap, intent)
	if err != nil || receipt.CommitKey != intent.CommitKey {
		t.Fatalf("reconcile = %#v, %v", receipt, err)
	}
	if source.opens != 0 || sink.publishes != 0 || len(audit.records) != 1 || audit.records[0].Outcome != PublicationReconciled {
		t.Fatalf("opens=%d publishes=%d audits=%#v", source.opens, sink.publishes, audit.records)
	}
}

func TestPublishReconcilesCommitAfterLocalExpiry(t *testing.T) {
	job, artifact, artifactCap, sinkCap, intent, _, source, audit, sink, coordinator := publicationFixture(t)
	sink.existing = true
	job.State = JobCompleted
	artifact.State = ObjectConsumed
	coordinator.Now = func() time.Time { return job.ExpiresAt.Add(time.Hour) }
	receipt, err := coordinator.Publish(context.Background(), job, artifact, artifactCap, sinkCap, intent)
	if err != nil || receipt.CommitKey != intent.CommitKey {
		t.Fatalf("expired reconcile = %#v, %v", receipt, err)
	}
	if source.opens != 0 || sink.publishes != 0 || len(audit.records) != 1 || audit.records[0].Outcome != PublicationReconciled {
		t.Fatalf("opens=%d publishes=%d audits=%#v", source.opens, sink.publishes, audit.records)
	}
}

func TestPublishIntentAuditFailureCallsNoSink(t *testing.T) {
	job, artifact, artifactCap, sinkCap, intent, _, _, audit, sink, coordinator := publicationFixture(t)
	audit.failOn = PublicationIntentRecorded
	if _, err := coordinator.Publish(context.Background(), job, artifact, artifactCap, sinkCap, intent); err == nil {
		t.Fatal("Publish succeeded with failed intent audit")
	}
	if sink.publishes != 0 {
		t.Fatal("sink called after failed intent audit")
	}
}

func TestPublishReturnsCommittedReceiptWhenOutcomeAuditNeedsReconciliation(t *testing.T) {
	job, artifact, artifactCap, sinkCap, intent, _, _, audit, _, coordinator := publicationFixture(t)
	audit.failOn = PublicationCommitted
	receipt, err := coordinator.Publish(context.Background(), job, artifact, artifactCap, sinkCap, intent)
	if !errors.Is(err, ErrAuditReconciliation) || receipt.CommitKey != intent.CommitKey {
		t.Fatalf("Publish = %#v, %v", receipt, err)
	}
}

func TestPublishRejectsCrossDomainSinkTokenBeforeReading(t *testing.T) {
	job, artifact, artifactCap, _, intent, _, source, _, sink, coordinator := publicationFixture(t)
	if _, err := coordinator.Publish(context.Background(), job, artifact, artifactCap, artifactCap, intent); !errors.Is(err, ErrPublicationDenied) {
		t.Fatalf("Publish = %v", err)
	}
	if source.opens != 0 || sink.publishes != 0 {
		t.Fatalf("opens=%d publishes=%d", source.opens, sink.publishes)
	}
}

func TestPublishRejectsPreCreationAndNormalizesAuthorizationErrors(t *testing.T) {
	job, artifact, artifactCap, sinkCap, intent, auth, source, _, sink, coordinator := publicationFixture(t)
	coordinator.Now = func() time.Time { return job.CreatedAt.Add(-time.Nanosecond) }
	if _, err := coordinator.Publish(context.Background(), job, artifact, artifactCap, sinkCap, intent); !errors.Is(err, ErrPublicationDenied) {
		t.Fatalf("pre-creation Publish = %v", err)
	}
	if source.opens != 0 || sink.publishes != 0 {
		t.Fatalf("pre-creation opens=%d publishes=%d", source.opens, sink.publishes)
	}

	coordinator.Now = func() time.Time { return testNow.Add(time.Minute) }
	auth.checkErr = errors.New("foreign tenant job exists")
	_, err := coordinator.Publish(context.Background(), job, artifact, artifactCap, sinkCap, intent)
	if !errors.Is(err, ErrPublicationDenied) || strings.Contains(err.Error(), "foreign tenant") {
		t.Fatalf("authorization detail leaked: %v", err)
	}
}
