package app

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/governor"
	"github.com/beamfall/core/internal/livetune"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
)

// liveTuneResolver resolves a Live Source locator through the plugin serving
// its Library at tune time (ADR-0244 D4). The origin it returns is never
// stored.
type liveTuneResolver struct {
	providers liveGuideProviders
}

func (r liveTuneResolver) ResolveLive(ctx context.Context, libraryID store.LibraryID, locator string) (plugin.LiveOrigin, error) {
	provider, err := r.providers.provider(ctx, libraryID)
	if err != nil {
		return plugin.LiveOrigin{}, err
	}
	return provider.Resolve(ctx, locator)
}

// liveOriginOpener opens a resolved origin through the scrape engine's egress
// gate, so FFmpeg only ever reads the stream from stdin.
type liveOriginOpener struct {
	engine *scrape.Engine
}

func (o liveOriginOpener) OpenLive(ctx context.Context, origin plugin.LiveOrigin) (io.ReadCloser, error) {
	if len(origin.Headers) == 0 {
		if stream, ok, err := developmentOrigin(ctx, origin.URL); ok {
			return stream.Body, err
		}
	}
	headers := make([]scrape.LiveOriginHeader, len(origin.Headers))
	for i, h := range origin.Headers {
		headers[i] = scrape.LiveOriginHeader{Name: h.Name, Value: h.Value}
	}
	return o.engine.OpenLiveOrigin(ctx, origin.URL, headers)
}

// newLiveTuner builds the shared live session manager. Its scratch root
// lives under the data directory and is cleared at start, since no session
// survives a restart.
//
// Live sessions share the transcode cap with playback (ADR-0244 D4): a new
// session counts the playback slots in use, and playback admission counts
// running live sessions. Live TV is for signed-in viewers, so it may take a slot
// a guest holds.
func newLiveTuner(dataDir string, providers liveGuideProviders, engine *scrape.Engine, runner *ffmpeg.Runner, gov *governor.Governor, sessions *playback.Sessions, logger *slog.Logger) (*livetune.Manager, error) {
	manager, err := livetune.New(livetune.Options{
		Resolver: liveTuneResolver{providers: providers},
		Opener:   liveOriginOpener{engine: engine},
		Encoder:  livetune.FFmpegEncoder(runner),
		Governor: gov,
		Root:     filepath.Join(dataDir, "live-sessions"),
		Logger:   logger,
		Capacity: sessions.TranscodeLoad,
		MakeRoom: sessions.YieldGuestSlot,
	})
	if err != nil {
		return nil, err
	}
	sessions.SetExternalTranscodes(manager.Sessions)
	return manager, nil
}
