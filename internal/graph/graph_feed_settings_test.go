package graph

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

// fakeDirectorySearcher is a FeedSearcher that takes a directory credential.
type fakeDirectorySearcher struct {
	key, secret string
}

func (f *fakeDirectorySearcher) SearchFeeds(context.Context, string) ([]FeedSearchResult, error) {
	return nil, nil
}

func (f *fakeDirectorySearcher) DirectoryCredentialProvider() string { return "Example Directory" }

func (f *fakeDirectorySearcher) DirectoryCredentialConfigured() bool {
	return f.key != "" && f.secret != ""
}

func (f *fakeDirectorySearcher) SetDirectoryCredential(key, secret string) error {
	f.key, f.secret = key, secret
	return nil
}

const feedSettingsQuery = `query { feedSettings { viewerFollowAllowed defaultDownloadPolicy defaultLatestN directoryCredentialSupported directoryCredentialConfigured directoryProvider } }`

const setFeedSettingsMutation = `mutation Set($viewerFollowAllowed: Boolean, $defaultDownloadPolicy: String, $defaultLatestN: Int) {
  setFeedSettings(viewerFollowAllowed: $viewerFollowAllowed, defaultDownloadPolicy: $defaultDownloadPolicy, defaultLatestN: $defaultLatestN) {
    viewerFollowAllowed defaultDownloadPolicy defaultLatestN
  }
}`

//nolint:gosec // G101: GraphQL variable name, not a credential.
const setFeedCredentialMutation = `mutation Cred($key: String, $secret: String) {
  setFeedDirectoryCredential(key: $key, secret: $secret) { directoryCredentialConfigured directoryProvider }
}`

func TestFeedSettingsDefaultsAndManagerGate(t *testing.T) {
	t.Parallel()
	fx := newFeedFixture(t)
	fx.handler.SetFeedSearcher(&fakeDirectorySearcher{})

	var viewer FeedSettingsInfo
	execGraph(t, fx.handler, authorizeViewer, feedSettingsQuery, nil, "feedSettings", &viewer)
	if !viewer.ViewerFollowAllowed || viewer.DefaultDownloadPolicy != "latest" || viewer.DefaultLatestN != 3 {
		t.Fatalf("default feedSettings = %+v", viewer)
	}
	if viewer.DirectoryCredentialSupported || viewer.DirectoryProvider != "" {
		t.Fatalf("viewer saw directory credential state: %+v", viewer)
	}
	var manager FeedSettingsInfo
	execGraph(t, fx.handler, authorizeManager, feedSettingsQuery, nil, "feedSettings", &manager)
	if !manager.DirectoryCredentialSupported || manager.DirectoryCredentialConfigured || manager.DirectoryProvider != "Example Directory" {
		t.Fatalf("manager feedSettings = %+v", manager)
	}

	_, resp := rawGraph(t, fx.handler, authorizeViewer, setFeedSettingsMutation, map[string]any{"viewerFollowAllowed": false})
	if len(resp.Errors) == 0 {
		t.Fatal("viewer changed household feed settings")
	}
	_, resp = rawGraph(t, fx.handler, authorizeManager, setFeedSettingsMutation, map[string]any{"defaultDownloadPolicy": "everything"})
	if len(resp.Errors) == 0 {
		t.Fatal("everything accepted as the household default")
	}
}

func TestFeedSettingsGateViewerFollowAndSetDefaultPolicy(t *testing.T) {
	t.Parallel()
	fx := newFeedFixture(t)

	var settings FeedSettingsInfo
	execGraph(t, fx.handler, authorizeManager, setFeedSettingsMutation,
		map[string]any{"viewerFollowAllowed": false, "defaultDownloadPolicy": "new-only", "defaultLatestN": 5}, "setFeedSettings", &settings)
	if settings.ViewerFollowAllowed || settings.DefaultDownloadPolicy != "new-only" || settings.DefaultLatestN != 5 {
		t.Fatalf("setFeedSettings = %+v", settings)
	}

	vars := map[string]any{"feedURL": secretFeedURL, "libraryID": "library-local"}
	_, resp := rawGraph(t, fx.handler, authorizeViewer, followFeedMutation, vars)
	wantGraphError(t, resp, ErrorCodeForbidden, "following feeds is turned off")
	_, resp = rawGraph(t, fx.handler, authorizeViewer, `mutation { previewFeed(feedURL: "https://feeds.example.com/a.xml") { title } }`, nil)
	wantGraphError(t, resp, ErrorCodeForbidden, "following feeds is turned off")
	if fx.prober.calls != 0 {
		t.Fatalf("refused follow probed the feed %d times", fx.prober.calls)
	}

	execGraph(t, fx.handler, authorizeManager, setFeedSettingsMutation,
		map[string]any{"viewerFollowAllowed": true}, "setFeedSettings", &settings)
	var followed SubscriptionInfo
	execGraph(t, fx.handler, authorizeViewer, followFeedMutation, vars, "followFeed", &followed)
	if followed.DownloadPolicy != "new-only" || followed.DownloadLatestN != 5 {
		t.Fatalf("follow without a policy used %q/%d, want the household default new-only/5", followed.DownloadPolicy, followed.DownloadLatestN)
	}
}

func TestSetFeedDirectoryCredentialIsWriteOnly(t *testing.T) {
	t.Parallel()
	fx := newFeedFixture(t)
	searcher := &fakeDirectorySearcher{}
	fx.handler.SetFeedSearcher(searcher)
	const secret = "pi-secret-value-never-returned" // #nosec G101 -- test fixture, not a credential

	_, resp := rawGraph(t, fx.handler, authorizeViewer, setFeedCredentialMutation, map[string]any{"key": "k", "secret": secret})
	if len(resp.Errors) == 0 || searcher.secret != "" {
		t.Fatal("viewer stored a directory credential")
	}
	_, resp = rawGraph(t, fx.handler, authorizeManager, setFeedCredentialMutation, map[string]any{"key": "k"})
	if len(resp.Errors) == 0 {
		t.Fatal("half a credential was accepted")
	}

	body, resp := rawGraph(t, fx.handler, authorizeManager, setFeedCredentialMutation, map[string]any{"key": "key-123", "secret": secret})
	if len(resp.Errors) > 0 || searcher.key != "key-123" || searcher.secret != secret {
		t.Fatalf("set credential: errors=%v stored=%q/%q", resp.Errors, searcher.key, searcher.secret)
	}
	for _, q := range []string{setFeedCredentialMutation, feedSettingsQuery} {
		if q == feedSettingsQuery {
			body, _ = rawGraph(t, fx.handler, authorizeManager, q, nil)
		}
		if strings.Contains(body, secret) || strings.Contains(body, "key-123") {
			t.Fatalf("response carries the credential: %s", body)
		}
		if !strings.Contains(body, `"directoryCredentialConfigured":true`) {
			t.Fatalf("response does not report the credential as configured: %s", body)
		}
	}

	var cleared FeedSettingsInfo
	execGraph(t, fx.handler, authorizeManager, setFeedCredentialMutation, map[string]any{"key": "", "secret": ""}, "setFeedDirectoryCredential", &cleared)
	if cleared.DirectoryCredentialConfigured || searcher.key != "" {
		t.Fatalf("clear left the credential: %+v", cleared)
	}
}

func TestAddSubscriptionDerivesRootAndCountsFollowers(t *testing.T) {
	t.Parallel()
	fx := newFeedFixture(t)
	const add = `mutation Add($libraryID: String!, $feedURL: String!) { addSubscription(libraryID: $libraryID, feedURL: $feedURL) { id root title downloadPolicy downloadLatestN } }`
	var added SubscriptionInfo
	execGraph(t, fx.handler, authorizeManager, add,
		map[string]any{"libraryID": "library-local", "feedURL": "https://feeds.example.com/added.xml"}, "addSubscription", &added)
	if added.Root != "/media/Root/Daily News" || added.Title != "Daily News!" {
		t.Fatalf("auto root/title = %q/%q", added.Root, added.Title)
	}
	if added.DownloadPolicy != "latest" || added.DownloadLatestN != 3 {
		t.Fatalf("added policy = %s/%d, want the household default", added.DownloadPolicy, added.DownloadLatestN)
	}

	if err := fx.st.SetFollow(t.Context(), "profile-default", store.SubscriptionID(added.ID), true, time.Now()); err != nil {
		t.Fatal(err)
	}
	var listed []SubscriptionInfo
	execGraph(t, fx.handler, authorizeManager, `query { subscriptions(libraryID: "library-local") { id followers } }`, nil, "subscriptions", &listed)
	if len(listed) != 1 || listed[0].Followers != 1 {
		t.Fatalf("subscriptions = %+v, want one feed with one follower", listed)
	}
}
