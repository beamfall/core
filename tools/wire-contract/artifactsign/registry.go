package artifactsign

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Boundary is the subset of a contracts/registry.json row this package
// reads.
type Boundary struct {
	Boundary              string      `json:"boundary"`
	Producer              string      `json:"producer"`
	Artifact              string      `json:"artifact"`
	ArtifactSHA256        string      `json:"artifactSHA256"`
	Version               string      `json:"version"`
	ActiveArtifactVersion string      `json:"activeArtifactVersion"`
	ReleaseSigning        *SigningKey `json:"releaseSigning,omitempty"`
}

// EnvelopePath is the repository-relative path of the boundary's detached
// signature envelope, or "" when the artifact is not a single file and so
// cannot carry one.
func (b Boundary) EnvelopePath() string {
	if !b.singleFile() {
		return ""
	}
	return b.Artifact + EnvelopeSuffix
}

// singleFile reports whether the artifact names one file, the only shape a
// detached signature over "the artifact bytes" can cover. Some rows carry a
// "+"-joined list, a directory or prose instead of a path.
func (b Boundary) singleFile() bool {
	return b.Artifact != "" && !strings.ContainsAny(b.Artifact, " \t+") && !strings.HasSuffix(b.Artifact, "/")
}

// DecodeRegistry returns the boundary rows of a contracts/registry.json.
func DecodeRegistry(encoded []byte) ([]Boundary, error) {
	var registry struct {
		Boundaries []Boundary `json:"boundaries"`
	}
	if err := json.Unmarshal(encoded, &registry); err != nil {
		return nil, fmt.Errorf("decode contract registry: %w", err)
	}
	return registry.Boundaries, nil
}

// FindBoundary returns the named row.
func FindBoundary(rows []Boundary, name string) (Boundary, error) {
	for _, row := range rows {
		if row.Boundary == name {
			return row, nil
		}
	}
	return Boundary{}, fmt.Errorf("%s boundary missing from contract registry", name)
}
