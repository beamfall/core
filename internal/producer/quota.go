package producer

import "time"

const (
	MaxReservationBytes   = int64(8 * MaxStagedBytes)
	MaxReservationObjects = 8
	MaxReservationJobs    = 1
	MaxReservationTTL     = MaxJobTTL
)

type ReservationState string

const (
	ReservationHeld      ReservationState = "held"
	ReservationCommitted ReservationState = "committed"
	ReservationReleased  ReservationState = "released"
)

// QuotaReservation is a fenced durable reservation of byte, object and active
// job capacity. Server policy applies lower aggregate per-plugin limits before
// creating it. FenceSHA256 uses CapabilityReservation and Revision prevents a
// stale lifecycle writer from committing or releasing a newer lease.
type QuotaReservation struct {
	SchemaVersion uint
	ID            string
	PluginID      string
	JobID         string
	Bytes         int64
	Objects       int
	ActiveJobs    int
	FenceSHA256   string
	Revision      uint64
	State         ReservationState
	CreatedAt     time.Time
	ExpiresAt     time.Time
}

func (r QuotaReservation) Validate() error {
	if r.SchemaVersion != SchemaVersion || !validID(r.ID) || !validSlug(r.PluginID) || !validID(r.JobID) ||
		r.Bytes <= 0 || r.Bytes > MaxReservationBytes || r.Objects <= 0 || r.Objects > MaxReservationObjects ||
		r.ActiveJobs <= 0 || r.ActiveJobs > MaxReservationJobs || !digestPattern.MatchString(r.FenceSHA256) ||
		r.Revision == 0 || (r.State != ReservationHeld && r.State != ReservationCommitted && r.State != ReservationReleased) ||
		!validWindow(r.CreatedAt, r.ExpiresAt, MaxReservationTTL) {
		return ErrInvalidRecord
	}
	return nil
}

// TransitionReservation is fenced and idempotent. Retrying an already applied
// transition with its previous revision returns the same record. Any other
// stale revision or invalid forward transition fails closed.
func TransitionReservation(r QuotaReservation, next ReservationState, expectedRevision uint64, fence string) (QuotaReservation, error) {
	if r.Validate() != nil || CapabilityMatches(CapabilityReservation, fence, r.FenceSHA256) != nil {
		return QuotaReservation{}, ErrInvalidTransition
	}
	if r.State == next && r.Revision == expectedRevision+1 {
		return r, nil
	}
	if r.Revision != expectedRevision {
		return QuotaReservation{}, ErrInvalidTransition
	}
	if r.Revision == ^uint64(0) {
		return QuotaReservation{}, ErrInvalidTransition
	}
	allowed := (r.State == ReservationHeld && (next == ReservationCommitted || next == ReservationReleased)) ||
		(r.State == ReservationCommitted && next == ReservationReleased)
	if !allowed {
		return QuotaReservation{}, ErrInvalidTransition
	}
	r.State = next
	r.Revision++
	return r, nil
}
