// Package exportv1 implements validation and deterministic writing for
// Beamfall Export Format v1.0.0 packages defined under contracts/export/v1.
//
// This package is a pure standard-library leaf with zero internal dependencies.
package exportv1

import (
	"embed"
	"encoding/json"
	"fmt"
	"strings"
)

// Format constants for Beamfall Export Format v1.0.0.
const (
	FormatName         = "beamfall-export"
	FormatVersion      = "1.0.0"
	ManifestSchemaPath = "schema/manifest.schema.json"
	RecordSchemaPath   = "schema/record.schema.json"
)

// Entity class constants in canonical export order.
const (
	ClassLibrary        = "library"
	ClassProfile        = "profile"
	ClassProfilePolicy  = "profilePolicy"
	ClassMedia          = "media"
	ClassEntity         = "entity"
	ClassMetadataEdit   = "metadataEdit"
	ClassDisposition    = "disposition"
	ClassTag            = "tag"
	ClassTagAssignment  = "tagAssignment"
	ClassCollection     = "collection"
	ClassCollectionItem = "collectionItem"
	ClassMarker         = "marker"
	ClassWatchState     = "watchState"
	ClassFieldLock      = "fieldLock"
	ClassObjectHistory  = "objectHistory"
)

// Permanent exclusion category constants required by the v1 specification.
const (
	ExclusionDeviceBoundSecrets     = "device-bound-secrets"
	ExclusionFaceBiometricTemplates = "face-biometric-templates"
)

// Media protection constants.
const (
	ProtectionPlaintext = "plaintext"
	ProtectionEncrypted = "encrypted"
)

//go:embed schemas/manifest.schema.json schemas/record.schema.json
var embeddedSchemas embed.FS

var canonicalClasses = []string{
	ClassLibrary,
	ClassProfile,
	ClassProfilePolicy,
	ClassMedia,
	ClassEntity,
	ClassMetadataEdit,
	ClassDisposition,
	ClassTag,
	ClassTagAssignment,
	ClassCollection,
	ClassCollectionItem,
	ClassMarker,
	ClassWatchState,
	ClassFieldLock,
	ClassObjectHistory,
}

var classOrderIndex = func() map[string]int {
	m := make(map[string]int, len(canonicalClasses))
	for i, c := range canonicalClasses {
		m[c] = i
	}
	return m
}()

var classToRelPath = map[string]string{
	ClassLibrary:        "records/library.jsonl",
	ClassProfile:        "records/profile.jsonl",
	ClassProfilePolicy:  "records/profile-policy.jsonl",
	ClassMedia:          "records/media.jsonl",
	ClassEntity:         "records/entity.jsonl",
	ClassMetadataEdit:   "records/metadata-edit.jsonl",
	ClassDisposition:    "records/disposition.jsonl",
	ClassTag:            "records/tag.jsonl",
	ClassTagAssignment:  "records/tag-assignment.jsonl",
	ClassCollection:     "records/collection.jsonl",
	ClassCollectionItem: "records/collection-item.jsonl",
	ClassMarker:         "records/marker.jsonl",
	ClassWatchState:     "records/watch-state.jsonl",
	ClassFieldLock:      "records/field-lock.jsonl",
	ClassObjectHistory:  "records/object-history.jsonl",
}

// EntityClasses returns a copy of the canonical 15 export entity classes in table order.
func EntityClasses() []string {
	out := make([]string, len(canonicalClasses))
	copy(out, canonicalClasses)
	return out
}

// IsValidClass reports whether class is one of the 15 Beamfall Export Format v1 entity classes.
func IsValidClass(class string) bool {
	_, ok := classOrderIndex[class]
	return ok
}

// CanonicalDataFilePath returns the deterministic package-relative JSONL path for class.
func CanonicalDataFilePath(class string) (string, error) {
	p, ok := classToRelPath[class]
	if !ok {
		return "", fmt.Errorf("exportv1: unknown entity class %q", class)
	}
	return p, nil
}

// EmbeddedSchemas returns the immutable canonical v1.0.0 manifest and record schema JSON bytes.
func EmbeddedSchemas() (manifestSchema, recordSchema []byte, err error) {
	manifestSchema, err = embeddedSchemas.ReadFile("schemas/manifest.schema.json")
	if err != nil {
		return nil, nil, fmt.Errorf("exportv1: read embedded manifest schema: %w", err)
	}
	recordSchema, err = embeddedSchemas.ReadFile("schemas/record.schema.json")
	if err != nil {
		return nil, nil, fmt.Errorf("exportv1: read embedded record schema: %w", err)
	}
	return manifestSchema, recordSchema, nil
}

// DefaultPermanentExclusions returns the two mandatory permanent exclusions sorted by category.
func DefaultPermanentExclusions() []Exclusion {
	return []Exclusion{
		{
			Category:  ExclusionDeviceBoundSecrets,
			Reason:    "Authentication credentials, signing material, device-bound keys, and non-exportable secret key bytes are excluded by design.",
			Permanent: true,
		},
		{
			Category:  ExclusionFaceBiometricTemplates,
			Reason:    "Face embeddings and face-recognition templates are permanently non-portable by ADR-0179.",
			Permanent: true,
		},
	}
}

// Generator identifies the software that created the export package.
type Generator struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// DataFile describes one class JSON Lines file declared in manifest.json.
type DataFile struct {
	Class        string `json:"class"`
	Path         string `json:"path"`
	RecordSchema string `json:"recordSchema"`
	RecordCount  int    `json:"recordCount"`
	ByteLength   int64  `json:"byteLength"`
	SHA256       string `json:"sha256"`
}

// MediaObject describes one packaged media blob under media/.
type MediaObject struct {
	MediaID    string `json:"mediaID"`
	Path       string `json:"path"`
	ByteLength int64  `json:"byteLength"`
	SHA256     string `json:"sha256"`
	Protection string `json:"protection"`
}

// Exclusion records an intentional non-portable state category in manifest.json.
type Exclusion struct {
	Category  string `json:"category"`
	Reason    string `json:"reason"`
	Permanent bool   `json:"permanent"`
}

// Manifest represents manifest.json at the package root.
type Manifest struct {
	Format                              string        `json:"format"`
	FormatVersion                       string        `json:"formatVersion"`
	ExportID                            string        `json:"exportID"`
	CreatedAt                           string        `json:"createdAt"`
	Generator                           Generator     `json:"generator"`
	HouseholdDataDisclosureAcknowledged bool          `json:"householdDataDisclosureAcknowledged"`
	DataFiles                           []DataFile    `json:"dataFiles"`
	MediaObjects                        []MediaObject `json:"mediaObjects"`
	Exclusions                          []Exclusion   `json:"exclusions"`
}

// Reference points to a portable record by class and opaque ID.
type Reference struct {
	Class string `json:"class"`
	ID    string `json:"id"`
}

// Record represents a single JSON object line inside records/<entity-class>.jsonl.
type Record struct {
	FormatVersion string          `json:"formatVersion"`
	Class         string          `json:"class"`
	ID            string          `json:"id"`
	UpdatedAt     string          `json:"updatedAt"`
	Payload       json.RawMessage `json:"payload"`
}

// LibraryPayload is the payload schema for class "library".
type LibraryPayload struct {
	Title         string         `json:"title"`
	PluginID      *string        `json:"pluginID"`
	Restricted    bool           `json:"restricted"`
	Configuration map[string]any `json:"configuration"`
}

// ProfilePayload is the payload schema for class "profile".
type ProfilePayload struct {
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	LibraryIDs []string `json:"libraryIDs"`
}

// ProfilePolicyPayload is the payload schema for class "profilePolicy".
type ProfilePolicyPayload struct {
	ProfileID     string         `json:"profileID"`
	Configuration map[string]any `json:"configuration"`
}

// MediaObjectRef links a media record to a packaged file under media/.
type MediaObjectRef struct {
	Path string `json:"path"`
}

// MediaPayload is the payload schema for class "media".
type MediaPayload struct {
	LibraryID string           `json:"libraryID"`
	Title     string           `json:"title"`
	Fields    map[string]any   `json:"fields"`
	Relations []map[string]any `json:"relations"`
	Objects   []MediaObjectRef `json:"objects"`
}

// EntityPayload is the payload schema for class "entity".
type EntityPayload struct {
	LibraryID string           `json:"libraryID"`
	Kind      string           `json:"kind"`
	Title     string           `json:"title"`
	Fields    map[string]any   `json:"fields"`
	Relations []map[string]any `json:"relations"`
}

// MetadataEditPayload is the payload schema for class "metadataEdit".
type MetadataEditPayload struct {
	Target    Reference `json:"target"`
	Field     string    `json:"field"`
	Value     any       `json:"value"`
	ProfileID *string   `json:"profileID"`
}

// DispositionPayload is the payload schema for class "disposition".
type DispositionPayload struct {
	Target    Reference `json:"target"`
	ProfileID *string   `json:"profileID"`
	Value     string    `json:"value"`
}

// TagPayload is the payload schema for class "tag".
type TagPayload struct {
	Name        string  `json:"name"`
	ParentTagID *string `json:"parentTagID"`
}

// TagAssignmentPayload is the payload schema for class "tagAssignment".
type TagAssignmentPayload struct {
	TagID  string    `json:"tagID"`
	Target Reference `json:"target"`
}

// CollectionPayload is the payload schema for class "collection".
type CollectionPayload struct {
	LibraryID          string  `json:"libraryID"`
	Name               string  `json:"name"`
	ParentCollectionID *string `json:"parentCollectionID"`
	SortOrder          int64   `json:"sortOrder"`
}

// CollectionItemPayload is the payload schema for class "collectionItem".
type CollectionItemPayload struct {
	CollectionID string    `json:"collectionID"`
	Target       Reference `json:"target"`
	SortOrder    int64     `json:"sortOrder"`
}

// MarkerPayload is the payload schema for class "marker".
type MarkerPayload struct {
	MediaID      string   `json:"mediaID"`
	Title        string   `json:"title"`
	StartSeconds float64  `json:"startSeconds"`
	EndSeconds   *float64 `json:"endSeconds"`
	SegmentKind  *string  `json:"segmentKind"`
}

// WatchStatePayload is the payload schema for class "watchState".
type WatchStatePayload struct {
	ProfileID       string   `json:"profileID"`
	MediaID         string   `json:"mediaID"`
	PositionSeconds float64  `json:"positionSeconds"`
	DurationSeconds float64  `json:"durationSeconds"`
	Watched         bool     `json:"watched"`
	Rating          *float64 `json:"rating"`
	PlayCount       int64    `json:"playCount"`
}

// FieldLockPayload is the payload schema for class "fieldLock".
type FieldLockPayload struct {
	Target    Reference `json:"target"`
	Field     string    `json:"field"`
	Locked    bool      `json:"locked"`
	ProfileID *string   `json:"profileID"`
}

// ObjectHistoryPayload is the payload schema for class "objectHistory".
type ObjectHistoryPayload struct {
	Target         Reference      `json:"target"`
	ActorProfileID *string        `json:"actorProfileID"`
	Kind           string         `json:"kind"`
	OccurredAt     string         `json:"occurredAt"`
	Before         map[string]any `json:"before"`
	After          map[string]any `json:"after"`
}

// MediaBlob pairs a media object declaration with its raw payload bytes for WritePackage.
type MediaBlob struct {
	MediaID    string
	Path       string
	Protection string
	Content    []byte
}

// Package holds all inputs required to deterministically write a complete v1.0.0 export directory.
type Package struct {
	ExportID                            string
	CreatedAt                           string
	Generator                           Generator
	HouseholdDataDisclosureAcknowledged bool
	Exclusions                          []Exclusion
	Records                             []Record
	MediaBlobs                          []MediaBlob
}

// ValidatedPackage is returned by ValidatePackage upon full structural, digest, and referential verification.
type ValidatedPackage struct {
	Manifest       Manifest
	Records        []Record
	RecordsByClass map[string][]Record
}

func normalizeExclusionToken(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}
