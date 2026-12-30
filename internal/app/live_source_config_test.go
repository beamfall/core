package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/store"
)

// liveSourceDecoderShape mirrors the executable's strict decoder in
// cmd/beamfall/hooks_livetv.go; DisallowUnknownFields keeps the two in step.
type liveSourceDecoderShape struct {
	PlaylistURL     string            `json:"playlistURL"`
	PlaylistHeaders map[string]string `json:"playlistHeaders,omitempty"`
	GuideURL        string            `json:"guideURL,omitempty"`
	GuideHeaders    map[string]string `json:"guideHeaders,omitempty"`
	Groups          []string          `json:"groups,omitempty"`
	MaxTunes        int               `json:"maxTunes,omitempty"`
}

func readLiveSourceDocument(t *testing.T, secrets secretFiles, pluginID string, libraryID store.LibraryID) liveSourceDecoderShape {
	t.Helper()
	raw, err := secrets.SecretLimited(liveSourceSecretRef(pluginID, libraryID), maxLiveSourceConfigBytes)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader([]byte(raw)))
	decoder.DisallowUnknownFields()
	var doc liveSourceDecoderShape
	if err := decoder.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestLiveSourceConfigStoreWritesProviderDocument(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "secrets")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	secrets := secretFiles{dir: dir}
	s := liveSourceConfigStore{secrets: secrets}
	ctx := context.Background()
	const plugin, library = "live", store.LibraryID("lib-1")

	configured, err := s.LiveSourceConfigured(ctx, plugin, library)
	if err != nil || configured {
		t.Fatalf("before write: configured=%v err=%v", configured, err)
	}

	headers := []graph.LiveSourceHeader{{Name: "Authorization", Value: "Bearer t"}}
	if err := s.SetLiveSourceConfig(ctx, plugin, library, graph.LiveSourceConfig{
		PlaylistURL: "https://p.example/a.m3u", GuideURL: "https://P.example/g.xml", Headers: headers, Groups: []string{"News"},
	}); err != nil {
		t.Fatal(err)
	}
	doc := readLiveSourceDocument(t, secrets, plugin, library)
	if doc.PlaylistURL != "https://p.example/a.m3u" || doc.GuideURL != "https://P.example/g.xml" || doc.Groups[0] != "News" {
		t.Fatalf("doc = %+v", doc)
	}
	if doc.PlaylistHeaders["Authorization"] != "Bearer t" || doc.GuideHeaders["Authorization"] != "Bearer t" {
		t.Fatalf("same-origin headers = %+v / %+v", doc.PlaylistHeaders, doc.GuideHeaders)
	}
	info, err := os.Stat(filepath.Join(dir, liveSourceSecretRef(plugin, library)))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("secret file mode = %v, %v", info, err)
	}
	if configured, err := s.LiveSourceConfigured(ctx, plugin, library); err != nil || !configured {
		t.Fatalf("after write: configured=%v err=%v", configured, err)
	}

	// A guide on another host never receives the playlist's headers.
	if err := s.SetLiveSourceConfig(ctx, plugin, library, graph.LiveSourceConfig{
		PlaylistURL: "https://p.example/a.m3u", GuideURL: "https://guide.example/g.xml", Headers: headers,
	}); err != nil {
		t.Fatal(err)
	}
	doc = readLiveSourceDocument(t, secrets, plugin, library)
	if len(doc.GuideHeaders) != 0 || doc.PlaylistHeaders["Authorization"] != "Bearer t" || len(doc.Groups) != 0 {
		t.Fatalf("cross-origin doc = %+v", doc)
	}
}
