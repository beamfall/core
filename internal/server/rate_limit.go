package server

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/store"
)

const (
	oidcStartRateLimit     = 20
	moderationRateLimit    = 30
	serverRateLimitWindow  = time.Minute
	serverRateLimitMaxKeys = 4096
)

type rateBucket struct {
	count   int
	resetAt time.Time
}

type fixedWindowLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	maxKeys int
	now     func() time.Time
	buckets map[string]rateBucket
}

func newFixedWindowLimiter(limit int, window time.Duration, maxKeys int) *fixedWindowLimiter {
	return &fixedWindowLimiter{
		limit:   limit,
		window:  window,
		maxKeys: maxKeys,
		now:     time.Now,
		buckets: make(map[string]rateBucket),
	}
}

func (l *fixedWindowLimiter) allow(key string) bool {
	if l == nil || l.limit <= 0 || l.window <= 0 {
		return true
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buckets == nil {
		l.buckets = make(map[string]rateBucket)
	}
	b, ok := l.buckets[key]
	if !ok || !now.Before(b.resetAt) {
		if !ok && l.maxKeys > 0 && len(l.buckets) >= l.maxKeys {
			var evictKey string
			var evictReset time.Time
			hasEvict := false
			for k, existing := range l.buckets {
				if !now.Before(existing.resetAt) {
					delete(l.buckets, k)
					continue
				}
				if !hasEvict || existing.resetAt.Before(evictReset) || (existing.resetAt.Equal(evictReset) && k < evictKey) {
					evictKey = k
					evictReset = existing.resetAt
					hasEvict = true
				}
			}
			// If still at capacity after sweeping expired entries, evict the
			// soonest-expiring entry so the map stays bounded under a distributed flood.
			if len(l.buckets) >= l.maxKeys && hasEvict {
				delete(l.buckets, evictKey)
			}
		}
		l.buckets[key] = rateBucket{count: 1, resetAt: now.Add(l.window)}
		return true
	}
	if b.count >= l.limit {
		return false
	}
	b.count++
	l.buckets[key] = b
	return true
}

func requestRemoteIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	raw := strings.TrimSpace(r.RemoteAddr)
	if raw == "" {
		return ""
	}
	host := raw
	if h, _, err := net.SplitHostPort(raw); err == nil {
		host = strings.TrimSpace(h)
		if host == "" {
			return ""
		}
	}
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap().WithZone("")
		if addr.Is4() {
			return netip.PrefixFrom(addr, 32).Masked().String()
		}
		return netip.PrefixFrom(addr, 64).Masked().String()
	}
	return host
}

func (s *Server) allowOIDCStart(r *http.Request) bool {
	s.capsMu.Lock()
	if s.oidcStartLimiter == nil {
		s.oidcStartLimiter = newFixedWindowLimiter(oidcStartRateLimit, serverRateLimitWindow, serverRateLimitMaxKeys)
	}
	limiter := s.oidcStartLimiter
	s.capsMu.Unlock()
	return limiter.allow(requestRemoteIP(r))
}

func (s *Server) allowModerationRequest(profileID store.ProfileID) bool {
	s.capsMu.Lock()
	if s.moderationLimiter == nil {
		s.moderationLimiter = newFixedWindowLimiter(moderationRateLimit, serverRateLimitWindow, serverRateLimitMaxKeys)
	}
	limiter := s.moderationLimiter
	s.capsMu.Unlock()
	return limiter.allow(string(profileID))
}
