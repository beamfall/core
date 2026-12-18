package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"

	"github.com/beamfall/core/internal/app"
	"github.com/beamfall/core/internal/config"
	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/integrationhost"
	"github.com/beamfall/core/internal/logtail"
)

func serve(ctx context.Context, args []string) error {
	cfg, err := config.Parse(args, nil, os.Stdout)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	level := new(slog.LevelVar)
	level.Set(cfg.LogLevel)
	slog.SetDefault(newOperatorLogger(os.Stderr, level))
	newLogLevelReloader(level, cfg.DataDir, slog.Default()).watch(ctx)
	// Enable FFmpeg invocation hardening: point the spawn seam at
	// this server binary so every ffmpeg/ffprobe run re-execs through the
	// ffmpeg-shim subcommand (rlimits + Linux landlock confinement). Only the
	// real serve entrypoint sets this; test harnesses that call app.New leave it
	// empty so a test binary never re-execs itself. The hardware probes take the
	// same shim, so they certify the confinement a transcode will run under.
	cfg.FFmpegHardeningShimPath = ffmpeg.DefaultShimPath()
	if cfg.Role.Attached() {
		ffmpeg.SetProbeHardeningShim(cfg.FFmpegHardeningShimPath)
		return runOrigin(ctx, cfg.DataDir)
	}
	warnIfFFmpegLandlockUnavailable(slog.Default())
	ffmpeg.SetProbeHardeningShim(cfg.FFmpegHardeningShimPath)
	cfg.IntegrationWorkerHardeningShimPath = integrationhost.DefaultShimPath()
	beamfall, release, err := startServer(ctx, cfg)
	if err != nil {
		return err
	}
	defer release()
	if !cfg.CoreOnly {
		if err := beamfall.RefreshDevelopmentLive(ctx); err != nil {
			slog.Warn("development guide unavailable", "error", err)
		}
	}
	return beamfall.Run(ctx)
}

// startServer takes the data directory's server lock, applies a staged restore,
// and builds the server, including startup recovery, under that lock. The
// caller runs the server and then calls release.
func startServer(ctx context.Context, cfg config.Config) (*app.App, func(), error) {
	release, err := lockServeDataDir(cfg.DataDir)
	if err != nil {
		return nil, nil, err
	}
	release, err = applyStagedRestore(ctx, cfg.DataDir, slog.Default(), release)
	if err != nil {
		return nil, nil, err
	}
	if err := cfg.PrepareDataDir(); err != nil {
		release()
		return nil, nil, err
	}
	var (
		bundles = firstPartyBundles()
		hooks   = firstPartyHooks()
	)
	if cfg.CoreOnly {
		bundles = nil
		hooks = app.Hooks{}
	} else {
		bundles = app.DevelopmentBundles(bundles, &hooks)
	}
	if send := nativeEventSink(ctx, cfg.Addr); send != nil {
		hooks.HostScanResult = func(success bool) {
			if success {
				send('S')
			} else {
				send('F')
			}
		}
		hooks.HostEncoder = func(encoder ffmpeg.HardwareEncode) {
			switch {
			case encoder.Accel == ffmpeg.HWAccelVideoToolbox && encoder.HEVC:
				send('H')
			case encoder.Accel == ffmpeg.HWAccelVideoToolbox:
				send('V')
			case encoder.Accel == "":
				send('W')
			default:
				send('A')
			}
		}
	}
	beamfall, err := app.New(ctx, cfg, slog.Default(), bundles, hooks)
	if err != nil {
		release()
		return nil, nil, err
	}
	return beamfall, release, nil
}

func newOperatorLogger(w io.Writer, level slog.Leveler) *slog.Logger {
	// The handler also keeps the most recent lines, redacted, for the console
	// server-log read (CORE-1716); stderr output is unchanged.
	return slog.New(logtail.NewTextHandler(w, logtail.NewRing(logtail.DefaultCapacity), &slog.HandlerOptions{Level: level}))
}
