package producer

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 5, 17, 0, 0, 0, time.UTC)

func testCapability(t *testing.T, kind CapabilityKind, fill byte) (string, string) {
	t.Helper()
	token, fingerprint, err := issueCapability(kind, bytes.NewReader(bytes.Repeat([]byte{fill}, capabilityEntropyBytes)))
	if err != nil {
		t.Fatal(err)
	}
	return token, fingerprint
}

func validObject(t *testing.T, kind ObjectKind) (StagedObject, string) {
	t.Helper()
	capKind := CapabilityInput
	if kind == ObjectArtifact {
		capKind = CapabilityArtifact
	}
	token, fingerprint := testCapability(t, capKind, 1)
	return StagedObject{
		SchemaVersion: SchemaVersion, ID: "object-1", Kind: kind, PluginID: "plugin-1", ActionID: "action-1",
		JobID: "job-1", Name: "source", CapabilitySHA256: fingerprint, Filename: "source.bin",
		MediaType: "application/octet-stream", SizeBytes: 5,
		ContentSHA256: "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824",
		State:         ObjectAvailable, CreatedAt: testNow, ExpiresAt: testNow.Add(time.Hour),
	}, token
}

func validJob(t *testing.T) (Job, string) {
	t.Helper()
	sink, sinkFingerprint := testCapability(t, CapabilitySink, 2)
	job := Job{
		SchemaVersion: SchemaVersion, ID: "job-1", PluginID: "plugin-1", ActionID: "action-1",
		Kind: "generate-media", InputIDs: []string{"input-1"}, PublicationSinkSHA256: sinkFingerprint,
		CausationSHA256: strings.Repeat("3", 64), PlanSHA256: strings.Repeat("4", 64),
		ProviderRevisionSHA256: strings.Repeat("5", 64), InvocationBindingSHA256: strings.Repeat("6", 64), State: JobRunning,
		Resources: ResourceBudget{CPUUnits: 2, MemoryBytes: 1 << 30, ScratchBytes: 2 << 30, WallTime: time.Hour, GPU: GPUNone},
		CreatedAt: testNow, ExpiresAt: testNow.Add(2 * time.Hour),
	}
	return job, sink
}

func validPublicationIntent(jobID string) PublicationIntent {
	return PublicationIntent{
		SchemaVersion: SchemaVersion,
		JobID:         jobID,
		ArtifactID:    "artifact-1",
		CommitKey:     strings.Repeat("6", 64),
	}
}

func TestStagedObjectValidationRejectsPathsLifetimeAndInputConsumption(t *testing.T) {
	base, _ := validObject(t, ObjectInput)
	cases := map[string]func(*StagedObject){
		"path":        func(o *StagedObject) { o.Filename = "../secret.txt" },
		"URL":         func(o *StagedObject) { o.Filename = "https://host" },
		"non UTC":     func(o *StagedObject) { o.CreatedAt = o.CreatedAt.In(time.FixedZone("offset", 3600)) },
		"long lived":  func(o *StagedObject) { o.ExpiresAt = o.CreatedAt.Add(MaxObjectTTL + time.Second) },
		"input spent": func(o *StagedObject) { o.State = ObjectConsumed },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			got := base
			mutate(&got)
			if !errors.Is(got.Validate(), ErrInvalidRecord) {
				t.Fatalf("Validate() = %v", got.Validate())
			}
		})
	}
}

func TestCapabilitiesAreDomainSeparatedAndErrorsDoNotEchoTokens(t *testing.T) {
	token, artifactFingerprint := testCapability(t, CapabilityArtifact, 7)
	if err := CapabilityMatches(CapabilityArtifact, token, artifactFingerprint); err != nil {
		t.Fatal(err)
	}
	if err := CapabilityMatches(CapabilitySink, token, artifactFingerprint); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("cross-domain match = %v", err)
	} else if strings.Contains(err.Error(), token) {
		t.Fatal("denial echoed bearer")
	}
	if _, _, err := issueCapability(CapabilityArtifact, nil); !errors.Is(err, ErrInvalidRecord) {
		t.Fatalf("nil entropy source = %v", err)
	}
}

func TestCheckpointBindingPreventsCrossJobReplay(t *testing.T) {
	first, _ := validJob(t)
	first.InvocationBindingSHA256 = ""
	input, _ := validObject(t, ObjectInput)
	input.ID, input.JobID, input.PluginID, input.ActionID = first.InputIDs[0], first.ID, first.PluginID, first.ActionID
	input.ExpiresAt = first.ExpiresAt
	firstBinding, err := NewInvocationBinding(first, []StagedObject{input}, validPublicationIntent(first.ID), strings.Repeat("7", 64), first.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	first.InvocationBindingSHA256 = firstBinding.BindingSHA256
	first.Checkpoint = &Checkpoint{SchemaVersion: SchemaVersion, FormatVersion: 1, JobID: first.ID, BindingSHA256: CheckpointBinding(first), Data: []byte("sensitive offset")}
	if err := first.Validate(); err != nil {
		t.Fatalf("first job: %v", err)
	}
	second := first
	second.ID = "job-2"
	second.InputIDs = []string{"input-2"}
	copiedCheckpoint := &Checkpoint{SchemaVersion: first.Checkpoint.SchemaVersion, FormatVersion: first.Checkpoint.FormatVersion, JobID: second.ID, BindingSHA256: first.Checkpoint.BindingSHA256, Data: append([]byte(nil), first.Checkpoint.Data...)}
	second.Checkpoint = nil
	second.InvocationBindingSHA256 = ""
	input.ID, input.JobID = second.InputIDs[0], second.ID
	secondBinding, err := NewInvocationBinding(second, []StagedObject{input}, validPublicationIntent(second.ID), strings.Repeat("7", 64), second.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	second.InvocationBindingSHA256 = secondBinding.BindingSHA256
	second.Checkpoint = copiedCheckpoint
	if !errors.Is(second.Validate(), ErrInvalidRecord) {
		t.Fatalf("copied checkpoint validated for another job: %v", second.Validate())
	}
}

func TestInvocationBindingRejectsMovedWorkerResult(t *testing.T) {
	job, _ := validJob(t)
	job.InvocationBindingSHA256 = ""
	input, _ := validObject(t, ObjectInput)
	input.ID, input.JobID, input.PluginID, input.ActionID = job.InputIDs[0], job.ID, job.PluginID, job.ActionID
	input.ExpiresAt = job.ExpiresAt
	binding, err := NewInvocationBinding(job, []StagedObject{input}, validPublicationIntent(job.ID), strings.Repeat("7", 64), job.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	result := WorkerResultBinding{
		SchemaVersion: SchemaVersion, JobID: job.ID, StagingObjectID: "staged-1",
		PublicationIntentSHA256: binding.PublicationIntentSHA256, BindingSHA256: binding.BindingSHA256,
	}
	if err := result.ValidateAgainst(binding); err != nil {
		t.Fatalf("valid result: %v", err)
	}
	result.JobID = "job-2"
	if !errors.Is(result.ValidateAgainst(binding), ErrInvalidRecord) {
		t.Fatal("result moved to another job")
	}
}

func TestInvocationBindingRejectsTerminalJob(t *testing.T) {
	job, _ := validJob(t)
	job.InvocationBindingSHA256 = ""
	job.State = JobCompleted
	input, _ := validObject(t, ObjectInput)
	input.ID, input.JobID, input.PluginID, input.ActionID = job.InputIDs[0], job.ID, job.PluginID, job.ActionID
	input.ExpiresAt = job.ExpiresAt
	if _, err := NewInvocationBinding(job, []StagedObject{input}, validPublicationIntent(job.ID), strings.Repeat("7", 64), job.ExpiresAt); !errors.Is(err, ErrInvalidRecord) {
		t.Fatalf("terminal binding = %v", err)
	}
}

func TestInvocationBindingCommitsExactInputMetadataAndNanosecondExpiry(t *testing.T) {
	job, _ := validJob(t)
	job.InvocationBindingSHA256 = ""
	input, _ := validObject(t, ObjectInput)
	input.ID, input.JobID, input.PluginID, input.ActionID = job.InputIDs[0], job.ID, job.PluginID, job.ActionID
	input.ExpiresAt = job.ExpiresAt
	intent := validPublicationIntent(job.ID)
	staging := strings.Repeat("7", 64)

	base, err := NewInvocationBinding(job, []StagedObject{input}, intent, staging, job.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	renamed := input
	renamed.Filename = "renamed.bin"
	withFilename, err := NewInvocationBinding(job, []StagedObject{renamed}, intent, staging, job.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	if withFilename.BindingSHA256 == base.BindingSHA256 {
		t.Fatal("binding ignored input filename")
	}

	nanosecondExpiry := job.ExpiresAt.Add(-time.Nanosecond)
	withExactExpiry, err := NewInvocationBinding(job, []StagedObject{input}, intent, staging, nanosecondExpiry)
	if err != nil {
		t.Fatal(err)
	}
	if withExactExpiry.BindingSHA256 == base.BindingSHA256 {
		t.Fatal("binding truncated expiry precision")
	}
}

func TestInvocationBindingRejectsCallerChosenOrCrossJobPublicationIntent(t *testing.T) {
	job, _ := validJob(t)
	job.InvocationBindingSHA256 = ""
	input, _ := validObject(t, ObjectInput)
	input.ID, input.JobID, input.PluginID, input.ActionID = job.InputIDs[0], job.ID, job.PluginID, job.ActionID
	input.ExpiresAt = job.ExpiresAt
	intent := validPublicationIntent("other-job")
	if _, err := NewInvocationBinding(job, []StagedObject{input}, intent, strings.Repeat("7", 64), job.ExpiresAt); !errors.Is(err, ErrInvalidRecord) {
		t.Fatalf("cross-job publication intent = %v", err)
	}
	intent = validPublicationIntent(job.ID)
	digest, err := PublicationIntentDigest(intent)
	if err != nil || !digestPattern.MatchString(digest) {
		t.Fatalf("canonical intent digest = %q, %v", digest, err)
	}
	changed := intent
	changed.ArtifactID = "artifact-2"
	changedDigest, err := PublicationIntentDigest(changed)
	if err != nil || changedDigest == digest {
		t.Fatalf("intent digest did not bind artifact: %q, %v", changedDigest, err)
	}
}

func TestLifecycleSeparatesRereadableInputAndSingleUseArtifact(t *testing.T) {
	input, _ := validObject(t, ObjectInput)
	if _, err := TransitionObject(input, ObjectConsumed); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("consume input = %v", err)
	}
	if expired, err := TransitionObject(input, ObjectExpired); err != nil || expired.State != ObjectExpired {
		t.Fatalf("expire input = %#v, %v", expired, err)
	}
	artifact, _ := validObject(t, ObjectArtifact)
	consumed, err := TransitionObject(artifact, ObjectConsumed)
	if err != nil || consumed.State != ObjectConsumed {
		t.Fatalf("consume artifact = %#v, %v", consumed, err)
	}
	if _, err := TransitionObject(consumed, ObjectAvailable); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("revive artifact = %v", err)
	}
}

func TestQuotaReservationIsFencedAndIdempotent(t *testing.T) {
	token, fingerprint := testCapability(t, CapabilityReservation, 9)
	r := QuotaReservation{
		SchemaVersion: SchemaVersion, ID: "reservation-1", PluginID: "plugin-1", JobID: "job-1",
		Bytes: 1024, Objects: 2, ActiveJobs: 1, FenceSHA256: fingerprint, Revision: 4,
		State: ReservationHeld, CreatedAt: testNow, ExpiresAt: testNow.Add(time.Hour),
	}
	committed, err := TransitionReservation(r, ReservationCommitted, 4, token)
	if err != nil || committed.Revision != 5 {
		t.Fatalf("commit = %#v, %v", committed, err)
	}
	retry, err := TransitionReservation(committed, ReservationCommitted, 4, token)
	if err != nil || retry != committed {
		t.Fatalf("idempotent retry = %#v, %v", retry, err)
	}
	if _, err := TransitionReservation(committed, ReservationReleased, 4, token); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("stale release = %v", err)
	}
	overflow := r
	overflow.Revision = ^uint64(0)
	if _, err := TransitionReservation(overflow, ReservationCommitted, overflow.Revision, token); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("overflow transition = %v", err)
	}
}
