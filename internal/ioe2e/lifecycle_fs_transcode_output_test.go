//go:build io_e2e

package ioe2e

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestFsTranscodeOutputJourney scans a real media fixture, discovers its
// cataloged Media ID over the public GraphQL API (libraryFolder + mediaFiles),
// enqueues precomputed HLS rendition generation via precomputePlaybackRenditions
// (Admin Session), drains the job queue with RunPendingJobs, and asserts the
// durable HLS master playlist, media playlist, and segment files exist and are
// non-empty under <DataDir>/playback-cache.
//
// io:fs-transcode-output
func TestFsTranscodeOutputJourney(t *testing.T) {
	h, dataDir, root := scanRealMediaRoot(t)
	client := devManagerHeaders(h.Client)

	mediaID, _ := findScannedMediaFile(t, client, root, "clip.mp4")

	precomputeQ := `mutation($mediaID:ID!){ precomputePlaybackRenditions(mediaID:$mediaID){ affected } }`
	resp := client.POST("/api/graphql", "application/json",
		graphqlBody(t, precomputeQ, map[string]any{"mediaID": mediaID}))
	var precomputeOut struct {
		Data struct {
			PrecomputePlaybackRenditions struct {
				Affected int `json:"affected"`
			} `json:"precomputePlaybackRenditions"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	resp.JSON(&precomputeOut)
	if len(precomputeOut.Errors) != 0 {
		t.Fatalf("precomputePlaybackRenditions errors: %+v", precomputeOut.Errors)
	}
	affected := precomputeOut.Data.PrecomputePlaybackRenditions.Affected
	if affected < 1 {
		t.Fatalf("precomputePlaybackRenditions affected = %d, want >= 1", affected)
	}

	n, err := h.App.RunPendingJobs(ctx(t))
	if err != nil {
		t.Fatalf("RunPendingJobs (precompute failed): %v", err)
	}
	if n < affected {
		t.Fatalf("RunPendingJobs ran %d jobs, want >= %d", n, affected)
	}

	// Confirm the cache health snapshot reports the published renditions as ready.
	cacheQ := `query{ playbackRenditionCache{ configured ready failed readyBytes } }`
	cacheResp := client.POST("/api/graphql", "application/json", graphqlBody(t, cacheQ, nil))
	var cacheOut struct {
		Data struct {
			PlaybackRenditionCache struct {
				Configured bool  `json:"configured"`
				Ready      int   `json:"ready"`
				Failed     int   `json:"failed"`
				ReadyBytes int64 `json:"readyBytes"`
			} `json:"playbackRenditionCache"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	cacheResp.JSON(&cacheOut)
	if len(cacheOut.Errors) != 0 {
		t.Fatalf("playbackRenditionCache errors: %+v", cacheOut.Errors)
	}
	cache := cacheOut.Data.PlaybackRenditionCache
	if !cache.Configured || cache.Ready < affected || cache.Failed != 0 || cache.ReadyBytes <= 0 {
		t.Fatalf("playbackRenditionCache = %+v, want configured=true ready>=%d failed=0 readyBytes>0", cache, affected)
	}

	// Assert the durable HLS playlist and segment files exist and are non-empty
	// under <DataDir>/playback-cache/.precompute-published/<hex(mediaID)>.
	publishedDir := filepath.Join(dataDir, "playback-cache", ".precompute-published", fmt.Sprintf("%x", []byte(mediaID)))
	var masterPlaylists, mediaPlaylists, segments int
	err = filepath.WalkDir(publishedDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		switch {
		case name == "master.m3u8":
			requireNonEmptyFile(t, path)
			body, err := os.ReadFile(path) // #nosec G304 G122 -- path walked from the test-owned temp data dir
			if err != nil {
				t.Fatalf("read master playlist %s: %v", path, err)
			}
			if !strings.HasPrefix(string(body), "#EXTM3U") {
				t.Fatalf("master playlist %s missing #EXTM3U header", path)
			}
			masterPlaylists++
		case name == "index.m3u8":
			requireNonEmptyFile(t, path)
			body, err := os.ReadFile(path) // #nosec G304 G122 -- path walked from the test-owned temp data dir
			if err != nil {
				t.Fatalf("read media playlist %s: %v", path, err)
			}
			text := string(body)
			if !strings.HasPrefix(text, "#EXTM3U") || !strings.Contains(text, "#EXT-X-ENDLIST") {
				t.Fatalf("media playlist %s missing #EXTM3U or #EXT-X-ENDLIST", path)
			}
			mediaPlaylists++
		case strings.HasSuffix(name, ".m4s") || strings.HasSuffix(name, ".ts"):
			requireNonEmptyFile(t, path)
			segments++
		case strings.HasSuffix(name, ".mp4"):
			requireNonEmptyFile(t, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk published precompute dir %s: %v", publishedDir, err)
	}
	if masterPlaylists < affected {
		t.Fatalf("found %d master.m3u8 playlists under %s, want >= %d", masterPlaylists, publishedDir, affected)
	}
	if mediaPlaylists < affected {
		t.Fatalf("found %d index.m3u8 media playlists under %s, want >= %d", mediaPlaylists, publishedDir, affected)
	}
	if segments < 1 {
		t.Fatalf("found %d HLS segment files (.m4s/.ts) under %s, want >= 1", segments, publishedDir)
	}
}
