package graph

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// FeedDirectoryCredentials is the optional write side of a FeedSearcher whose
// extended directory needs an operator-supplied key and secret (CORE-2962).
// The credential lives in the secure store; nothing here ever reads it back.
type FeedDirectoryCredentials interface {
	// DirectoryCredentialProvider names the directory, for display.
	DirectoryCredentialProvider() string
	// DirectoryCredentialConfigured reports whether both halves are stored.
	DirectoryCredentialConfigured() bool
	// SetDirectoryCredential stores key and secret; both empty clears them.
	SetDirectoryCredential(key, secret string) error
}

// FeedSettingsInfo is the household feed defaults. The directory fields are
// presence-only: the credential is write-only and never leaves the server.
type FeedSettingsInfo struct {
	ViewerFollowAllowed           bool   `json:"viewerFollowAllowed"`
	DefaultDownloadPolicy         string `json:"defaultDownloadPolicy"`
	DefaultLatestN                int    `json:"defaultLatestN"`
	DirectoryCredentialSupported  bool   `json:"directoryCredentialSupported"`
	DirectoryCredentialConfigured bool   `json:"directoryCredentialConfigured"`
	DirectoryProvider             string `json:"directoryProvider"`
}

func (h *Handler) feedDirectoryCredentials() FeedDirectoryCredentials {
	credentials, _ := h.feedSearcher.(FeedDirectoryCredentials)
	return credentials
}

// feedSettings is readable by any session: viewers need the Follow switch and
// the default policy. Directory credential state is reported to Managers only.
func (h *Handler) feedSettings(ctx context.Context, scope auth.Scope, _ request) (FeedSettingsInfo, error) {
	settings, err := h.store.FeedSettings(ctx)
	if err != nil {
		return FeedSettingsInfo{}, err
	}
	info := FeedSettingsInfo{
		ViewerFollowAllowed:   settings.ViewerFollowAllowed,
		DefaultDownloadPolicy: string(settings.DefaultPolicy.Policy),
		DefaultLatestN:        settings.DefaultPolicy.LatestN,
	}
	if scope.DeviceRole == store.DeviceRoleManager {
		if credentials := h.feedDirectoryCredentials(); credentials != nil {
			info.DirectoryCredentialSupported = true
			info.DirectoryCredentialConfigured = credentials.DirectoryCredentialConfigured()
			info.DirectoryProvider = credentials.DirectoryCredentialProvider()
		}
	}
	return info, nil
}

// setFeedSettings (manager-gated in execute) changes the household defaults.
// Omitted variables keep their current value.
func (h *Handler) setFeedSettings(ctx context.Context, scope auth.Scope, req request) (FeedSettingsInfo, error) {
	var patch store.FeedSettingsPatch
	v := newVars(req)
	if allowed, ok := v.Bool("viewerFollowAllowed"); ok {
		patch.ViewerFollowAllowed = &allowed
	}
	if err := v.Err(); err != nil {
		return FeedSettingsInfo{}, err
	}
	policyName := trimmedVariable(req, "defaultDownloadPolicy")
	latestN, hasLatestN := v.Number("defaultLatestN")
	if err := v.Err(); err != nil {
		return FeedSettingsInfo{}, err
	}
	if policyName != "" || hasLatestN {
		current, err := h.store.FeedSettings(ctx)
		if err != nil {
			return FeedSettingsInfo{}, err
		}
		policy := current.DefaultPolicy
		if policyName != "" {
			policy.Policy = store.DownloadPolicy(policyName)
		}
		if hasLatestN {
			policy.LatestN = int(latestN)
		}
		patch.DefaultPolicy = &policy
	}
	if patch.ViewerFollowAllowed == nil && patch.DefaultPolicy == nil {
		return FeedSettingsInfo{}, clientError("viewerFollowAllowed or defaultDownloadPolicy is required")
	}
	if _, err := h.store.SetFeedSettings(ctx, patch, time.Now().UTC()); err != nil {
		var validation store.ValidationError
		if errors.As(err, &validation) {
			return FeedSettingsInfo{}, clientError(string(validation))
		}
		return FeedSettingsInfo{}, err
	}
	if err := h.logActivity(ctx, scope, store.ActivityConfigUpdate, "feed-settings", "household", ""); err != nil {
		return FeedSettingsInfo{}, err
	}
	return h.feedSettings(ctx, scope, req)
}

// setFeedDirectoryCredential (manager-gated in execute) stores or clears the
// extended directory's key and secret. The response reports presence only.
func (h *Handler) setFeedDirectoryCredential(ctx context.Context, scope auth.Scope, req request) (FeedSettingsInfo, error) {
	credentials := h.feedDirectoryCredentials()
	if credentials == nil {
		return FeedSettingsInfo{}, clientError("the feed directory takes no credential on this server")
	}
	key := strings.TrimSpace(stringVar(req, "key"))
	secret := strings.TrimSpace(stringVar(req, "secret"))
	if (key == "") != (secret == "") {
		return FeedSettingsInfo{}, clientError("key and secret are both required, or both empty to remove them")
	}
	if err := credentials.SetDirectoryCredential(key, secret); err != nil {
		return FeedSettingsInfo{}, err
	}
	targetID := "set"
	if key == "" {
		targetID = "cleared"
	}
	if err := h.logActivity(ctx, scope, store.ActivityConfigUpdate, "feed-directory-credential", targetID, ""); err != nil {
		return FeedSettingsInfo{}, err
	}
	return h.feedSettings(ctx, scope, req)
}

// mayFollowFeeds gates viewer Follow: adult Profiles only, and only while the
// household allows it. Managers may always follow; Kid Profiles never.
func (h *Handler) mayFollowFeeds(ctx context.Context, scope auth.Scope, action string) error {
	if !canFollowFeeds(scope) {
		return clientError("adult profile required to " + action)
	}
	if scope.DeviceRole == store.DeviceRoleManager {
		return nil
	}
	settings, err := h.store.FeedSettings(ctx)
	if err != nil {
		return err
	}
	if !settings.ViewerFollowAllowed {
		return clientError("following feeds is turned off for this household")
	}
	return nil
}

// requestedOrDefaultPolicy reads downloadPolicy and latestN, falling back to
// the household default when the request names no policy.
func (h *Handler) requestedOrDefaultPolicy(ctx context.Context, req request) (store.SubscriptionPolicy, error) {
	if trimmedVariable(req, "downloadPolicy") != "" {
		return downloadPolicyVariables(req)
	}
	settings, err := h.store.FeedSettings(ctx)
	if err != nil {
		return store.SubscriptionPolicy{}, err
	}
	return settings.DefaultPolicy, nil
}
