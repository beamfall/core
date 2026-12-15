package lyrics

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// io:egress-lyrics-lrclib
func TestLRCLIBClientGetSyncedAndPlain(t *testing.T) {
	var userAgent string
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userAgent = r.Header.Get("User-Agent")
		gotQuery = r.URL.RawQuery
		if r.URL.Path != "/api/get" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"trackName":    "Say Something",
			"artistName":   "A Great Big World",
			"albumName":    "Is There Anybody Out There?",
			"duration":     229.0,
			"instrumental": false,
			"plainLyrics":  "Say something, I'm giving up on you",
			"syncedLyrics": "[00:12.50]Say something, I'm giving up on you\n[00:18.00]I'll be the one, if you want me to\n",
		})
	}))
	defer srv.Close()

	client := NewLRCLIBClient()
	client.BaseURL = srv.URL
	client.HTTPClient = srv.Client()

	raw, mediaType, doc, ok := client.Lookup(context.Background(), LookupQuery{
		TrackName:       "Say Something",
		ArtistName:      "A Great Big World",
		AlbumName:       "Is There Anybody Out There?",
		DurationSeconds: 229,
	})
	if !ok {
		t.Fatal("expected Lookup to succeed")
	}
	if userAgent != defaultLRCLIBUserAgent {
		t.Fatalf("User-Agent = %q, want %q", userAgent, defaultLRCLIBUserAgent)
	}
	if gotQuery == "" {
		t.Fatal("expected query parameters on /api/get")
	}
	if mediaType != "text/lrc" {
		t.Fatalf("mediaType = %q, want text/lrc", mediaType)
	}
	if !doc.Synced || len(doc.Lines) != 2 || doc.Lines[0].StartMs == nil || *doc.Lines[0].StartMs != 12500 {
		t.Fatalf("doc = %+v", doc)
	}
	if raw == "" {
		t.Fatal("expected non-empty raw body")
	}
}

func TestLRCLIBClientSearchFallbackDurationAndInstrumental(t *testing.T) {
	var getCalls, searchCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/get":
			getCalls.Add(1)
			http.NotFound(w, r)
		case "/api/search":
			searchCalls.Add(1)
			_ = json.NewEncoder(w).Encode([]map[string]any{
				// Instrumental track — must be skipped even with exact duration.
				{
					"trackName":    "Track",
					"artistName":   "Artist",
					"duration":     200.0,
					"instrumental": true,
					"syncedLyrics": "[00:01.00]should skip",
				},
				// Duration outside ±15s window — must be skipped.
				{
					"trackName":    "Track",
					"artistName":   "Artist",
					"duration":     230.0,
					"instrumental": false,
					"syncedLyrics": "[00:01.00]too long",
				},
				// Plain lyrics within window — valid fallback, but synced should win.
				{
					"trackName":    "Track",
					"artistName":   "Artist",
					"duration":     201.0,
					"instrumental": false,
					"plainLyrics":  "Plain verse\n[Chorus]",
				},
				// Synced lyrics within ±15s window — should win!
				{
					"trackName":    "Track",
					"artistName":   "Artist",
					"duration":     210.0,
					"instrumental": false,
					"syncedLyrics": "[00:02.00]Synced winner",
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewLRCLIBClient()
	client.BaseURL = srv.URL
	client.HTTPClient = srv.Client()

	_, mediaType, doc, ok := client.Lookup(context.Background(), LookupQuery{
		TrackName:       "Track",
		ArtistName:      "Artist",
		DurationSeconds: 200,
	})
	if !ok {
		t.Fatal("expected /api/search fallback to find match")
	}
	if getCalls.Load() != 1 || searchCalls.Load() != 1 {
		t.Fatalf("calls get=%d search=%d, want 1/1", getCalls.Load(), searchCalls.Load())
	}
	if mediaType != "text/lrc" || !doc.Synced || len(doc.Lines) != 1 || doc.Lines[0].Text != "Synced winner" {
		t.Fatalf("got mediaType=%q doc=%+v", mediaType, doc)
	}
}

func TestLRCLIBClientPlainLyricsPreservesBracketedHeadings(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/get":
			http.NotFound(w, r)
		case "/api/search":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"trackName":    "Track",
					"artistName":   "Artist",
					"duration":     180.0,
					"instrumental": false,
					"plainLyrics":  "[Verse: 1]\nLine one\nLine two",
				},
			})
		}
	}))
	defer srv.Close()

	client := NewLRCLIBClient()
	client.BaseURL = srv.URL
	client.HTTPClient = srv.Client()

	_, mediaType, doc, ok := client.Lookup(context.Background(), LookupQuery{
		TrackName:       "Track",
		ArtistName:      "Artist",
		DurationSeconds: 180,
	})
	if !ok || mediaType != "text/plain" || doc.Synced {
		t.Fatalf("got ok=%v mediaType=%q doc=%+v", ok, mediaType, doc)
	}
	if len(doc.Lines) != 3 || doc.Lines[0].Text != "[Verse: 1]" {
		t.Fatalf("plain lines = %+v", doc.Lines)
	}
}

func TestLRCLIBClientNegativeMissCacheAndCap(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/api/get":
			http.NotFound(w, r)
		case "/api/search":
			_, _ = w.Write([]byte("[]"))
		}
	}))
	defer srv.Close()

	now := time.Unix(1_700_000_000, 0).UTC()
	client := NewLRCLIBClient()
	client.BaseURL = srv.URL
	client.HTTPClient = srv.Client()
	client.Now = func() time.Time { return now }

	q := LookupQuery{TrackName: "Instrumental", ArtistName: "Nobody", DurationSeconds: 120}
	if _, _, _, ok := client.Lookup(context.Background(), q); ok {
		t.Fatal("expected miss")
	}
	if hits.Load() != 2 {
		t.Fatalf("initial hits = %d, want 2 (/api/get + /api/search)", hits.Load())
	}

	// Second call within 24h must hit the negative cache without HTTP calls.
	if _, _, _, ok := client.Lookup(context.Background(), q); ok {
		t.Fatal("expected cached miss")
	}
	if hits.Load() != 2 {
		t.Fatalf("cached hits = %d, want 2", hits.Load())
	}

	// After 24h TTL expires, client queries again.
	now = now.Add(24*time.Hour + time.Second)
	if _, _, _, ok := client.Lookup(context.Background(), q); ok {
		t.Fatal("expected miss after TTL")
	}
	if hits.Load() != 4 {
		t.Fatalf("post-TTL hits = %d, want 4", hits.Load())
	}

	// Negative cache stays bounded to 1024 entries.
	for i := 0; i < lrclibNegativeCap+64; i++ {
		client.recordNegativeMiss(fmt.Sprintf("k-%d", i))
	}
	client.mu.Lock()
	cacheLen := len(client.negExpires)
	client.mu.Unlock()
	if cacheLen > lrclibNegativeCap {
		t.Fatalf("negExpires len = %d, want <= %d", cacheLen, lrclibNegativeCap)
	}
}
