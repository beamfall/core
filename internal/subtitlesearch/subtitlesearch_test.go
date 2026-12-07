package subtitlesearch

import (
	"context"
	"errors"
	"slices"
	"testing"
)

type registryStubProvider struct {
	id   string
	body []byte
}

func (p registryStubProvider) ID() string                 { return p.id }
func (p registryStubProvider) Ready(context.Context) bool { return true }
func (p registryStubProvider) Search(context.Context, Query) ([]Result, error) {
	return []Result{{Provider: p.id, FileID: "1", Language: "en"}}, nil
}
func (p registryStubProvider) Download(context.Context, string) ([]byte, error) {
	return p.body, nil
}

func TestProviderRegistryDefaultsAndCustomRegistration(t *testing.T) {
	reg := DefaultProviderRegistry()
	if ids := reg.IDs(); !slices.Equal(ids, []string{OpenSubtitlesID}) {
		t.Fatalf("default IDs = %v, want [%s]", ids, OpenSubtitlesID)
	}
	entry, ok := reg.Lookup(OpenSubtitlesID)
	if !ok || entry.ID != OpenSubtitlesID || entry.New == nil || len(entry.Origins) == 0 {
		t.Fatalf("default lookup = (%+v, %v)", entry, ok)
	}

	if err := reg.Register(ProviderRegistration{
		ID:      "OpenSubtitles",
		Origins: []string{"https://other.example"},
		New: func(Egress, func(string) (string, error), string) Provider {
			return registryStubProvider{id: "opensubtitles"}
		},
	}); err == nil {
		t.Fatal("duplicate built-in provider accepted")
	}

	for _, bad := range []ProviderRegistration{
		{ID: "", Origins: []string{"https://x.example"}, New: func(Egress, func(string) (string, error), string) Provider { return registryStubProvider{id: "x"} }},
		{ID: "-bad", Origins: []string{"https://x.example"}, New: func(Egress, func(string) (string, error), string) Provider { return registryStubProvider{id: "x"} }},
		{ID: "bad/slug", Origins: []string{"https://x.example"}, New: func(Egress, func(string) (string, error), string) Provider { return registryStubProvider{id: "x"} }},
		{ID: "no-origins", New: func(Egress, func(string) (string, error), string) Provider { return registryStubProvider{id: "x"} }},
		{ID: "no-ctor", Origins: []string{"https://x.example"}},
	} {
		if err := reg.Register(bad); err == nil {
			t.Fatalf("invalid registration %+v accepted", bad)
		}
	}

	custom := ProviderRegistration{
		ID:      "subdl-mirror",
		Origins: []string{" https://api.subdl.example "},
		New: func(_ Egress, _ func(string) (string, error), _ string) Provider {
			return registryStubProvider{id: "subdl-mirror", body: []byte("WEBVTT\n\n00:01.000 --> 00:02.000\nHello\n")}
		},
	}
	if err := reg.Register(custom); err != nil {
		t.Fatalf("Register(custom): %v", err)
	}
	if err := reg.Register(custom); err == nil {
		t.Fatal("duplicate custom registration accepted")
	}
	got, ok := reg.Lookup("SUBDL-MIRROR")
	if !ok || got.ID != "subdl-mirror" || !slices.Equal(got.Origins, []string{"https://api.subdl.example"}) {
		t.Fatalf("custom lookup = (%+v, %v)", got, ok)
	}
	if ids := reg.IDs(); !slices.Equal(ids, []string{OpenSubtitlesID, "subdl-mirror"}) {
		t.Fatalf("IDs = %v", ids)
	}

	svc := NewService(got.New(nil, nil, "Beamfall dev"))
	data, err := svc.Download(context.Background(), "subdl-mirror", "1")
	if err != nil || len(data) == 0 {
		t.Fatalf("Download VTT = (%q, %v)", data, err)
	}
}

func TestLooksLikeSubtitleFormats(t *testing.T) {
	valid := []struct {
		name string
		body []byte
	}{
		{"srt", []byte("1\n00:00:01,000 --> 00:00:02,000\nHi\n")},
		{"vtt-short", []byte("\ufeffWEBVTT - Title\n\n00:01.000 --> 00:02.500\nHi\n")},
		{"vtt-long", []byte("WEBVTT\n\n00:00:01.000 --> 00:00:02.500 align:start\nHi\n")},
		{"ass", []byte("[Script Info]\nTitle: Sample\n[Events]\nDialogue: 0,0:00:01.00,0:00:02.00,Default,,0,0,0,,Hi\n")},
	}
	for _, tc := range valid {
		if !LooksLikeSubtitle(tc.body) {
			t.Errorf("%s rejected by LooksLikeSubtitle", tc.name)
		}
	}

	invalid := []struct {
		name string
		body []byte
	}{
		{"empty", nil},
		{"nul", []byte("WEBVTT\x00\n00:01.000 --> 00:02.000\n")},
		{"invalid-utf8", []byte{0xff, 0xfe, 0x00}},
		{"html", []byte("<html><body>Not a subtitle</body></html>")},
		{"vtt-no-cues", []byte("WEBVTT\n\nJust prose\n")},
		{"vtt-bad-header", []byte("WEBVTTX\n00:01.000 --> 00:02.000\n")},
		{"ass-incomplete", []byte("[Script Info]\nTitle: Only info\n")},
	}
	for _, tc := range invalid {
		if LooksLikeSubtitle(tc.body) {
			t.Errorf("%s unexpectedly accepted by LooksLikeSubtitle", tc.name)
		}
	}

	svc := NewService(registryStubProvider{id: "custom", body: []byte("<html>oops</html>")})
	if _, err := svc.Download(context.Background(), "custom", "1"); !errors.Is(err, ErrNotSubtitle) {
		t.Fatalf("Download invalid = %v, want ErrNotSubtitle", err)
	}
}
