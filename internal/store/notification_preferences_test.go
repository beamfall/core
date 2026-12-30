package store

import (
	"errors"
	"testing"
)

func TestNotificationPreferencesDefaultToCurrentDelivery(t *testing.T) {
	t.Parallel()
	st := openDemoSeeded(t)
	ctx := t.Context()
	prefs, err := st.NotificationPreferences(ctx, "profile-demo-default")
	if err != nil {
		t.Fatal(err)
	}
	if len(prefs) != len(NotificationPreferenceKinds()) {
		t.Fatalf("matrix has %d kinds, want %d", len(prefs), len(NotificationPreferenceKinds()))
	}
	for _, p := range prefs {
		if !p.Inbox || !p.Push {
			t.Fatalf("default preference %+v, want inbox and push on", p)
		}
	}
	id, err := st.CreateRequestNotification(ctx, Notification{
		RecipientProfileID: "profile-demo-default", Kind: NotificationAccessRequest, Title: "Access", Ref: "req-default",
	}, "")
	if err != nil || id == "" {
		t.Fatalf("default request notification id=%q, err=%v, want a push ID", id, err)
	}
}

func TestNotificationPreferencesGateInboxAndPush(t *testing.T) {
	t.Parallel()
	st := openDemoSeeded(t)
	ctx := t.Context()
	const adult, other = ProfileID("profile-demo-default"), ProfileID("profile-demo-managed")
	set := func(p NotificationPreference) {
		t.Helper()
		if err := st.SetNotificationPreference(ctx, adult, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetNotificationPreference(ctx, adult, NotificationPreference{Kind: "no-such-kind"}); !errors.Is(err, ErrUnknownNotificationKind) {
		t.Fatalf("unknown kind err=%v", err)
	}

	set(NotificationPreference{Kind: NotificationAccessRequest, Inbox: true, Push: false})
	id, err := st.CreateRequestNotification(ctx, Notification{
		RecipientProfileID: adult, Kind: NotificationAccessRequest, Title: "Access", Ref: "req-1",
	}, "")
	if err != nil || id != "" {
		t.Fatalf("push-off request id=%q, err=%v, want no push", id, err)
	}
	rows, err := st.ListNotifications(ctx, adult, LibraryFilter{}, false, 10)
	if err != nil || len(rows) != 1 || rows[0].Ref != "req-1" {
		t.Fatalf("push-off inbox=%+v, err=%v, want the request", rows, err)
	}

	// Inbox off turns push off too.
	set(NotificationPreference{Kind: NotificationWatchPartyInvite, Inbox: false, Push: true})
	for _, recipient := range []ProfileID{adult, other} {
		if err := st.CreateNotification(ctx, Notification{
			ID: "invite-" + string(recipient), RecipientProfileID: recipient, Kind: NotificationWatchPartyInvite, Title: "Invite", Ref: "party",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok, err := st.NotificationByID(ctx, "invite-"+string(adult), adult, LibraryFilter{}); ok || err != nil {
		t.Fatalf("inbox-off invite written: ok=%v, err=%v", ok, err)
	}
	if _, ok, err := st.NotificationByID(ctx, "invite-"+string(other), other, LibraryFilter{}); !ok || err != nil {
		t.Fatalf("another Profile's invite missing: ok=%v, err=%v", ok, err)
	}

	prefs, err := st.NotificationPreferences(ctx, adult)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range prefs {
		switch p.Kind {
		case NotificationAccessRequest:
			if !p.Inbox || p.Push {
				t.Fatalf("access-request preference %+v", p)
			}
		case NotificationWatchPartyInvite:
			if p.Inbox || p.Push {
				t.Fatalf("watch-party-invite preference %+v, want both off", p)
			}
		default:
			if !p.Inbox || !p.Push {
				t.Fatalf("untouched preference %+v", p)
			}
		}
	}
	otherPrefs, err := st.NotificationPreferences(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range otherPrefs {
		if !p.Inbox || !p.Push {
			t.Fatalf("another Profile's preference changed: %+v", p)
		}
	}

	// Choosing the default again removes the row.
	set(NotificationPreference{Kind: NotificationAccessRequest, Inbox: true, Push: true})
	var count int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM notification_preference WHERE profile_id = ?`, adult).Scan(&count); err != nil || count != 1 {
		t.Fatalf("stored rows=%d, err=%v, want only the invite row", count, err)
	}
}
