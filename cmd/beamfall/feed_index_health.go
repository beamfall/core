package main

import (
	"crypto/sha256"
	"errors"
	"sync"
	"time"

	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/l10n"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
)

// indexRateLimitCooldown is how long a Podcast Index 429 keeps the server on
// the keyless iTunes directory before it tries the index again.
const indexRateLimitCooldown = time.Hour

// indexHealth records whether the Podcast Index still accepts this server's
// key pair (CORE-3005). A 401 or 403 parks that pair until the operator saves
// a different one; a 429 parks it for indexRateLimitCooldown. While parked,
// search, trending and categories use the iTunes directory only. Only a
// SHA-256 fingerprint of the pair is kept, never the key or secret.
type indexHealth struct {
	mu           sync.Mutex
	rejected     [sha256.Size]byte
	hasRejected  bool
	limited      [sha256.Size]byte
	limitedUntil time.Time
}

func indexFingerprint(key, secret string) [sha256.Size]byte {
	return sha256.Sum256([]byte(key + "\x00" + secret))
}

// usable reports whether the pair may be sent to the index at now.
func (h *indexHealth) usable(key, secret string, now time.Time) bool {
	return h.state(key, secret, now) == ""
}

// state is "" for a usable pair, else "rejected" or "rate-limited".
func (h *indexHealth) state(key, secret string, now time.Time) string {
	fp := indexFingerprint(key, secret)
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case h.hasRejected && h.rejected == fp:
		return "rejected"
	case h.limited == fp && now.Before(h.limitedUntil):
		return "rate-limited"
	}
	return ""
}

// record parks the pair on an index refusal. A local budget refusal never
// reached the index, so it does not park anything.
func (h *indexHealth) record(key, secret string, err error, now time.Time) {
	if err == nil {
		return
	}
	fp := indexFingerprint(key, secret)
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case errors.Is(err, scrape.ErrDocumentUnauthorized):
		h.rejected, h.hasRejected = fp, true
	case errors.Is(err, scrape.ErrDocumentThrottled):
		h.limited, h.limitedUntil = fp, now.Add(indexRateLimitCooldown)
	}
}

// indexNoticeLabel names the Podcast Index row on the Manager's plugin page,
// rendered from the l10n catalog in every shipped locale.
func indexNoticeLabel() plugin.LocaleString {
	label := plugin.LocaleString{}
	for _, locale := range l10n.Shipped() {
		label[locale] = l10n.Text(locale, l10n.FeedDirectoryIndexLabel, nil)
	}
	return label
}

// DirectoryNotices implements graph.FeedDirectoryNoticer: one degraded row
// on the owning plugin while the configured pair is parked.
func (s *feedDirectorySearcher) DirectoryNotices() []graph.FeedDirectoryNotice {
	key, secret, ok := s.configuredIndexCredentials()
	if !ok || s.pluginID == "" {
		return nil
	}
	var detail string
	switch s.index.state(key, secret, s.now()) {
	case "rejected":
		detail = "Podcast Index refused the key (HTTP 401/403). Podcast search uses Apple Podcasts only until a working key is saved."
	case "rate-limited":
		detail = "Podcast Index is rate limiting this server (HTTP 429). Podcast search uses Apple Podcasts only for up to an hour."
	default:
		return nil
	}
	return []graph.FeedDirectoryNotice{{
		PluginID: s.pluginID,
		ID:       "directory-podcast-index",
		Label:    indexNoticeLabel(),
		State:    "degraded",
		Detail:   detail,
	}}
}
