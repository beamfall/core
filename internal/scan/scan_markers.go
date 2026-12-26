package scan

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

const partBoundaryMarkerMethod = store.PartBoundaryMarkerMethod

// groupMarkerMethods are the Marker methods derived from a grouped Media's
// whole Part list. The store drops them when the membership changes.
var groupMarkerMethods = []string{partBoundaryMarkerMethod, store.ChapterImportMarkerMethod}

func partMarkerTitle(parser FilenameParser, path string, probe ParseProbe) string {
	if titler, ok := parser.(PartMarkerTitler); ok {
		if title := strings.TrimSpace(titler.PartMarkerTitle(path, probe)); title != "" {
			return title
		}
	}
	return titleFromPath(path)
}

// parsedMediaTitle is the Media title for a parsed file: the parser's
// per-file title when it supplies one, else the parsed title.
func parsedMediaTitle(parser FilenameParser, path string, probe ParseProbe, parsedTitle string) string {
	if titler, ok := parser.(MediaTitler); ok {
		if title := strings.TrimSpace(titler.MediaTitle(path, probe)); title != "" {
			return title
		}
	}
	return parsedTitle
}

// An unchanged group can reuse the persisted timeline. Fresh probes,
// regrouping, and legacy rows without a precise total rebuild it.
func ensurePartBoundaryMarkers(ctx context.Context, st *store.Store, prober Prober, parser FilenameParser, parts []parsedPartImport, media store.Media, files []store.MediaFile, observedAt time.Time) error {
	return ensurePartBoundaryMarkersInRoot(ctx, "", nil, st, prober, parser, parts, media, files, observedAt)
}

func ensurePartBoundaryMarkersInRoot(ctx context.Context, rootDir string, approved *approvedScanDirs, st *store.Store, prober Prober, parser FilenameParser, parts []parsedPartImport, media store.Media, files []store.MediaFile, observedAt time.Time) error {
	multiPart := len(parts) > 1
	anyProbed := false
	for _, part := range parts {
		if part.probed {
			anyProbed = true
			break
		}
	}
	if !anyProbed && media.MultiPartDurationMillis > 0 {
		return nil
	}
	mediaID, mediaDuration := media.ID, media.DurationSeconds
	filter := store.LibraryFilter{AllLibraries: true, Revealed: true}
	if !anyProbed && (!multiPart || prober == nil) {
		hintTotal, allHintsKnown := summedPartImportDuration(parts)
		existing, err := st.MarkersForMedia(ctx, mediaID, filter)
		if err != nil {
			return err
		}
		partMarkers := 0
		embeddedMarkers := 0
		partEnd := 0
		chapterEnd := 0
		for _, marker := range existing {
			endSec := 0
			if marker.EndSeconds != nil {
				endSec = int(math.Round(*marker.EndSeconds))
			}
			switch marker.Method {
			case partBoundaryMarkerMethod:
				partMarkers++
				if endSec > partEnd {
					partEnd = endSec
				}
			case store.ChapterImportMarkerMethod:
				embeddedMarkers++
				if endSec > chapterEnd {
					chapterEnd = endSec
				}
			}
		}
		switch {
		case embeddedMarkers > 0:
			if allHintsKnown && hintTotal > 0 {
				if mediaDuration != hintTotal {
					if _, err := st.SetMultiPartMediaDuration(ctx, mediaID, hintTotal); err != nil {
						return err
					}
				}
				return nil
			}
			if mediaDuration > 0 && (chapterEnd == 0 || mediaDuration >= chapterEnd) {
				return nil
			}
			if prober == nil {
				if chapterEnd > mediaDuration {
					if _, err := st.SetMultiPartMediaDuration(ctx, mediaID, chapterEnd); err != nil {
						return err
					}
				}
				return nil
			}
		case partMarkers == len(parts):
			target := 0
			if allHintsKnown && hintTotal > 0 {
				target = hintTotal
			} else if partEnd > mediaDuration {
				target = partEnd
			}
			if target > 0 && mediaDuration != target {
				if _, err := st.SetMultiPartMediaDuration(ctx, mediaID, target); err != nil {
					return err
				}
			}
			if multiPart {
				return nil
			}
			// A cue sheet can arrive after the audio it describes was
			// catalogued, like any other sidecar.
			chapters := cueMarkersForPartInRoot(rootDir, approved, parts[0].imported.Path, int64(max(target, mediaDuration))*1000)
			if len(chapters) == 0 {
				return nil
			}
			if err := st.ReplaceDetectedMarkers(ctx, mediaID, partBoundaryMarkerMethod, nil, filter, observedAt); err != nil {
				return err
			}
			return st.ReplaceDetectedMarkers(ctx, mediaID, store.ChapterImportMarkerMethod, chapters, filter, observedAt)
		}
	}

	prepared := append([]parsedPartImport(nil), parts...)
	hasEmbeddedChapters := false
	for i := range prepared {
		part := &prepared[i]
		if !part.probed {
			if prober == nil {
				return nil
			}
			// Re-verify confinement immediately before ffprobe execve (residual
			// check-to-execve window remains because cross-platform ffprobe
			// accepts a path rather than a Go fd).
			if rootDir != "" {
				if f, err := openRegularScanFileInRoot(rootDir, approved, part.imported.Path); err != nil {
					slog.Warn("scan: part-boundary marker probe refused", "path", part.imported.Path, "error", err.Error())
					return nil
				} else {
					_ = f.Close()
				}
			}
			probeCtx, probeCancel := context.WithTimeout(ctx, probeTimeout)
			probe, err := prober.Probe(probeCtx, part.imported.Path)
			probeCancel()
			if err != nil {
				slog.Warn("scan: part-boundary marker probe failed", "path", part.imported.Path, "error", err.Error())
				return nil
			}
			part.imported.DurationSecondsHint = probe.DurationSeconds
			part.durationMillis = partDurationMillis(probe)
			part.probeChapters = append([]ffmpeg.ProbeChapter(nil), probe.Chapters...)
			part.markerTitle = partMarkerTitle(parser, part.imported.Path, ParseProbe{
				HasVideo:        probe.HasVideo,
				HasAudio:        probe.AudioCodec != "",
				DurationSeconds: probe.DurationSeconds,
				Tags:            probe.Tags,
			})
			part.probed = true
		}
		if len(part.probeChapters) > 0 {
			hasEmbeddedChapters = true
		}
		if !multiPart {
			part.durationMillis = int64(part.imported.DurationSecondsHint) * 1000
		}
		if part.durationMillis <= 0 {
			return nil
		}
	}
	chapters, boundaries, totalMillis := markersFromParts(prepared, hasEmbeddedChapters)
	if multiPart {
		return st.ReplaceMultiPartTimeline(ctx, mediaID, files, totalMillis, chapters, boundaries, observedAt)
	}
	hasChapters := hasEmbeddedChapters
	if !hasEmbeddedChapters {
		if cueMarkers := cueMarkersForPartInRoot(rootDir, approved, prepared[0].imported.Path, prepared[0].durationMillis); len(cueMarkers) > 0 {
			chapters = cueMarkers
			hasChapters = true
		}
	}
	method, otherMethod, markers := partBoundaryMarkerMethod, store.ChapterImportMarkerMethod, boundaries
	if hasChapters {
		method, otherMethod, markers = otherMethod, method, chapters
	}
	if err := st.ReplaceDetectedMarkers(ctx, mediaID, otherMethod, nil, filter, observedAt); err != nil {
		return err
	}
	return st.ReplaceDetectedMarkers(ctx, mediaID, method, markers, filter, observedAt)
}

// cueMarkersForPart is cueChaptersForPart with a refused cue sheet logged and
// read as none.
func cueMarkersForPartInRoot(rootDir string, approved *approvedScanDirs, path string, durationMillis int64) []store.Marker {
	markers, err := cueChaptersForPartInRoot(rootDir, approved, path, durationMillis)
	if err != nil {
		slog.Warn("scan: cue sheet refused", "path", cuePathForPart(path), "error", err.Error())
		return nil
	}
	return markers
}

func partDurationMillis(probe ffmpeg.Probe) int64 {
	if probe.ExactDurationSeconds > 0 {
		return int64(math.Round(probe.ExactDurationSeconds * 1000))
	}
	return int64(probe.DurationSeconds) * 1000
}

func markersFromParts(parts []parsedPartImport, hasEmbeddedChapters bool) (chapters, boundaries []store.Marker, totalMillis int64) {
	boundaries = make([]store.Marker, len(parts))
	var offsetMillis int64
	for i, part := range parts {
		start := float64(offsetMillis) / 1000
		offsetMillis += part.durationMillis
		if len(part.probeChapters) > 0 {
			for _, chapter := range part.probeChapters {
				end := start + chapter.EndSeconds
				chapters = append(chapters, store.Marker{
					Title: chapter.Title, StartSeconds: start + chapter.StartSeconds, EndSeconds: &end,
				})
			}
			continue
		}
		title := ""
		if !hasEmbeddedChapters {
			title = strings.TrimSpace(part.markerTitle)
		}
		if title == "" {
			title = fmt.Sprintf("Part %d", i+1)
		}
		end := float64(offsetMillis) / 1000
		boundaries[i] = store.Marker{Title: title, StartSeconds: start, EndSeconds: &end}
	}
	return chapters, boundaries, offsetMillis
}

func summedPartImportDuration(parts []parsedPartImport) (int, bool) {
	if len(parts) == 0 {
		return 0, false
	}
	total := 0
	for _, part := range parts {
		if part.imported.DurationSecondsHint <= 0 {
			return 0, false
		}
		total += part.imported.DurationSecondsHint
	}
	return total, true
}

func markersFromProbeChapters(chapters []ffmpeg.ProbeChapter) []store.Marker {
	out := make([]store.Marker, 0, len(chapters))
	for _, chapter := range chapters {
		end := chapter.EndSeconds
		out = append(out, store.Marker{
			Title:        chapter.Title,
			StartSeconds: chapter.StartSeconds,
			EndSeconds:   &end,
		})
	}
	return out
}
