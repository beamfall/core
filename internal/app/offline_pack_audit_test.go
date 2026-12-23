package app

import (
	"context"
	"testing"

	"github.com/beamfall/core/internal/observability"
	"github.com/beamfall/core/internal/offlinepack"
)

type captureAudit struct{ got []observability.AuditRecord }

func (c *captureAudit) RecordAudit(_ context.Context, r observability.AuditRecord) error {
	c.got = append(c.got, r)
	return nil
}

func TestOfflinePackAuditRecorderForwardsToTheCentralRecorder(t *testing.T) {
	capture := &captureAudit{}
	var recorder offlinepack.AuditRecorder = offlinePackAuditRecorder{recorder: capture}
	err := recorder.RecordAudit(context.Background(), offlinepack.AuditRecord{
		Actor:     offlinepack.AuditActor{Authenticated: true, SessionID: "s1", DeviceID: "d1", ProfileID: "p1", APITokenID: "t1", APIKeyID: "k1"},
		Operation: "http:GET /api/pack/key/", Outcome: offlinepack.AuditRefused, PackID: "pack-1",
	})
	if err != nil || len(capture.got) != 1 {
		t.Fatalf("RecordAudit = %v, %d records", err, len(capture.got))
	}
	got := capture.got[0]
	if got.Operation != "http:GET /api/pack/key/pack-1" || got.Outcome != observability.AuditRefused ||
		!got.Actor.Authenticated || got.Actor.SessionID != "s1" || got.Actor.DeviceID != "d1" ||
		got.Actor.ProfileID != "p1" || got.Actor.APITokenID != "t1" || got.Actor.APIKeyID != "k1" {
		t.Fatalf("forwarded record = %+v", got)
	}
}
