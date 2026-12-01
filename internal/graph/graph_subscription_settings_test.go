package graph

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

type fakeDirectoryCredentials struct {
	key    string
	secret string
}

func (f *fakeDirectoryCredentials) SearchFeeds(context.Context, string) ([]FeedSearchResult, error) {
	return nil, nil
}

func (f *fakeDirectoryCredentials) DirectoryCredentialsConfigured() bool {
	return strings.TrimSpace(f.key) != "" && strings.TrimSpace(f.secret) != ""
}

func (f *fakeDirectoryCredentials) SetDirectoryCredentials(key, secret string) error {
	f.key = strings.TrimSpace(key)
	f.secret = strings.TrimSpace(secret)
	return nil
}

func TestSubscriptionSettingsAndDirectoryCredentialsNeverLeakSecret(t *testing.T) {
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	creds := &fakeDirectoryCredentials{}
	handler.SetFeedSearcher(creds)

	// Non-manager cannot read or mutate subscriptionSettings or credentials.
	resp := postGraphJSON(t, handler, authorizeViewer, `query { subscriptionSettings { defaultDownloadPolicy } }`, nil)
	if len(resp.Errors) == 0 {
		t.Fatal("viewer unexpectedly read subscriptionSettings")
	}
	resp = postGraphJSON(t, handler, authorizeViewer, `mutation { setFeedDirectoryCredentials(apiKey: "k", apiSecret: "s") { directoryCredentialsConfigured } }`, nil)
	if len(resp.Errors) == 0 {
		t.Fatal("viewer unexpectedly mutated feed directory credentials")
	}

	var initial SubscriptionSettingsInfo
	execGraph(t, handler, authorizeManager,
		`query { subscriptionSettings { defaultDownloadPolicy defaultDownloadLatestN viewerFollowAllowed directoryCredentialsConfigured } }`,
		nil, "subscriptionSettings", &initial)
	if initial.DefaultDownloadPolicy != "latest" || initial.DefaultDownloadLatestN != 3 || !initial.ViewerFollowAllowed || initial.DirectoryCredentialsConfigured {
		t.Fatalf("initial settings = %+v, want latest/3/true/false", initial)
	}

	var updated SubscriptionSettingsInfo
	execGraph(t, handler, authorizeManager,
		`mutation Set($policy: String, $n: Int, $allow: Boolean) {
			setSubscriptionSettings(defaultDownloadPolicy: $policy, defaultDownloadLatestN: $n, viewerFollowAllowed: $allow) {
				defaultDownloadPolicy defaultDownloadLatestN viewerFollowAllowed directoryCredentialsConfigured
			}
		}`,
		map[string]any{"policy": "new-only", "n": 5, "allow": false},
		"setSubscriptionSettings", &updated)
	if updated.DefaultDownloadPolicy != "new-only" || updated.DefaultDownloadLatestN != 5 || updated.ViewerFollowAllowed {
		t.Fatalf("updated settings = %+v, want new-only/5/false", updated)
	}

	// Save directory credentials and verify neither key nor secret ever appears in the wire response.
	const testKey = "pi-super-secret-key-98765"
	const testSecret = "pi-super-secret-value-54321"
	saveResp := postGraphJSON(t, handler, authorizeManager,
		`mutation Save($apiKey: String, $apiSecret: String) {
			setFeedDirectoryCredentials(apiKey: $apiKey, apiSecret: $apiSecret) {
				defaultDownloadPolicy defaultDownloadLatestN viewerFollowAllowed directoryCredentialsConfigured
			}
		}`,
		map[string]any{"apiKey": testKey, "apiSecret": testSecret})
	if len(saveResp.Errors) > 0 {
		t.Fatalf("setFeedDirectoryCredentials errors: %+v", saveResp.Errors)
	}
	raw, _ := json.Marshal(saveResp)
	if strings.Contains(string(raw), testKey) || strings.Contains(string(raw), testSecret) {
		t.Fatalf("setFeedDirectoryCredentials leaked secret on the wire: %s", raw)
	}
	if creds.key != testKey || creds.secret != testSecret {
		t.Fatalf("stored creds = (%q, %q), want (%q, %q)", creds.key, creds.secret, testKey, testSecret)
	}
	var afterSave SubscriptionSettingsInfo
	execGraph(t, handler, authorizeManager,
		`query { subscriptionSettings { directoryCredentialsConfigured } }`,
		nil, "subscriptionSettings", &afterSave)
	if !afterSave.DirectoryCredentialsConfigured {
		t.Fatal("expected directoryCredentialsConfigured = true after save")
	}

	// Clear credentials.
	var afterClear SubscriptionSettingsInfo
	execGraph(t, handler, authorizeManager,
		`mutation { setFeedDirectoryCredentials(clear: true) { directoryCredentialsConfigured } }`,
		nil, "setFeedDirectoryCredentials", &afterClear)
	if afterClear.DirectoryCredentialsConfigured {
		t.Fatal("expected directoryCredentialsConfigured = false after clear")
	}
	if creds.key != "" || creds.secret != "" {
		t.Fatalf("creds not cleared: (%q, %q)", creds.key, creds.secret)
	}
}

func TestFollowFeedEnforcesViewerFollowToggleAndDefaultPolicy(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	if err := st.SetLibraryRoots(ctx, "library-local", []string{"/media"}); err != nil {
		t.Fatal(err)
	}
	handler := newTestHandlerWithStore(st)
	handler.SetFeedProber(&fakeFeedProber{probe: FeedProbe{Title: "Morning Show", EntryCount: 10}})

	// Disable viewer follow and set household default policy to stream-only.
	allow := false
	policy := store.DownloadPolicyStreamOnly
	if _, err := st.SetSubscriptionSettings(ctx, store.SubscriptionSettingsPatch{
		DefaultDownloadPolicy: &policy,
		ViewerFollowAllowed:   &allow,
	}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	// Adult viewer is blocked when viewerFollowAllowed is false.
	resp := postGraphJSON(t, handler, authorizeViewer,
		`mutation { followFeed(feedURL: "https://feeds.example.com/morning.xml", libraryID: "library-local") { id } }`,
		nil)
	if len(resp.Errors) == 0 {
		t.Fatal("expected adult viewer followFeed to be rejected when viewerFollowAllowed=false")
	}

	// Manager can still follow, and gets the household default policy (stream-only).
	var followed SubscriptionInfo
	execGraph(t, handler, authorizeManager,
		`mutation { followFeed(feedURL: "https://feeds.example.com/morning.xml", libraryID: "library-local") { id downloadPolicy followerCount } }`,
		nil, "followFeed", &followed)
	if followed.DownloadPolicy != "stream-only" {
		t.Fatalf("downloadPolicy = %q, want stream-only", followed.DownloadPolicy)
	}
	if followed.FollowerCount != 1 {
		t.Fatalf("followerCount = %d, want 1", followed.FollowerCount)
	}
}
