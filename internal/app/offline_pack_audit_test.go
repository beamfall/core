package app

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/beamfall/core/internal/observability"
	"github.com/beamfall/core/internal/offlinepack"
)

func TestOfflinePackAuditEventTimeReachesSink(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, nil))
	recorder := offlinePackAuditRecorder{recorder: observability.NewAuditLogger(logger)}
	at := time.Unix(1000, 123).UTC()
	if err := recorder.RecordAudit(t.Context(), offlinepack.AuditRecord{At: at}); err != nil {
		t.Fatal(err)
	}
	var event struct {
		Time time.Time `json:"time"`
	}
	if err := json.Unmarshal(output.Bytes(), &event); err != nil || !event.Time.Equal(at) {
		t.Fatalf("audit time = %v, want %v: %v", event.Time, at, err)
	}
}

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
