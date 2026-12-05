package producer

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"time"
)

// InvocationBinding is Core-owned durable metadata for the narrow authority a
// worker receives. ArtifactStagingSHA256 fingerprints a write-only staging
// bearer. PublicationIntentSHA256 and BindingSHA256 are non-secret commitments;
// the destination publication bearer is intentionally absent.
type InvocationBinding struct {
	SchemaVersion           uint
	JobID                   string
	ArtifactStagingSHA256   string
	PublicationIntentSHA256 string
	BindingSHA256           string
	CreatedAt               time.Time
	ExpiresAt               time.Time
}

func (b InvocationBinding) Validate() error {
	if b.SchemaVersion != SchemaVersion || !validID(b.JobID) ||
		!digestPattern.MatchString(b.ArtifactStagingSHA256) ||
		!digestPattern.MatchString(b.PublicationIntentSHA256) ||
		!digestPattern.MatchString(b.BindingSHA256) || !validWindow(b.CreatedAt, b.ExpiresAt, MaxJobTTL) {
		return ErrInvalidRecord
	}
	return nil
}

// NewInvocationBinding commits the exact worker invocation without granting
// destination publication. Inputs must appear in the same order as Job.InputIDs.
func NewInvocationBinding(job Job, inputs []StagedObject, publicationIntentSHA256, artifactStagingSHA256 string, expiresAt time.Time) (InvocationBinding, error) {
	if job.validateBase() != nil || (job.State != JobQueued && job.State != JobRunning) || job.Checkpoint != nil || len(inputs) != len(job.InputIDs) ||
		!digestPattern.MatchString(publicationIntentSHA256) ||
		!digestPattern.MatchString(artifactStagingSHA256) || expiresAt.Location() != time.UTC ||
		expiresAt.After(job.ExpiresAt) || !expiresAt.After(job.CreatedAt) {
		return InvocationBinding{}, ErrInvalidRecord
	}

	var canonical bytes.Buffer
	writeBindingString(&canonical, "beamfall-producer-invocation/v1")
	for _, field := range []string{
		job.PluginID, job.ActionID, job.ID, job.Kind, job.CausationSHA256, job.PublicationSinkSHA256,
		job.PlanSHA256, job.ProviderRevisionSHA256, publicationIntentSHA256, artifactStagingSHA256,
	} {
		writeBindingString(&canonical, field)
	}
	_ = binary.Write(&canonical, binary.BigEndian, uint64(job.Resources.CPUUnits))
	_ = binary.Write(&canonical, binary.BigEndian, uint64(job.Resources.MemoryBytes))
	_ = binary.Write(&canonical, binary.BigEndian, uint64(job.Resources.ScratchBytes))
	_ = binary.Write(&canonical, binary.BigEndian, uint64(job.Resources.WallTime))
	writeBindingString(&canonical, string(job.Resources.GPU))
	writeBindingTime(&canonical, job.ExpiresAt)
	writeBindingTime(&canonical, expiresAt)
	for i, input := range inputs {
		if input.Validate() != nil || input.Kind != ObjectInput || input.State != ObjectAvailable || input.ID != job.InputIDs[i] ||
			input.PluginID != job.PluginID || input.ActionID != job.ActionID || input.JobID != job.ID || input.ExpiresAt.Before(expiresAt) {
			return InvocationBinding{}, ErrInvalidRecord
		}
		for _, field := range []string{input.ID, input.Name, input.MediaType, input.ContentSHA256, input.CapabilitySHA256} {
			writeBindingString(&canonical, field)
		}
		_ = binary.Write(&canonical, binary.BigEndian, uint64(input.SizeBytes))
		writeBindingTime(&canonical, input.ExpiresAt)
	}
	digest := sha256.Sum256(canonical.Bytes())
	bindingSHA256 := hex.EncodeToString(digest[:])
	if job.InvocationBindingSHA256 != "" && job.InvocationBindingSHA256 != bindingSHA256 {
		return InvocationBinding{}, ErrInvalidRecord
	}
	return InvocationBinding{
		SchemaVersion: SchemaVersion, JobID: job.ID, ArtifactStagingSHA256: artifactStagingSHA256,
		PublicationIntentSHA256: publicationIntentSHA256, BindingSHA256: bindingSHA256,
		CreatedAt: job.CreatedAt, ExpiresAt: expiresAt,
	}, nil
}

// WorkerResultBinding contains only non-secret echoes and the opaque staging
// object identifier. It grants no read or publication authority.
type WorkerResultBinding struct {
	SchemaVersion           uint
	JobID                   string
	StagingObjectID         string
	PublicationIntentSHA256 string
	BindingSHA256           string
}

func (r WorkerResultBinding) ValidateAgainst(binding InvocationBinding) error {
	if binding.Validate() != nil || r.SchemaVersion != SchemaVersion || !validID(r.StagingObjectID) ||
		r.JobID != binding.JobID || r.PublicationIntentSHA256 != binding.PublicationIntentSHA256 ||
		r.BindingSHA256 != binding.BindingSHA256 {
		return ErrInvalidRecord
	}
	return nil
}

func writeBindingString(dst *bytes.Buffer, value string) {
	_ = binary.Write(dst, binary.BigEndian, uint64(len(value)))
	_, _ = dst.WriteString(value)
}

func writeBindingTime(dst *bytes.Buffer, value time.Time) {
	_ = binary.Write(dst, binary.BigEndian, value.UnixMilli())
}
