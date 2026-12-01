package store

import (
	"context"
	"strconv"
	"time"
)

// Household feed settings (CORE-2962): Manager-owned defaults for followed
// feeds, kept in server_config next to the other Console runtime settings.
// An absent row is the default: viewer Follow allowed, Latest N with N = 3.
const (
	configFeedViewerFollowDisabled = "feeds.viewer_follow_disabled"
	configFeedDefaultPolicy        = "feeds.default_policy"
	configFeedDefaultLatestN       = "feeds.default_latest_n"
)

// MaxFeedDefaultLatestN bounds the household Latest N default.
const MaxFeedDefaultLatestN = 100

// FeedSettings is the household's feed defaults.
type FeedSettings struct {
	// ViewerFollowAllowed lets adult Profiles follow public feeds themselves.
	// Managers can always add feeds; Kid Profiles never follow.
	ViewerFollowAllowed bool
	// DefaultPolicy applies to a new Subscription created without a policy.
	DefaultPolicy SubscriptionPolicy
}

// FeedSettingsPatch changes the named settings; nil fields stay as they are.
type FeedSettingsPatch struct {
	ViewerFollowAllowed *bool
	DefaultPolicy       *SubscriptionPolicy
}

// ValidFeedDefaultPolicy reports whether policy may be the household default.
// Everything is refused: it needs a per-feed confirmation of the catalogue
// size, which a default cannot give.
func ValidFeedDefaultPolicy(policy SubscriptionPolicy) error {
	switch policy.Policy {
	case DownloadPolicyLatest, DownloadPolicyNewOnly, DownloadPolicyStreamOnly:
	default:
		return ValidationError("default download policy must be latest, new-only or stream-only")
	}
	if policy.LatestN < 1 || policy.LatestN > MaxFeedDefaultLatestN {
		return ValidationError("default latest count must be between 1 and " + strconv.Itoa(MaxFeedDefaultLatestN))
	}
	return nil
}

// FeedSettings reads the household feed defaults.
func (s *Store) FeedSettings(ctx context.Context) (FeedSettings, error) {
	values, err := s.serverConfigValues(ctx)
	if err != nil {
		return FeedSettings{}, err
	}
	settings := FeedSettings{
		ViewerFollowAllowed: values[configFeedViewerFollowDisabled] != "1",
		DefaultPolicy:       SubscriptionPolicy{Policy: DownloadPolicyLatest, LatestN: DefaultDownloadLatestN},
	}
	stored := SubscriptionPolicy{Policy: DownloadPolicy(values[configFeedDefaultPolicy]), LatestN: DefaultDownloadLatestN}
	if n, err := strconv.Atoi(values[configFeedDefaultLatestN]); err == nil {
		stored.LatestN = n
	}
	if stored.Policy != "" && ValidFeedDefaultPolicy(stored) == nil {
		settings.DefaultPolicy = stored
	}
	return settings, nil
}

// SetFeedSettings validates and stores patch, then returns the result.
func (s *Store) SetFeedSettings(ctx context.Context, patch FeedSettingsPatch, now time.Time) (FeedSettings, error) {
	writes := map[string]string{}
	if patch.ViewerFollowAllowed != nil {
		writes[configFeedViewerFollowDisabled] = boolToConfig(!*patch.ViewerFollowAllowed)
	}
	if patch.DefaultPolicy != nil {
		if err := ValidFeedDefaultPolicy(*patch.DefaultPolicy); err != nil {
			return FeedSettings{}, err
		}
		writes[configFeedDefaultPolicy] = string(patch.DefaultPolicy.Policy)
		writes[configFeedDefaultLatestN] = strconv.Itoa(patch.DefaultPolicy.LatestN)
	}
	if err := s.setServerConfigValues(ctx, writes, now); err != nil {
		return FeedSettings{}, err
	}
	return s.FeedSettings(ctx)
}

// SubscriptionFollowerCounts maps each followed Subscription to how many
// Profiles follow it. A Subscription nobody follows is absent.
func (s *Store) SubscriptionFollowerCounts(ctx context.Context) (map[SubscriptionID]int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.guardLocked(); err != nil {
		return nil, err
	}
	rows, err := s.eventsR.QueryContext(ctx, `SELECT subscription_id, COUNT(*) FROM follow GROUP BY subscription_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[SubscriptionID]int{}
	for rows.Next() {
		var id SubscriptionID
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		counts[id] = n
	}
	return counts, rows.Err()
}
