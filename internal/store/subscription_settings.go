package store

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// Household-wide Subscription settings stored in server_config (CORE-2962,
// ADR-0238 §9). No secrets live here: keyed directory credentials stay in the
// 0600 secrets directory (invariant #5).
const (
	configSubscriptionDefaultPolicy       = "subscriptions.default_policy"
	configSubscriptionDefaultLatestN      = "subscriptions.default_latest_n"
	configSubscriptionViewerFollowAllowed = "subscriptions.viewer_follow_allowed"
)

// MaxDownloadLatestN caps the household default Latest N to keep runaway
// numbers out of server_config.
const MaxDownloadLatestN = 500

// SubscriptionSettings is the household-wide default policy and viewer-follow
// configuration managed from Manager -> Subscriptions.
type SubscriptionSettings struct {
	DefaultDownloadPolicy  DownloadPolicy
	DefaultDownloadLatestN int
	ViewerFollowAllowed    bool
}

// SubscriptionSettingsPatch updates any subset of SubscriptionSettings.
type SubscriptionSettingsPatch struct {
	DefaultDownloadPolicy  *DownloadPolicy
	DefaultDownloadLatestN *int
	ViewerFollowAllowed    *bool
}

// DefaultSubscriptionSettings returns the owner-decided defaults (ADR-0238 §9):
// latest 3 episodes, adult viewer Follow enabled.
func DefaultSubscriptionSettings() SubscriptionSettings {
	return SubscriptionSettings{
		DefaultDownloadPolicy:  DownloadPolicyLatest,
		DefaultDownloadLatestN: DefaultDownloadLatestN,
		ViewerFollowAllowed:    true,
	}
}

// SubscriptionSettings reads the household-wide Subscription settings, filling
// missing keys with DefaultSubscriptionSettings.
func (s *Store) SubscriptionSettings(ctx context.Context) (SubscriptionSettings, error) {
	values, err := s.serverConfigValues(ctx)
	if err != nil {
		return SubscriptionSettings{}, err
	}
	cfg := DefaultSubscriptionSettings()
	if raw := strings.TrimSpace(values[configSubscriptionDefaultPolicy]); raw != "" {
		policy := DownloadPolicy(raw)
		if validDownloadPolicy(policy) {
			cfg.DefaultDownloadPolicy = policy
		}
	}
	if raw := strings.TrimSpace(values[configSubscriptionDefaultLatestN]); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 && n <= MaxDownloadLatestN {
			cfg.DefaultDownloadLatestN = n
		}
	}
	if raw := strings.TrimSpace(values[configSubscriptionViewerFollowAllowed]); raw != "" {
		cfg.ViewerFollowAllowed = raw != "0" && !strings.EqualFold(raw, "false")
	}
	return cfg, nil
}

// SetSubscriptionSettings validates and persists the provided patch, returning
// the resulting SubscriptionSettings.
func (s *Store) SetSubscriptionSettings(ctx context.Context, patch SubscriptionSettingsPatch, now time.Time) (SubscriptionSettings, error) {
	writes := map[string]string{}
	if patch.DefaultDownloadPolicy != nil {
		policy := DownloadPolicy(strings.TrimSpace(string(*patch.DefaultDownloadPolicy)))
		if !validDownloadPolicy(policy) {
			return SubscriptionSettings{}, ValidationError("defaultDownloadPolicy is not a supported policy")
		}
		writes[configSubscriptionDefaultPolicy] = string(policy)
	}
	if patch.DefaultDownloadLatestN != nil {
		n := *patch.DefaultDownloadLatestN
		if n < 1 || n > MaxDownloadLatestN {
			return SubscriptionSettings{}, ValidationError("defaultDownloadLatestN must be between 1 and " + strconv.Itoa(MaxDownloadLatestN))
		}
		writes[configSubscriptionDefaultLatestN] = strconv.Itoa(n)
	}
	if patch.ViewerFollowAllowed != nil {
		if *patch.ViewerFollowAllowed {
			writes[configSubscriptionViewerFollowAllowed] = "1"
		} else {
			writes[configSubscriptionViewerFollowAllowed] = "0"
		}
	}
	if err := s.setServerConfigValues(ctx, writes, now); err != nil {
		return SubscriptionSettings{}, err
	}
	return s.SubscriptionSettings(ctx)
}

func validDownloadPolicy(policy DownloadPolicy) bool {
	switch policy {
	case DownloadPolicyLatest, DownloadPolicyNewOnly, DownloadPolicyEverything, DownloadPolicyStreamOnly:
		return true
	default:
		return false
	}
}
