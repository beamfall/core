package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/beamfall/core/internal/encderiv"
	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/offlinepack"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/store"
)

// offlinePackPresets maps each reduced offline pack quality to its FFmpeg
// preset. Original quality never transcodes, so it has no preset.
var offlinePackPresets = map[string]string{
	offlinepack.QualityHigh:   "pack-1080p",
	offlinepack.QualityMedium: "pack-720p",
	offlinepack.QualityLow:    "pack-480p",
}

// videoConverter is the slice of the FFmpeg runner the pack transcoder uses.
type videoConverter interface {
	Convert(ctx context.Context, src, dst string, profile ffmpeg.ConvertProfile) error
	Probe(ctx context.Context, path string) (ffmpeg.Probe, error)
}

// progressVideoConverter is implemented by FFmpeg runners that stream live
// -progress updates during Convert.
type progressVideoConverter interface {
	ConvertWithProgress(ctx context.Context, src, dst string, profile ffmpeg.ConvertProfile, onProgress func(ffmpeg.ConvertProgress)) error
}

// pipeTranscoder is the slice of the FFmpeg runner the encrypted-library pack
// transcoder and its duration probe use.
type pipeTranscoder interface {
	TranscodeToPipe(ctx context.Context, in ffmpeg.PipeInput, profile ffmpeg.ConvertProfile, stdout io.Writer) error
	ProbePipeDuration(ctx context.Context, in ffmpeg.PipeInput) (time.Duration, error)
}

// offlinePackQualityKbps is a reduced quality's preset video bitrate ceiling
// and audio bitrate, for the offline pack size estimate (CORE-4173).
func offlinePackQualityKbps(quality string) (offlinepack.QualityRate, bool) {
	profile, ok := ffmpeg.PackProfileByName(offlinePackPresets[quality])
	if !ok {
		return offlinepack.QualityRate{}, false
	}
	return offlinepack.QualityRate{VideoKbps: profile.MaxVideoKbps, AudioKbps: profile.AudioKbps}, true
}

// offlinePackProfile is the preset for quality, carrying the source's video
// signal so an HDR source is tone-mapped to SDR BT.709 by the live
// transcode's chain (CORE-1744).
func offlinePackProfile(quality string, streams []store.MediaFileStream) (ffmpeg.ConvertProfile, error) {
	profile, ok := ffmpeg.PackProfileByName(offlinePackPresets[quality])
	if !ok {
		return ffmpeg.ConvertProfile{}, fmt.Errorf("no offline pack preset for quality %q", quality)
	}
	signal := playback.VideoSignalFromStreams(streams)
	return profile.WithSourceVideo(signal.ColorTransfer, signal.DoViProfile), nil
}

// offlinePackTranscoder adapts the FFmpeg runner to the offline pack service's
// Transcoder, refusing a quality with no preset. The source's video signal
// rides on the preset, so an HDR source is tone-mapped to SDR BT.709 by the
// live transcode's chain (CORE-1744). The stream the signal is read from is
// mapped explicitly, so the tone-map decision always describes the stream
// FFmpeg encodes (CORE-1850). A source whose inventory records no video stream
// (scanned without a probe) is probed first, so an HDR source is not taken
// for SDR (CORE-1845).
func offlinePackTranscoder(runner videoConverter) offlinepack.Transcoder {
	return func(ctx context.Context, src, dst, quality string, streams []store.MediaFileStream, onProgress func(offlinepack.TranscodeProgress)) error {
		profile, err := offlinePackProfile(quality, streams)
		if err != nil {
			return err
		}
		var probedDuration time.Duration
		video, ok := packVideoStream(streams)
		if !ok {
			probe, err := runner.Probe(ctx, src)
			if err != nil {
				return fmt.Errorf("probe offline pack source: %w", err)
			}
			if probe.DurationSeconds > 0 {
				probedDuration = time.Duration(probe.DurationSeconds) * time.Second
			}
			video, ok = packVideoStream(probedVideoStreams(probe.Streams))
		} else if onProgress != nil {
			probe, err := runner.Probe(ctx, src)
			if errors.Is(err, ffmpeg.ErrGroupSurvived) {
				// A surviving ffprobe group is fatal supervision state, not an
				// unavailable optional duration (CORE-3560).
				return fmt.Errorf("probe offline pack duration: %w", err)
			}
			if err == nil && probe.DurationSeconds > 0 {
				probedDuration = time.Duration(probe.DurationSeconds) * time.Second
			}
		}
		if ok {
			signal := playback.VideoSignalFromStreams([]store.MediaFileStream{video})
			profile = profile.WithSourceVideo(signal.ColorTransfer, signal.DoViProfile).WithSourceVideoStream(video.Index)
		}
		if onProgress != nil {
			if progressRunner, ok := runner.(progressVideoConverter); ok {
				return progressRunner.ConvertWithProgress(ctx, src, dst, profile, func(p ffmpeg.ConvertProgress) {
					onProgress(offlinepack.TranscodeProgress{
						OutTime:  p.OutTime,
						Duration: probedDuration,
						Speed:    p.Speed,
					})
				})
			}
		}
		return runner.Convert(ctx, src, dst, profile)
	}
}

// offlinePackPipeTranscoder adapts the FFmpeg runner to the offline pack
// service's PipeTranscoder for Encrypted Libraries (ADR-0235): FFmpeg reads the
// decrypted source from the loopback endpoint and writes a fragmented MP4 to
// stdout under the same presets as offlinePackTranscoder.
func offlinePackPipeTranscoder(runner pipeTranscoder) offlinepack.PipeTranscoder {
	return func(ctx context.Context, input encderiv.Input, stdout io.Writer, quality string, streams []store.MediaFileStream) error {
		profile, err := offlinePackProfile(quality, streams)
		if err != nil {
			return err
		}
		if video, ok := packVideoStream(streams); ok {
			signal := playback.VideoSignalFromStreams([]store.MediaFileStream{video})
			profile = profile.WithSourceVideo(signal.ColorTransfer, signal.DoViProfile).WithSourceVideoStream(video.Index)
		}
		return runner.TranscodeToPipe(ctx, ffmpeg.PipeInput{URL: input.URL, Secret: input.Secret}, profile, stdout)
	}
}

// packVideoStream picks the video stream a pack transcode encodes: the first
// one flagged default, else the first video stream. A source that pairs a
// Dolby Vision profile 5 stream with an SDR default then encodes the SDR
// stream instead of refusing on the stream it would not have used.
func packVideoStream(streams []store.MediaFileStream) (store.MediaFileStream, bool) {
	first, found := store.MediaFileStream{}, false
	for _, stream := range streams {
		if stream.Type != "video" {
			continue
		}
		if stream.Default {
			return stream, true
		}
		if !found {
			first, found = stream, true
		}
	}
	return first, found
}

// probedVideoStreams maps an on-demand probe's video streams onto the store's
// stream rows, keeping only what the pack transcode decides on. Embedded cover
// art is skipped, as the scan's inventory skips it.
func probedVideoStreams(streams []ffmpeg.ProbeStream) []store.MediaFileStream {
	var out []store.MediaFileStream
	for _, stream := range streams {
		if stream.Type != "video" || stream.AttachedPicture {
			continue
		}
		out = append(out, store.MediaFileStream{
			Index: stream.Index, Type: stream.Type, Codec: stream.Codec, Default: stream.Default,
			ColorTransfer: stream.ColorTransfer, ColorPrimaries: stream.ColorPrimaries,
			DoViProfile: stream.DoViProfile, DoViBLCompatID: stream.DoViBLCompatID,
		})
	}
	return out
}

// offlinePackPipeDurationProbe adapts the FFmpeg runner to the offline pack
// service's PipeDurationProbe: ffprobe measures the decrypted source from the
// same loopback endpoint, under the same confinement as the transcode.
func offlinePackPipeDurationProbe(runner pipeTranscoder) offlinepack.PipeDurationProbe {
	return func(ctx context.Context, input encderiv.Input) (time.Duration, error) {
		return runner.ProbePipeDuration(ctx, ffmpeg.PipeInput{URL: input.URL, Secret: input.Secret})
	}
}
