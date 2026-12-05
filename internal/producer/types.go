// Package producer defines Core's capability-safe boundary for asynchronous
// artifact producers. It contains policy and store-neutral values only: no
// worker transport, filesystem implementation, public API, or plugin-domain
// vocabulary.
package producer

import (
	"errors"
	"mime"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	SchemaVersion = 1

	MaxIdentifierBytes = 128
	MaxFilenameBytes   = 255
	MaxMediaTypeBytes  = 128
	MaxStagedBytes     = int64(64 << 30)
	MaxCheckpointBytes = 256 << 10
	MaxJobInputs       = 4
	MaxCPUUnits        = 256
	MaxMemoryBytes     = int64(1 << 40)
	MaxScratchBytes    = int64(8 << 40)
	MaxWallTime        = 7 * 24 * time.Hour
	MaxObjectTTL       = 30 * 24 * time.Hour
	MaxJobTTL          = 30 * 24 * time.Hour
)

var (
	ErrInvalidRecord     = errors.New("producer: invalid record")
	ErrInvalidTransition = errors.New("producer: invalid lifecycle transition")
	ErrCapabilityDenied  = errors.New("producer: capability denied")
	ErrArtifactMismatch  = errors.New("producer: artifact mismatch")
)

var (
	slugPattern   = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type ObjectKind string

const (
	ObjectInput    ObjectKind = "input"
	ObjectArtifact ObjectKind = "artifact"
)

type ObjectState string

const (
	ObjectAvailable ObjectState = "available"
	ObjectConsumed  ObjectState = "consumed"
	ObjectExpired   ObjectState = "expired"
	ObjectCancelled ObjectState = "cancelled"
)

type JobState string

const (
	JobQueued    JobState = "queued"
	JobRunning   JobState = "running"
	JobYielded   JobState = "yielded"
	JobCompleted JobState = "completed"
	JobFailed    JobState = "failed"
	JobCancelled JobState = "cancelled"
	JobExpired   JobState = "expired"
)

type GPUPosture string

const (
	GPUNone     GPUPosture = "none"
	GPUOptional GPUPosture = "optional"
	GPURequired GPUPosture = "required"
)

// StagedObject is durable metadata for one Core-owned staged input or output.
// CapabilitySHA256 is a fingerprint of a bearer token; the token itself is
// never durable metadata. Filename is display metadata and never a host path.
type StagedObject struct {
	SchemaVersion    uint
	ID               string
	Kind             ObjectKind
	PluginID         string
	ActionID         string
	JobID            string
	Name             string
	CapabilitySHA256 string
	Filename         string
	MediaType        string
	SizeBytes        int64
	ContentSHA256    string
	State            ObjectState
	CreatedAt        time.Time
	ExpiresAt        time.Time
}

func (o StagedObject) Validate() error {
	if o.SchemaVersion != SchemaVersion || !validID(o.ID) || !validSlug(o.PluginID) ||
		!validSlug(o.ActionID) || !validID(o.JobID) || !validSlug(o.Name) ||
		!digestPattern.MatchString(o.CapabilitySHA256) || !validFilename(o.Filename) ||
		!validMediaType(o.MediaType) || o.SizeBytes <= 0 || o.SizeBytes > MaxStagedBytes ||
		!digestPattern.MatchString(o.ContentSHA256) || !slices.Contains(objectKinds(), o.Kind) ||
		!slices.Contains(objectStates(), o.State) || !validWindow(o.CreatedAt, o.ExpiresAt, MaxObjectTTL) ||
		(o.Kind == ObjectInput && o.State == ObjectConsumed) {
		return ErrInvalidRecord
	}
	return nil
}

// ResourceBudget is a ceiling, not a grant. A worker adapter separately
// admits resources and remains confined even when a value is non-zero.
type ResourceBudget struct {
	CPUUnits     int
	MemoryBytes  int64
	ScratchBytes int64
	WallTime     time.Duration
	GPU          GPUPosture
}

func (r ResourceBudget) Validate() error {
	if r.CPUUnits <= 0 || r.CPUUnits > MaxCPUUnits || r.MemoryBytes <= 0 || r.MemoryBytes > MaxMemoryBytes ||
		r.ScratchBytes <= 0 || r.ScratchBytes > MaxScratchBytes || r.WallTime <= 0 || r.WallTime > MaxWallTime ||
		!slices.Contains(gpuPostures(), r.GPU) {
		return ErrInvalidRecord
	}
	return nil
}

// Checkpoint is producer-owned opaque state. Core bounds and persists it but
// never interprets Data.
type Checkpoint struct {
	SchemaVersion uint
	FormatVersion uint
	JobID         string
	BindingSHA256 string
	Data          []byte
}

func (c Checkpoint) Validate() error {
	if c.SchemaVersion != SchemaVersion || c.FormatVersion == 0 || len(c.Data) == 0 || len(c.Data) > MaxCheckpointBytes {
		return ErrInvalidRecord
	}
	if !validID(c.JobID) || !digestPattern.MatchString(c.BindingSHA256) {
		return ErrInvalidRecord
	}
	return nil
}

// Job is the store-neutral durable producer record. Capability fields are
// fingerprints only. CausationSHA256 binds opaque lineage without persisting a
// reusable token in this record.
type Job struct {
	SchemaVersion           uint
	ID                      string
	PluginID                string
	ActionID                string
	Kind                    string
	InputIDs                []string
	PublicationSinkSHA256   string
	CausationSHA256         string
	PlanSHA256              string
	ProviderRevisionSHA256  string
	InvocationBindingSHA256 string
	State                   JobState
	Resources               ResourceBudget
	// Checkpoint is source-sensitive: callers must never log it and must retain,
	// encrypt and exclude it from backups on the same plane as staged source.
	Checkpoint *Checkpoint
	CreatedAt  time.Time
	ExpiresAt  time.Time
}

func (j Job) Validate() error {
	if j.validateBase() != nil || !digestPattern.MatchString(j.InvocationBindingSHA256) {
		return ErrInvalidRecord
	}
	if j.Checkpoint != nil {
		if j.Checkpoint.Validate() != nil || j.Checkpoint.JobID != j.ID || j.Checkpoint.BindingSHA256 != j.InvocationBindingSHA256 {
			return ErrInvalidRecord
		}
	}
	return nil
}

func (j Job) validateBase() error {
	if j.SchemaVersion != SchemaVersion || !validID(j.ID) || !validSlug(j.PluginID) || !validSlug(j.ActionID) ||
		!validSlug(j.Kind) || len(j.InputIDs) == 0 || len(j.InputIDs) > MaxJobInputs ||
		!uniqueIDs(j.InputIDs) || !digestPattern.MatchString(j.PublicationSinkSHA256) ||
		!digestPattern.MatchString(j.CausationSHA256) || !digestPattern.MatchString(j.PlanSHA256) ||
		!digestPattern.MatchString(j.ProviderRevisionSHA256) || !slices.Contains(jobStates(), j.State) ||
		!validWindow(j.CreatedAt, j.ExpiresAt, MaxJobTTL) || j.Resources.Validate() != nil {
		return ErrInvalidRecord
	}
	return nil
}

// PublicationIntent binds an available artifact to its job and stable commit
// key. It deliberately contains no bearer capability and is safe to persist.
type PublicationIntent struct {
	SchemaVersion uint
	JobID         string
	ArtifactID    string
	CommitKey     string
}

func (p PublicationIntent) Validate() error {
	if p.SchemaVersion != SchemaVersion || !validID(p.JobID) || !validID(p.ArtifactID) || !digestPattern.MatchString(p.CommitKey) {
		return ErrInvalidRecord
	}
	return nil
}

func validSlug(value string) bool {
	return len(value) <= MaxIdentifierBytes && slugPattern.MatchString(value)
}

func validID(value string) bool {
	return validSlug(value)
}

func validFilename(value string) bool {
	if !validText(value, MaxFilenameBytes) || value == "." || value == ".." ||
		strings.Contains(value, "..") || strings.ContainsAny(value, `/\\`) || strings.Contains(value, "://") {
		return false
	}
	return true
}

func validMediaType(value string) bool {
	if !validText(value, MaxMediaTypeBytes) || value != strings.ToLower(value) || strings.Contains(value, ";") {
		return false
	}
	parsed, params, err := mime.ParseMediaType(value)
	return err == nil && len(params) == 0 && parsed == value && strings.Contains(parsed, "/")
}

func validText(value string, max int) bool {
	if value == "" || len(value) > max || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validWindow(createdAt, expiresAt time.Time, maxTTL time.Duration) bool {
	if createdAt.IsZero() || expiresAt.IsZero() || createdAt.Location() != time.UTC || expiresAt.Location() != time.UTC ||
		!expiresAt.After(createdAt) {
		return false
	}
	ttl := expiresAt.Sub(createdAt)
	return ttl > 0 && ttl <= maxTTL
}

func uniqueIDs(values []string) bool {
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if !validID(value) {
			return false
		}
		if _, ok := seen[value]; ok {
			return false
		}
		seen[value] = struct{}{}
	}
	return true
}

func objectKinds() []ObjectKind { return []ObjectKind{ObjectInput, ObjectArtifact} }
func objectStates() []ObjectState {
	return []ObjectState{ObjectAvailable, ObjectConsumed, ObjectExpired, ObjectCancelled}
}
func jobStates() []JobState {
	return []JobState{JobQueued, JobRunning, JobYielded, JobCompleted, JobFailed, JobCancelled, JobExpired}
}
func gpuPostures() []GPUPosture { return []GPUPosture{GPUNone, GPUOptional, GPURequired} }
