//go:build !beamfall_appstore

package main

import (
	"context"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/beamfall/core/internal/plugin"
	livetv "github.com/beamfall/plugin-livetv"
)

type syntheticLiveTVFetcher struct {
	docs  map[string][]byte
	calls []string
}

func (f *syntheticLiveTVFetcher) FetchDocumentLimited(_ context.Context, rawURL string, _ map[string]string, maxBytes int64, admit func() error) ([]byte, *url.URL, error) {
	if err := admit(); err != nil {
		return nil, nil, err
	}
	f.calls = append(f.calls, rawURL)
	data := f.docs[rawURL]
	if int64(len(data)) > maxBytes {
		data = data[:maxBytes]
	}
	parsed, _ := url.Parse(rawURL)
	return slices.Clone(data), parsed, nil
}

func TestDirectDistributionLiveTVSyntheticSource(t *testing.T) {
	const playlistURL = "https://playlist.example.test/list.m3u"
	const guideURL = "https://guide.example.test/guide.xml"
	fetcher := &syntheticLiveTVFetcher{docs: map[string][]byte{
		playlistURL: []byte("#EXTM3U\n#EXTINF:-1 tvg-id=\"news-1\" group-title=\"News\",Example News\nhttps://stream.example.test/live.m3u8\n"),
		guideURL:    []byte(`<?xml version="1.0"?><tv><channel id="news-1"><display-name>Example News</display-name></channel><programme channel="news-1" start="20261206090000 +0000" stop="20261206100000 +0000"><title>Morning News</title></programme></tv>`),
	}}

	hooks := firstPartyHooks()
	builder := hooks.LiveSourceProviderBuilders[string(livetv.ID)]
	if builder == nil {
		t.Fatal("direct distribution omitted the Live TV provider builder")
	}
	provider, err := builder([]byte(`{"playlistURL":"`+playlistURL+`","guideURL":"`+guideURL+`"}`), fetcher)
	if err != nil {
		t.Fatal(err)
	}
	sources, err := provider.Lineup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 1 || sources[0].Title != "Example News" {
		t.Fatalf("Lineup() = %#v, want one Example News source", sources)
	}
	window := plugin.ScheduleWindow{
		From: time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC),
		To:   time.Date(2026, 12, 6, 11, 0, 0, 0, time.UTC),
	}
	slots, err := provider.Schedule(context.Background(), window)
	if err != nil {
		t.Fatal(err)
	}
	if len(slots) != 1 || slots[0].Title != "Morning News" {
		t.Fatalf("Schedule() = %#v, want one Morning News slot", slots)
	}
	if !slices.Equal(fetcher.calls, []string{playlistURL, guideURL}) {
		t.Fatalf("fetches = %v, want playlist then guide", fetcher.calls)
	}
}

func TestDirectDistributionRejectsAmbiguousLiveTVSecret(t *testing.T) {
	_, err := newLiveTVProvider([]byte(`{"playlistURL":"https://playlist.example.test/list.m3u"} {}`), &syntheticLiveTVFetcher{})
	if err == nil {
		t.Fatal("accepted trailing JSON after Live TV configuration")
	}
}
