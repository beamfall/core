package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/l10n"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// CORE-2102: the folder-check refusal is rendered in the request locale, and
// its code stays INVALID.
func TestLibraryRootRefusalIsLocalized(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	openManagerAdminSession(t, st)
	missing := filepath.Join(t.TempDir(), "missing")
	quoted := strings.ReplaceAll(missing, `\`, `\\`)
	body := `{"query":"mutation($title: String!, $roots: [String!]) { createLibrary(title: $title, roots: $roots) { id } }","variables":{"title":"Films","roots":["` + quoted + `"]}}`
	req := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewReader([]byte(body)))
	req = req.WithContext(l10n.WithLocale(req.Context(), "de"))
	authorizeManager(req)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var resp struct {
		Errors []graphError `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	want := "Den Ordner " + missing + " gibt es auf dem Server nicht."
	if len(resp.Errors) != 1 || resp.Errors[0].Message != want {
		t.Fatalf("errors = %#v, want message %q", resp.Errors, want)
	}
	if code := resp.Errors[0].Extensions.Code; code != ErrorCodeInvalid {
		t.Fatalf("code = %v, want %s", code, ErrorCodeInvalid)
	}
}

// The store's English refusal text and the source catalog must say the same
// thing, since logs and the source locale use the former.
func TestLibraryRootRefusalTextMatchesSourceCatalog(t *testing.T) {
	t.Parallel()
	for reason, key := range libraryRootKeys {
		err := localizeLibraryRootError(&store.LibraryRootError{Reason: reason, Path: "/media/x"})
		var le *l10n.Error
		if !errors.As(err, &le) {
			t.Fatalf("%s: not localized", reason)
		}
		if got, want := le.Localize(l10n.Source()), err.Error(); got != want {
			t.Errorf("%s (%s): catalog %q, store %q", reason, key, got, want)
		}
	}
}

// CORE-2102: inbox titles render in the request locale from the kind; a kind
// with no catalog entry keeps its stored title.
func TestNotificationTitlesAreLocalized(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	ctx := context.Background()
	for _, n := range []store.Notification{
		{ID: "l10n-invite", Kind: store.NotificationWatchPartyInvite, Title: storedNotificationTitle(store.NotificationWatchPartyInvite)},
		{ID: "l10n-seek", Kind: store.NotificationWatchPartyRequest, Title: storedNotificationTitle(store.NotificationWatchPartyRequest), Body: legacyParticipantFallback},
		{ID: "l10n-system", Kind: store.NotificationSystem, Title: "Server note"},
	} {
		n.RecipientProfileID = "profile-default"
		if err := st.CreateNotification(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewReader([]byte(`{"query":"{ notifications { id title body } }"}`)))
	req = req.WithContext(l10n.WithLocale(req.Context(), "fr"))
	authorizeViewer(req)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var resp notificationsResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v; body=%s", err, rec.Body.String())
	}
	got := map[string]NotificationInfo{}
	for _, n := range resp.Data.Notifications {
		got[n.ID] = n
	}
	if got["l10n-invite"].Title != "Invitation Watch Party" {
		t.Errorf("invite title = %q", got["l10n-invite"].Title)
	}
	if got["l10n-seek"].Title != "Demande de déplacement Watch Party" || got["l10n-seek"].Body != "Participant" {
		t.Errorf("seek = %+v", got["l10n-seek"])
	}
	if got["l10n-system"].Title != "Server note" {
		t.Errorf("system title = %q", got["l10n-system"].Title)
	}
}

func TestEveryCreatedNotificationKindHasATitle(t *testing.T) {
	t.Parallel()
	for _, kind := range []store.NotificationKind{
		store.NotificationAccessRequest,
		store.NotificationExtensionRequest,
		store.NotificationSubscriptionNew,

		store.NotificationWatchPartyInvite,
		store.NotificationWatchPartyRequest,
		store.NotificationItemReport,
	} {
		if _, ok := notificationTitleKeys[kind]; !ok {
			t.Errorf("notification kind %q has no title key", kind)
		}
	}
}

func TestSearchFeedsThrottleIsLocalized(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t)
	handler.SetFeedSearcher(feedSearchFunc(func(context.Context, string) ([]FeedSearchResult, error) {
		return nil, ErrFeedSearchThrottled
	}))
	body := `{"query":"{ searchFeeds(query:\"daily\") { feedURL } }"}`
	for locale, want := range map[string]string{
		"en": "Too many feed searches. Try again shortly.",
		"de": "Zu viele Feed-Suchen. Versuche es in Kürze erneut.",
		"es": "Demasiadas búsquedas de feeds. Inténtalo de nuevo en breve.",
		"fr": "Trop de recherches de flux. Réessayez dans un instant.",
		"pt": "Demasiadas pesquisas de feeds. Tente novamente dentro de instantes.",
	} {
		t.Run(locale, func(t *testing.T) {
			_, errs := post(t, handler, body, func(req *http.Request) {
				authorizeViewer(req)
				*req = *req.WithContext(l10n.WithLocale(req.Context(), locale))
			})
			if len(errs) != 1 || errs[0].Message != want || errs[0].Extensions.Code != ErrorCodeThrottled {
				t.Fatalf("errors = %+v, want THROTTLED with %q", errs, want)
			}
		})
	}
}

func TestSearchFeedsInvalidURLIsLocalized(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t)
	handler.SetFeedSearcher(feedSearchFunc(func(context.Context, string) ([]FeedSearchResult, error) {
		return nil, ErrFeedSearchInvalidURL
	}))
	body := `{"query":"{ searchFeeds(query:\"https:/example.org/feed?token=x\") { feedURL } }"}`
	for locale, want := range map[string]string{
		"en": "Enter a valid website URL.",
		"de": "Gib eine gültige Website-URL ein.",
		"es": "Introduce una URL de sitio web válida.",
		"fr": "Saisissez une URL de site web valide.",
		"pt": "Introduza um URL de site válido.",
	} {
		t.Run(locale, func(t *testing.T) {
			_, errs := post(t, handler, body, func(req *http.Request) {
				authorizeViewer(req)
				*req = *req.WithContext(l10n.WithLocale(req.Context(), locale))
			})
			if len(errs) != 1 || errs[0].Message != want || errs[0].Extensions.Code != ErrorCodeInvalid {
				t.Fatalf("errors = %+v, want INVALID with %q", errs, want)
			}
		})
	}
}

func TestSubscriptionNotificationQuietHoursErrorIsLocalized(t *testing.T) {
	t.Parallel()
	h := newTestHandler(t)
	body := `{"query":"mutation { setSubscriptionNotificationSettings(enabled: true, quietStart: \"22:00\") { enabled } }"}`
	for _, locale := range l10n.Shipped() {
		t.Run(locale, func(t *testing.T) {
			resp := notifPost(t, h, body, func(req *http.Request) {
				authorizeViewer(req)
				*req = *req.WithContext(l10n.WithLocale(req.Context(), locale))
			})
			want := l10n.Text(locale, l10n.NotificationInvalidQuietHours, nil)
			if len(resp.Errors) != 1 || resp.Errors[0].Message != want {
				t.Fatalf("errors=%+v, want %q", resp.Errors, want)
			}
		})
	}
}

// CORE-2124: the Profile's stored interface language outranks the request's
// Accept-Language for server-rendered text, and the response varies on it.
func TestProfileLanguagePreferenceOutranksAcceptLanguage(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	ctx := context.Background()
	if err := st.CreateNotification(ctx, store.Notification{
		ID: "l10n-pref", Kind: store.NotificationWatchPartyInvite, RecipientProfileID: "profile-default",
		Title: storedNotificationTitle(store.NotificationWatchPartyInvite),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetClientPref(ctx, "profile-default", store.ProfileLanguagePrefKey, "fr-CA", time.Now()); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewReader([]byte(`{"query":"{ notifications { id title } }"}`)))
	req.Header.Set("Accept-Language", "de")
	authorizeViewer(req)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var resp notificationsResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v; body=%s", err, rec.Body.String())
	}
	if len(resp.Data.Notifications) != 1 || resp.Data.Notifications[0].Title != "Invitation Watch Party" {
		t.Fatalf("notifications = %+v, want the French title", resp.Data.Notifications)
	}
	if vary := rec.Header().Values("Vary"); !slices.Contains(vary, "Accept-Language") {
		t.Fatalf("Vary = %q, want Accept-Language", vary)
	}
}

func TestNotificationSenderLabelsFollowReader(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind           store.NotificationKind
		source, en, de string
	}{
		{store.NotificationEvent, "device", "Device", "Gerät"},
		{store.NotificationMessage, "service", "Service", "Dienst"},
	} {
		const title = "Kitchen · Device · {title}"
		n := store.Notification{Kind: tc.kind, SenderKind: tc.source, Title: title}
		for locale, label := range map[string]string{"en": tc.en, "de": tc.de} {
			if got := notificationTitle(l10n.WithLocale(t.Context(), locale), n); got != label+" · "+title {
				t.Errorf("%s: %q", locale, got)
			}
		}
	}
}
