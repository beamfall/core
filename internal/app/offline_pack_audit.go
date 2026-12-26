package app

import (
	"context"

	"github.com/beamfall/core/internal/observability"
	"github.com/beamfall/core/internal/offlinepack"
)

// offlinePackAuditRecorder adapts the server's central audit recorder to the
// consumer-side seam internal/offlinepack declares, so the pack key route's
// mandatory audit record reaches the same sink as every other privileged
// operation (CORE-5052). observability has no pack field, so the pack ID is
// carried on the operation name, which ends at the route's path prefix.
type offlinePackAuditRecorder struct {
	recorder observability.AuditRecorder
}

func (a offlinePackAuditRecorder) RecordAudit(ctx context.Context, record offlinepack.AuditRecord) error {
	return a.recorder.RecordAudit(ctx, observability.AuditRecord{
		Actor: observability.AuditActor{
			Authenticated: record.Actor.Authenticated,
			SessionID:     record.Actor.SessionID,
			DeviceID:      record.Actor.DeviceID,
			ProfileID:     record.Actor.ProfileID,
			APITokenID:    record.Actor.APITokenID,
			APIKeyID:      record.Actor.APIKeyID,
		},
		Operation: record.Operation + record.PackID,
		Outcome:   observability.AuditOutcome(record.Outcome),
		At:        record.At,
	})
}
