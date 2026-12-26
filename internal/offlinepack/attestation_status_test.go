package offlinepack

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// io:egress-attestation-status
func TestAttestationStatusSourceFetchesAndFailsClosed(t *testing.T) {
	var hits atomic.Int32
	var fail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if fail.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"entries":{"2A":{"status":"REVOKED"}}}`))
	}))
	defer srv.Close()

	now := testNow
	src := &AttestationStatusSource{URL: srv.URL, Client: srv.Client(), Now: func() time.Time { return now }}
	list, err := src.Current(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if status, ok := list.status(big.NewInt(0x2a)); !ok || status != "REVOKED" {
		t.Fatalf("serial 2a status = %q, %v", status, ok)
	}

	// Fresh: no refetch.
	now = now.Add(time.Hour)
	if _, err := src.Current(context.Background()); err != nil || hits.Load() != 1 {
		t.Fatalf("fresh list: err=%v hits=%d", err, hits.Load())
	}

	// Server down: the held list serves until the maximum age, then the
	// source fails closed but still hands back the entries it knows.
	fail.Store(true)
	now = testNow.Add(2 * 24 * time.Hour)
	if _, err := src.Current(context.Background()); err != nil {
		t.Fatalf("stale-but-usable list refused: %v", err)
	}
	now = testNow.Add(31 * 24 * time.Hour)
	list, err = src.Current(context.Background())
	if err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("err = %v, want fail closed past max age", err)
	}
	if _, listed := list.status(big.NewInt(0x2a)); !listed {
		t.Fatal("known revocations dropped with the error")
	}

	// Recovery once the server is back and the retry spacing has passed.
	fail.Store(false)
	now = now.Add(attestationStatusRetryAfter + time.Second)
	if _, err := src.Current(context.Background()); err != nil {
		t.Fatalf("recovery: %v", err)
	}
}

func TestAttestationStatusSourceRefusesWithoutAnyList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"no":"entries"}`))
	}))
	defer srv.Close()
	src := &AttestationStatusSource{URL: srv.URL, Client: srv.Client(), Now: func() time.Time { return testNow }}
	if _, err := src.Current(context.Background()); err == nil {
		t.Fatal("served a list from a malformed document")
	}
}

func TestAttestationStatusFetchSurvivesCanceledCaller(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"entries":{}}`))
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	src := &AttestationStatusSource{URL: srv.URL, Client: srv.Client(), Now: func() time.Time { return testNow }}
	if _, err := src.Current(ctx); err != nil {
		t.Fatalf("a canceled caller blocked the shared fetch: %v", err)
	}
}

func TestAttestationStatusSourceRefreshesAListFromTheFuture(t *testing.T) {
	var fail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"entries":{"2A":{"status":"REVOKED"}}}`))
	}))
	defer srv.Close()

	now := testNow
	src := &AttestationStatusSource{URL: srv.URL, Client: srv.Client(), Now: func() time.Time { return now }}
	if _, err := src.Current(context.Background()); err != nil {
		t.Fatal(err)
	}

	// The wall clock steps back a day: the list's fetch time is in the future.
	now = testNow.Add(-24 * time.Hour)
	fail.Store(true)
	list, err := src.Current(context.Background())
	if err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("err = %v, want fail closed while the clock is behind the fetch time", err)
	}
	if _, listed := list.status(big.NewInt(0x2a)); !listed {
		t.Fatal("known revocations dropped with the error")
	}

	// A successful refresh restores service.
	fail.Store(false)
	now = now.Add(attestationStatusRetryAfter + time.Second)
	if _, err := src.Current(context.Background()); err != nil {
		t.Fatalf("refresh after clock step: %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAttestationStatusSourceDiskCacheAcrossRestarts(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), "attestation-status-cache.json")
	cacheKey := []byte("0123456789abcdef0123456789abcdef")

	var online atomic.Bool
	online.Store(true)
	var hits atomic.Int32
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			hits.Add(1)
			if !online.Load() {
				return nil, errors.New("offline")
			}
			body := `{"entries":{"2A":{"status":"REVOKED"}}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     make(http.Header),
				Request:    r,
			}, nil
		}),
	}

	now := testNow
	src1 := &AttestationStatusSource{
		URL: "https://status.test/list", Client: client,
		Now: func() time.Time { return now }, CachePath: cachePath, CacheKey: cacheKey,
	}
	list, err := src1.Current(context.Background())
	if err != nil {
		t.Fatalf("initial fetch: %v", err)
	}
	if status, ok := list.status(big.NewInt(0x2a)); !ok || status != "REVOKED" {
		t.Fatalf("serial 2a = %q, %v", status, ok)
	}
	if info, err := os.Stat(cachePath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("cache file stat = %v, %v; want 0600", info, err)
	}

	// Simulate server restart during an ISP outage: new source loads cache offline.
	online.Store(false)
	now = now.Add(2 * time.Hour)
	src2 := &AttestationStatusSource{
		URL: "https://status.test/list", Client: client,
		Now: func() time.Time { return now }, CachePath: cachePath, CacheKey: cacheKey,
	}
	list2, err := src2.Current(context.Background())
	if err != nil {
		t.Fatalf("offline restart with fresh cache failed: %v", err)
	}
	if status, ok := list2.status(big.NewInt(0x2a)); !ok || status != "REVOKED" {
		t.Fatalf("reloaded serial 2a = %q, %v", status, ok)
	}
	if hits.Load() != 1 {
		t.Fatalf("fresh disk cache triggered unnecessary fetch (hits=%d)", hits.Load())
	}

	// Past 24h refresh interval while still offline: tries fetch, still serves up to 30d.
	now = testNow.Add(attestationStatusRefreshAfter + time.Hour)
	if _, err := src2.Current(context.Background()); err != nil {
		t.Fatalf("within 30d max age offline failed: %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected refresh attempt past 24h (hits=%d)", hits.Load())
	}
	// A rollback to after fetched_at still invalidates the offline snapshot.
	now = testNow.Add(2 * time.Hour)
	rolled := &AttestationStatusSource{URL: src2.URL, Client: client, Now: src2.Now, CachePath: cachePath, CacheKey: cacheKey}
	if _, err := rolled.Current(t.Context()); err == nil {
		t.Fatal("offline restart accepted a clock behind the last failed refresh")
	}

	// Past 30d max age: fails closed on restart too.
	now = testNow.Add(attestationStatusMaxAge + time.Hour)
	src3 := &AttestationStatusSource{
		URL: "https://status.test/list", Client: client,
		Now: func() time.Time { return now }, CachePath: cachePath, CacheKey: cacheKey,
	}
	if _, err := src3.Current(context.Background()); err == nil {
		t.Fatal("stale >30d cache did not fail closed")
	}
	now = testNow.Add(29 * 24 * time.Hour)
	restarted := &AttestationStatusSource{
		URL: src3.URL, Client: client, Now: src3.Now, CachePath: cachePath, CacheKey: cacheKey,
	}
	for _, source := range []*AttestationStatusSource{src3, restarted} {
		if _, err := source.Current(t.Context()); err == nil {
			t.Fatal("rollback into the freshness window revived an expired list")
		}
	}

	// Wall clock stepped back before fetched_at: cache ignored and fails closed offline.
	now = testNow.Add(-time.Minute)
	srcBack := &AttestationStatusSource{
		URL: "https://status.test/list", Client: client,
		Now: func() time.Time { return now }, CachePath: cachePath, CacheKey: cacheKey,
	}
	if _, err := srcBack.Current(context.Background()); err == nil {
		t.Fatal("clock-rollback cache did not fail closed")
	}

	// Tampered cache file is ignored and fails closed offline.
	now = testNow.Add(time.Hour)
	raw, err := os.ReadFile(cachePath) // #nosec G304 -- cachePath is inside t.TempDir()
	if err != nil {
		t.Fatal(err)
	}
	tampered := bytes.Replace(raw, []byte("2A"), []byte("2B"), 1)
	if bytes.Equal(tampered, raw) {
		tampered = append(raw[:len(raw)-2], 'X', '}')
	}
	if err := os.WriteFile(cachePath, tampered, 0o600); err != nil { // #nosec G703 -- cachePath is inside t.TempDir()
		t.Fatal(err)
	}
	srcTampered := &AttestationStatusSource{
		URL: "https://status.test/list", Client: client,
		Now: func() time.Time { return now }, CachePath: cachePath, CacheKey: cacheKey,
	}
	if _, err := srcTampered.Current(context.Background()); err == nil {
		t.Fatal("tampered cache file was trusted")
	}
	online.Store(true)
	now = testNow.Add(32 * 24 * time.Hour)
	if _, err := srcTampered.Current(t.Context()); err != nil {
		t.Fatal(err)
	}
	online.Store(false)
	clocks, err := filepath.Glob(cachePath + ".clock*")
	if err != nil || len(clocks) != 1 {
		t.Fatalf("clock records = %v, %v; want one", clocks, err)
	}
	if err := os.Remove(clocks[0]); err != nil {
		t.Fatal(err)
	}
	missingClock := &AttestationStatusSource{URL: src2.URL, Client: client, Now: src2.Now, CachePath: cachePath, CacheKey: cacheKey}
	if _, err := missingClock.Current(t.Context()); err == nil {
		t.Fatal("snapshot accepted after losing its clock record")
	}
}

func TestAttestationStatusSourceRejectsHTTPStoHTTPRedirect(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/downgrade" {
				return &http.Response{
					StatusCode: http.StatusFound,
					Header:     http.Header{"Location": []string{"http://status.test/plain"}},
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    r,
				}, nil
			}
			if r.URL.Path == "/https-redirect" {
				return &http.Response{
					StatusCode: http.StatusFound,
					Header:     http.Header{"Location": []string{"https://status.test/final"}},
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    r,
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"entries":{"1":{"status":"REVOKED"}}}`)),
				Request:    r,
			}, nil
		}),
	}
	srcDowngrade := &AttestationStatusSource{
		URL: "https://status.test/downgrade", Client: client, Now: func() time.Time { return testNow },
	}
	if _, err := srcDowngrade.Current(context.Background()); err == nil || !strings.Contains(err.Error(), "HTTPS to HTTP") {
		t.Fatalf("HTTPS->HTTP redirect err = %v, want HTTPS to HTTP rejection", err)
	}
	srcOK := &AttestationStatusSource{
		URL: "https://status.test/https-redirect", Client: client, Now: func() time.Time { return testNow },
	}
	if list, err := srcOK.Current(context.Background()); err != nil {
		t.Fatalf("HTTPS->HTTPS redirect failed: %v", err)
	} else if _, ok := list.status(big.NewInt(1)); !ok {
		t.Fatal("expected serial 1 from HTTPS->HTTPS redirect")
	}
}

// A write cut short at either file leaves the previous list and clock loadable.
func TestInterruptedStatusCacheWriteKeepsPreviousGeneration(t *testing.T) {
	for _, cut := range []string{"clock", "list"} {
		t.Run(cut, func(t *testing.T) {
			now := time.Now()
			cachePath := filepath.Join(t.TempDir(), "status.json")
			source := func() *AttestationStatusSource {
				return &AttestationStatusSource{
					Now: func() time.Time { return now }, CachePath: cachePath,
					CacheKey: []byte("0123456789abcdef"),
					Client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
						return nil, errors.New("offline")
					})},
				}
			}
			save := func(s *AttestationStatusSource, serial string) {
				data := []byte(`{"entries":{"` + serial + `":{"status":"REVOKED"}}}`)
				list, err := ParseAttestationStatusList(data)
				if err != nil {
					t.Fatal(err)
				}
				s.list, s.fetchedAt, s.highWater = list, now, now
				s.saveCache(data)
			}
			writer := source()
			writer.loaded = true
			save(writer, "1")
			now = now.Add(time.Hour)
			writer.writeCache = func(path string, cached attestationStatusCache) error {
				if (path == cachePath) == (cut == "list") {
					return errors.New("interrupted")
				}
				return writeStatusCache(path, cached)
			}
			save(writer, "2")
			// The running server keeps advancing the clock of what is on disk.
			writer.writeCache = nil
			now = now.Add(time.Hour)
			if _, err := writer.Current(t.Context()); err != nil {
				t.Fatal(err)
			}
			restarted := source()
			list, err := restarted.Current(t.Context())
			if err != nil {
				t.Fatalf("restart after an interrupted write: %v", err)
			}
			if _, ok := list.entries["1"]; !ok || !restarted.highWater.Equal(time.UnixMilli(now.UnixMilli())) {
				t.Fatalf("loaded %v at %v, want the first list and the latest clock", list.entries, restarted.highWater)
			}
		})
	}
}
