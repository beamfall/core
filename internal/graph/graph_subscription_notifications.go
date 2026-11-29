package graph

import (
	"context"
	"errors"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/l10n"
	"github.com/beamfall/core/internal/store"
)

type SubscriptionNotificationSettingsInfo struct {
	Enabled    bool   `json:"enabled"`
	QuietStart string `json:"quietStart"`
	QuietEnd   string `json:"quietEnd"`
	TimeZone   string `json:"timeZone"`
	WebPushKey string `json:"webPushKey"`
}

// SetWebPushPublicKey advertises the operator's public VAPID key to browsers.
func (h *Handler) SetWebPushPublicKey(key string) {
	h.webPushPublicKey = key
}

func (h *Handler) subscriptionNotificationSettings(ctx context.Context, scope auth.Scope) (SubscriptionNotificationSettingsInfo, error) {
	prefs, err := h.store.SubscriptionNotificationSettings(ctx, scope.ProfileID)
	return h.subscriptionNotificationSettingsInfo(scope, prefs), err
}

func (h *Handler) subscriptionNotificationSettingsInfo(scope auth.Scope, prefs store.SubscriptionNotificationSettings) SubscriptionNotificationSettingsInfo {
	info := SubscriptionNotificationSettingsInfo{
		Enabled: prefs.Enabled, QuietStart: prefs.QuietStart, QuietEnd: prefs.QuietEnd, TimeZone: prefs.TimeZone,
	}
	if scope.IsEnrolledDeviceSession() && h.pushRegistrar != nil && h.pushRegistrar.Enabled() {
		info.WebPushKey = h.webPushPublicKey
	}
	return info
}

func (h *Handler) setSubscriptionNotificationSettings(ctx context.Context, scope auth.Scope, req request) (SubscriptionNotificationSettingsInfo, error) {
	if _, err := checkExpectedProfile(scope, req); err != nil {
		return SubscriptionNotificationSettingsInfo{}, err
	}
	prefs := store.SubscriptionNotificationSettings{
		Enabled: boolVar(req, "enabled"), QuietStart: trimmedVariable(req, "quietStart"),
		QuietEnd: trimmedVariable(req, "quietEnd"), TimeZone: trimmedVariable(req, "timeZone"),
	}
	if err := h.whileScopeProfile(ctx, scope, func() error {
		return h.store.SetSubscriptionNotificationSettings(ctx, scope.ProfileID, prefs)
	}); err != nil {
		if errors.Is(err, store.ErrInvalidQuietHours) {
			err = &l10n.Error{Key: l10n.NotificationInvalidQuietHours, Err: err}
		}
		return SubscriptionNotificationSettingsInfo{}, err
	}
	return h.subscriptionNotificationSettingsInfo(scope, prefs), nil
}

func (h *Handler) setFollowNotifications(ctx context.Context, scope auth.Scope, req request) (FollowInfo, error) {
	if _, err := checkExpectedProfile(scope, req); err != nil {
		return FollowInfo{}, err
	}
	id := store.SubscriptionID(trimmedVariable(req, "subscriptionID"))
	subscription, err := h.store.Subscription(ctx, id)
	if err != nil {
		return FollowInfo{}, clientError("unknown subscription")
	}
	visible, err := h.visibleSubscriptionLibrary(ctx, scope, subscription.LibraryID)
	if err != nil {
		return FollowInfo{}, err
	}
	if !visible {
		return FollowInfo{}, clientError("unknown subscription")
	}
	if err := h.whileScopeProfile(ctx, scope, func() error {
		return h.store.SetFollowNotifications(ctx, scope.ProfileID, id, boolVar(req, "on"))
	}); err != nil {
		if errors.Is(err, store.ErrNotFollowing) {
			err = clientError("follow the subscription first")
		}
		return FollowInfo{}, err
	}
	return h.followInfo(ctx, scope, subscription)
}
