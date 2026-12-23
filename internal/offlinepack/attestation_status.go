package offlinepack

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// AttestationStatusURL is Google's Android Key Attestation certificate
// status list: every attestation certificate Google has revoked or
// suspended, keyed by serial number.
const AttestationStatusURL = "https://android.googleapis.com/attestation/status"

const (
	// attestationStatusRefreshAfter is how old a fetched list may get
	// before a verification tries to fetch a fresh one.
	attestationStatusRefreshAfter = 24 * time.Hour
	// attestationStatusMaxAge is how old a list may get before verification
	// refuses: an offline server keeps verifying for this long, then fails
	// closed rather than trust certificates it cannot check.
	attestationStatusMaxAge = 30 * 24 * time.Hour
	// attestationStatusRetryAfter spaces fetch attempts after a failure.
	attestationStatusRetryAfter   = 5 * time.Minute
	attestationStatusMaxBytes     = 32 << 20
	attestationStatusFetchTimeout = 30 * time.Second
)

// AttestationStatusList is a parsed Google attestation status list.
type AttestationStatusList struct {
	entries map[string]string
}

// ParseAttestationStatusList parses the JSON Google serves at
// AttestationStatusURL.
func ParseAttestationStatusList(data []byte) (*AttestationStatusList, error) {
	var doc struct {
		Entries map[string]struct {
			Status string `json:"status"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("attestation status list is malformed: %w", err)
	}
	if doc.Entries == nil {
		return nil, errors.New("attestation status list has no entries object")
	}
	list := &AttestationStatusList{entries: make(map[string]string, len(doc.Entries))}
	for serial, entry := range doc.Entries {
		list.entries[strings.ToLower(serial)] = entry.Status
	}
	return list, nil
}

// status reports the listed status of a certificate serial number. Any
// listed certificate (REVOKED or SUSPENDED) is untrusted.
func (l *AttestationStatusList) status(serial *big.Int) (string, bool) {
	if l == nil || serial == nil {
		return "", false
	}
	status, ok := l.entries[serial.Text(16)]
	return status, ok
}

// AttestationStatusSource fetches the status list on demand, keeps it in
// memory and serves it while it is fresh enough. It makes no request until
// a device key is verified.
//
// With CachePath and CacheKey set, each fetched list is also kept on disk, so
// a LAN or homelab server that restarts during an internet outage keeps
// verifying until the list is 30 days old rather than failing at once. The
// file is HMAC-protected and carries the fetch time and a clock high-water
// mark. A forged or corrupt file, a list older than the maximum age and a
// file written in the future of the clock (a wall clock stepped back) are all
// ignored, and the server then fetches again and fails closed while it cannot.
// A rolled-back genuine file cannot outlive the 30-day limit, but within it
// can hide a revocation published since: the same exposure as an in-memory
// list held through an outage.
type AttestationStatusSource struct {
	URL    string
	Client *http.Client
	Now    func() time.Time
	// CachePath is the on-disk cache file; empty disables it.
	CachePath string
	// CacheKey is the secret that authenticates the cache file; the cache is
	// disabled when it is shorter than 16 bytes.
	CacheKey []byte

	mu        sync.Mutex
	list      *AttestationStatusList
	fetchedAt time.Time
	lastTry   time.Time
	loaded    bool
}

// Current returns a list no older than the maximum age, fetching a fresh
// one when the held list is due for refresh. With an error it still returns
// the last list it held, if any, so known revocations are never forgotten.
func (s *AttestationStatusSource) Current(ctx context.Context) (*AttestationStatusList, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if !s.loaded {
		s.loaded = true
		s.loadCache(now)
	}
	var fetchErr error
	// A wall clock stepped back leaves fetchedAt in the future: the age is then
	// unknowable, so the list is due for refresh and not trusted past max age.
	clockBack := s.list != nil && now.Before(s.fetchedAt)
	if (s.list == nil || clockBack || now.Sub(s.fetchedAt) > attestationStatusRefreshAfter) &&
		(s.lastTry.IsZero() || now.Before(s.lastTry) || now.Sub(s.lastTry) > attestationStatusRetryAfter) {
		s.lastTry = now
		// Detached from the caller: one dropped request must not cost every
		// other device the retry window. Bounded here whatever the client.
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), attestationStatusFetchTimeout)
		fetchErr = s.fetch(fetchCtx, now)
		cancel()
	}
	if s.list == nil || now.Before(s.fetchedAt) || now.Sub(s.fetchedAt) > attestationStatusMaxAge {
		if fetchErr == nil {
			fetchErr = errors.New("no recent fetch")
		}
		return s.list, fmt.Errorf("attestation revocation status is unavailable: %w", fetchErr)
	}
	return s.list, nil
}

func (s *AttestationStatusSource) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *AttestationStatusSource) fetch(ctx context.Context, now time.Time) error {
	url := s.URL
	if url == "" {
		url = AttestationStatusURL
	}
	client := s.Client
	if client == nil {
		client = &http.Client{}
	}
	// Never follow a redirect from HTTPS to plain HTTP: the list is the
	// revocation authority, and a downgraded hop can be rewritten in transit.
	guarded := *client
	inner := client.CheckRedirect
	guarded.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 0 && via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme != "https" {
			return errors.New("attestation status list redirected from HTTPS to HTTP")
		}
		if inner != nil {
			return inner(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	client = &guarded
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("attestation status list fetch: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, attestationStatusMaxBytes+1))
	if err != nil {
		return err
	}
	if len(data) > attestationStatusMaxBytes {
		return errors.New("attestation status list is too large")
	}
	list, err := ParseAttestationStatusList(data)
	if err != nil {
		return err
	}
	s.list, s.fetchedAt = list, now
	s.saveCache(data, now)
	return nil
}

// attestationStatusCache is the on-disk form. MAC covers the version, both
// times and the list bytes.
type attestationStatusCache struct {
	V         int    `json:"v"`
	FetchedAt int64  `json:"fetched_at_unix_ms"`
	HighWater int64  `json:"clock_high_water_unix_ms"`
	List      []byte `json:"list"`
	MAC       []byte `json:"mac"`
}

func (s *AttestationStatusSource) cacheEnabled() bool {
	return s.CachePath != "" && len(s.CacheKey) >= 16
}

func (s *AttestationStatusSource) cacheMAC(c attestationStatusCache) []byte {
	mac := hmac.New(sha256.New, s.CacheKey)
	fmt.Fprintf(mac, "beamfall-attestation-status-cache\x00%d\x00%d\x00%d\x00", c.V, c.FetchedAt, c.HighWater)
	_, _ = mac.Write(c.List)
	return mac.Sum(nil)
}

// loadCache adopts the disk cache when it authenticates, parses, is not from
// the future of the clock and is within the maximum age. Any other state
// leaves the source empty, so it fetches.
func (s *AttestationStatusSource) loadCache(now time.Time) {
	if !s.cacheEnabled() {
		return
	}
	raw, err := os.ReadFile(s.CachePath)
	if err != nil || len(raw) > attestationStatusMaxBytes*2 {
		return
	}
	var cached attestationStatusCache
	if err := json.Unmarshal(raw, &cached); err != nil || cached.V != 1 ||
		!hmac.Equal(cached.MAC, s.cacheMAC(cached)) {
		return
	}
	fetched, highWater := time.UnixMilli(cached.FetchedAt), time.UnixMilli(cached.HighWater)
	// A clock before the file's own fetch time or before the highest time ever
	// recorded has been stepped back: the age is unknowable, so refetch.
	if now.Before(fetched) || now.Before(highWater) || now.Sub(fetched) > attestationStatusMaxAge {
		return
	}
	list, err := ParseAttestationStatusList(cached.List)
	if err != nil {
		return
	}
	s.list, s.fetchedAt = list, fetched
}

// saveCache writes the fetched list atomically with owner-only permissions.
// A write failure is not an error: the in-memory list still serves.
func (s *AttestationStatusSource) saveCache(data []byte, now time.Time) {
	if !s.cacheEnabled() {
		return
	}
	cached := attestationStatusCache{V: 1, FetchedAt: now.UnixMilli(), HighWater: now.UnixMilli(), List: data}
	cached.MAC = s.cacheMAC(cached)
	out, err := json.Marshal(cached)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.CachePath), ".attestation-status-*")
	if err != nil {
		return
	}
	name := tmp.Name()
	_, writeErr := tmp.Write(out)
	if closeErr := tmp.Close(); writeErr != nil || closeErr != nil || os.Chmod(name, 0o600) != nil ||
		os.Rename(name, s.CachePath) != nil {
		_ = os.Remove(name)
	}
}
