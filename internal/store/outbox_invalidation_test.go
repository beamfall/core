package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// TestAppendInvalidationEvent covers PANEL-17: the server-initiated cache
// invalidation primitive writes a content-free, Profile-scoped outbox row and
// validates its inputs.
func TestAppendInvalidationEvent(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()

	if err := st.AppendInvalidationEvent(ctx, InvalidationPayload{
		ProfileID: "profile-default",
		Reason:    InvalidationReasonAccessChanged,
	}, time.Unix(0, 0).UTC()); err != nil {
		t.Fatalf("append: %v", err)
	}

	events, err := st.ReadEventOutbox(ctx, 0, 1000)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var found *OutboxEvent
	for i := range events {
		if events[i].Kind == InvalidationKind {
			found = &events[i]
			break
		}
	}
	if found == nil {
		t.Fatal("invalidation event not found in the outbox")
	}
	if found.AggregateType != OutboxAggregateInvalidation || found.AggregateID != "profile-default" {
		t.Fatalf("wrong aggregate: type=%q id=%q", found.AggregateType, found.AggregateID)
	}
	var payload InvalidationPayload
	if err := json.Unmarshal(found.Payload, &payload); err != nil {
		t.Fatalf("payload: %v", err)
	}
	if payload.ProfileID != "profile-default" || payload.Reason != InvalidationReasonAccessChanged {
		t.Fatalf("payload mismatch: %+v", payload)
	}
}

// TestAppendInvalidationEventValidation asserts the required-field + closed-vocab
// guards: a missing Profile and an unknown Reason both fail rather than writing a
// malformed (over-deliverable / off-vocabulary) outbox row.
func TestAppendInvalidationEventValidation(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	if err := st.AppendInvalidationEvent(ctx, InvalidationPayload{Reason: InvalidationReasonAccessChanged}, time.Unix(0, 0).UTC()); err == nil {
		t.Fatal("expected error for missing Profile")
	}
	if err := st.AppendInvalidationEvent(ctx, InvalidationPayload{ProfileID: "profile-default", Reason: "bogus"}, time.Unix(0, 0).UTC()); err == nil {
		t.Fatal("expected error for unknown reason")
	}
}

func readInvalidationEventsAfter(t *testing.T, st *Store, afterSeq int64) []OutboxEvent {
	t.Helper()
	events, err := st.ReadEventOutbox(context.Background(), afterSeq, 1000)
	if err != nil {
		t.Fatalf("read outbox: %v", err)
	}
	var out []OutboxEvent
	for _, ev := range events {
		if ev.Kind == InvalidationKind {
			out = append(out, ev)
		}
	}
	return out
}

func lastOutboxSeq(t *testing.T, st *Store) int64 {
	t.Helper()
	events, err := st.ReadEventOutbox(context.Background(), 0, 1000)
	if err != nil {
		t.Fatalf("read outbox: %v", err)
	}
	if len(events) == 0 {
		return 0
	}
	return events[len(events)-1].Seq
}

func readNotificationEventsAfter(t *testing.T, st *Store, afterSeq int64) []OutboxEvent {
	t.Helper()
	events, err := st.ReadEventOutbox(context.Background(), afterSeq, 1000)
	if err != nil {
		t.Fatalf("read outbox: %v", err)
	}
	var out []OutboxEvent
	for _, ev := range events {
		if ev.Kind == InvalidationKind {
			// Native clients purge OS caches on every client.invalidate, so the
			// notification path must never emit one.
			t.Fatalf("notification path emitted client.invalidate: %+v", ev)
		}
		if ev.Kind == NotificationEventKind {
			out = append(out, ev)
		}
	}
	return out
}

func TestCreateNotificationEmitsNotificationEventAndDeduplicates(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()

	afterSeq := lastOutboxSeq(t, st)
	if err := st.CreateNotification(ctx, Notification{
		ID:                 "notif-1",
		RecipientProfileID: "profile-default",
		Kind:               NotificationSystem,
		Title:              "Hello",
	}); err != nil {
		t.Fatalf("CreateNotification: %v", err)
	}

	got := readNotificationEventsAfter(t, st, afterSeq)
	if len(got) != 1 {
		t.Fatalf("CreateNotification emitted %d notification events, want 1", len(got))
	}
	if got[0].AggregateType != OutboxAggregateNotification || got[0].AggregateID != "profile-default" {
		t.Fatalf("wrong aggregate: type=%q id=%q", got[0].AggregateType, got[0].AggregateID)
	}
	var payload NotificationEventPayload
	if err := json.Unmarshal(got[0].Payload, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload.ProfileID != "profile-default" {
		t.Fatalf("payload = %+v, want profile-default", payload)
	}

	// CreateRequestNotification emits on insert, and appends no second event on deduplication.
	afterSeq = lastOutboxSeq(t, st)
	reqNote := Notification{
		RecipientProfileID: "profile-default",
		Kind:               NotificationExtensionRequest,
		Title:              "More time?",
		Ref:                "req-dedup-1",
	}
	id1, err := st.CreateRequestNotification(ctx, reqNote, "legacy-dedup-1")
	if err != nil || id1 == "" {
		t.Fatalf("first CreateRequestNotification = %q, %v", id1, err)
	}
	id2, err := st.CreateRequestNotification(ctx, reqNote, "legacy-dedup-1")
	if err != nil || id2 != "" {
		t.Fatalf("duplicate CreateRequestNotification = %q, %v; want empty ID", id2, err)
	}

	got = readNotificationEventsAfter(t, st, afterSeq)
	if len(got) != 1 {
		t.Fatalf("CreateRequestNotification + duplicate emitted %d notification events, want 1", len(got))
	}
	if got[0].AggregateType != OutboxAggregateNotification || got[0].AggregateID != "profile-default" {
		t.Fatalf("wrong aggregate: type=%q id=%q", got[0].AggregateType, got[0].AggregateID)
	}
	payload = NotificationEventPayload{}
	if err := json.Unmarshal(got[0].Payload, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload.ProfileID != "profile-default" {
		t.Fatalf("payload = %+v, want profile-default", payload)
	}
}

func TestSubscriptionNotificationEmitsNotificationEvent(t *testing.T) {
	t.Parallel()
	st, sub, now := catalogueFixture(t)
	ctx := context.Background()
	const recipient ProfileID = "profile-default"

	if err := st.SetFollow(ctx, recipient, sub.ID, true, now); err != nil {
		t.Fatalf("SetFollow: %v", err)
	}
	if err := st.SetFollowNotifications(ctx, recipient, sub.ID, true); err != nil {
		t.Fatalf("SetFollowNotifications: %v", err)
	}
	if err := st.SetSubscriptionNotificationSettings(ctx, recipient, SubscriptionNotificationSettings{Enabled: true}); err != nil {
		t.Fatalf("SetSubscriptionNotificationSettings: %v", err)
	}
	// Mark an initial poll complete so subsequent minted entries produce notifications.
	firstPoll := now.Add(time.Minute)
	if err := st.RecordSubscriptionPollSuccess(ctx, sub, "", "", firstPoll, firstPoll.Add(time.Hour)); err != nil {
		t.Fatalf("RecordSubscriptionPollSuccess: %v", err)
	}

	afterSeq := lastOutboxSeq(t, st)
	entry1Time := now.Add(2 * time.Minute)
	pushes, err := st.UpsertPolledSubscriptionCatalog(ctx, sub.ID, []FeedCatalogEntry{{
		GUID:            "sub-notif-1",
		Title:           "Fresh Entry",
		PublishedAt:     entry1Time,
		DurationSeconds: 600,
		EnclosureURL:    "https://cdn.example.com/1.mp3",
		EnclosureType:   "audio/mpeg",
		EnclosureLength: 1000,
		Position:        0,
		FeedTitle:       "Catalogue Feed",
	}}, entry1Time, nil, nil)
	if err != nil {
		t.Fatalf("UpsertPolledSubscriptionCatalog: %v", err)
	}
	if len(pushes) != 1 {
		t.Fatalf("pushes = %d, want 1", len(pushes))
	}

	got := readNotificationEventsAfter(t, st, afterSeq)
	if len(got) != 1 {
		t.Fatalf("subscription notification emitted %d notification events, want 1", len(got))
	}
	if got[0].AggregateType != OutboxAggregateNotification || got[0].AggregateID != string(recipient) {
		t.Fatalf("wrong aggregate: type=%q id=%q", got[0].AggregateType, got[0].AggregateID)
	}
	var payload NotificationEventPayload
	if err := json.Unmarshal(got[0].Payload, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload.ProfileID != recipient {
		t.Fatalf("payload = %+v, want %v", payload, recipient)
	}

	// Quiet hours suppress push delivery, but still insert the inbox row and must emit invalidation.
	if err := st.SetSubscriptionNotificationSettings(ctx, recipient, SubscriptionNotificationSettings{
		Enabled:    true,
		QuietStart: "13:00",
		QuietEnd:   "15:00",
		TimeZone:   "UTC",
	}); err != nil {
		t.Fatalf("SetSubscriptionNotificationSettings quiet: %v", err)
	}
	afterSeq = lastOutboxSeq(t, st)
	quietTime := time.Date(2026, 11, 20, 14, 0, 0, 0, time.UTC)
	pushes, err = st.UpsertPolledSubscriptionCatalog(ctx, sub.ID, []FeedCatalogEntry{{
		GUID:            "sub-notif-2",
		Title:           "Quiet Entry",
		PublishedAt:     quietTime,
		DurationSeconds: 600,
		EnclosureURL:    "https://cdn.example.com/2.mp3",
		EnclosureType:   "audio/mpeg",
		EnclosureLength: 1000,
		Position:        0,
		FeedTitle:       "Catalogue Feed",
	}}, quietTime, nil, nil)
	if err != nil {
		t.Fatalf("UpsertPolledSubscriptionCatalog quiet: %v", err)
	}
	if len(pushes) != 0 {
		t.Fatalf("quiet-hours pushes = %d, want 0", len(pushes))
	}

	got = readNotificationEventsAfter(t, st, afterSeq)
	if len(got) != 1 {
		t.Fatalf("quiet-hours subscription notification emitted %d notification events, want 1", len(got))
	}
	payload = NotificationEventPayload{}
	if err := json.Unmarshal(got[0].Payload, &payload); err != nil {
		t.Fatalf("unmarshal quiet payload: %v", err)
	}
	if payload.ProfileID != recipient {
		t.Fatalf("quiet payload = %+v, want %v", payload, recipient)
	}
}
