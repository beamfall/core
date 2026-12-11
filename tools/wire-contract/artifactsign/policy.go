package artifactsign

import "fmt"

// Status is the merge-gate outcome for one boundary.
type Status string

const (
	// StatusUnsigned: no key recorded and no envelope present. The boundary
	// has never been release-signed, so the gate skips it.
	StatusUnsigned Status = "unsigned"
	// StatusVerified: the envelope verified against the recorded key.
	StatusVerified Status = "verified"
)

// CheckBoundary applies the key-free merge-gate policy. envelope is nil when
// no envelope file exists.
//
// Publication is the commit that records a releaseSigning key on the row
// together with the first envelope. From then on a signature is REQUIRED:
// a missing envelope, an envelope with no recorded key, or one that does not
// verify all fail. A corpus regenerated after publication therefore stays
// red until the operator signs the new bytes, which is the point.
func CheckBoundary(row Boundary, artifact, envelope []byte) (Status, error) {
	if row.ReleaseSigning != nil && !row.singleFile() {
		return "", fmt.Errorf("%s: release signing needs a single-file artifact, got %q", row.Boundary, row.Artifact)
	}
	switch {
	case row.ReleaseSigning == nil && envelope == nil:
		return StatusUnsigned, nil
	case row.ReleaseSigning == nil:
		return "", fmt.Errorf("%s: %s exists but the registry row records no releaseSigning key", row.Boundary, row.EnvelopePath())
	case envelope == nil:
		return "", fmt.Errorf("%s: registry records release key %s but %s is missing; signing is required once published", row.Boundary, row.ReleaseSigning.KeyID, row.EnvelopePath())
	}
	if err := VerifyPublication(row, artifact, envelope, nil); err != nil {
		return "", err
	}
	return StatusVerified, nil
}
