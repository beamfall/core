package playback

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/beamfall/core/internal/ffmpeg"
)

var errNoLegalVideoRung = errors.New("playback: codec bitrate cap leaves no legal video rung")

// Rung is one advertised HLS rendition (ADR-0010 §8: honest ABR). The ladder
// is a small fixed vocabulary; what varies per Media is which rungs the
// source can honestly back — a rung is advertised only at or below the
// source height, never upscaled. Bandwidth is the peak rate the master
// playlist declares: the encoder's maxrate ceiling plus audio, so the
// advertisement is an upper bound the server actually enforces.
//
// CopyVideo marks the audio-only-transcode rung: the video
// stream is muxed through untouched and only the audio is transcoded. It
// carries no Height/VideoKbps ceiling — a copied stream keeps the source
// dimensions and bitrate by construction — so the rung is advertised at the
// source size.
type Rung struct {
	shortSegments bool // live UHD ladder, including its lower variants
	ID            string
	Codec         string // empty = h264
	Height        int    // 0 = encode at source size (dimensions unknown)
	MaxWidth      int    // bounding-box width for landscape/scope aspect ratios; 0 = height-only
	Width         int    // 0 = unknown; derived from the source aspect when known
	VideoKbps     int
	Bandwidth     int  // peak bits/s for #EXT-X-STREAM-INF BANDWIDTH
	CopyVideo     bool // true = -c:v copy + audio transcode (no video re-encode)
	AudioOnly     bool // true = audio-only encode (no video stream at all)
}

// h264LadderRungs is the software-safe rung vocabulary, best first.
var h264LadderRungs = []Rung{
	{ID: "1080p", Height: 1080, MaxWidth: 1920, VideoKbps: 8000},
	{ID: "720p", Height: 720, MaxWidth: 1280, VideoKbps: 4000},
	{ID: "480p", Height: 480, MaxWidth: 854, VideoKbps: 1500},
}

// hevcLadderRungs is offered only when the client declares HEVC and the server
// has a verified hardware encoder, so 4K transcodes never fall onto libx265.
var hevcLadderRungs = []Rung{
	{ID: "2160p-hevc", Codec: "hevc", Height: 2160, MaxWidth: 3840, VideoKbps: 25000},
	{ID: "1440p-hevc", Codec: "hevc", Height: 1440, MaxWidth: 2560, VideoKbps: 16000},
}

// Only replace HD tiers that cannot fit at the H.264 target. Rates are
// video-only. Admission always includes the selected audio and mux allowance.
var efficientHD = []Rung{
	{ID: "1080p-hevc", Codec: "hevc", Height: 1080, MaxWidth: 1920, VideoKbps: 5000},
	{ID: "1080p-av1", Codec: "av1", Height: 1080, MaxWidth: 1920, VideoKbps: 4000},
	{ID: "720p-hevc", Codec: "hevc", Height: 720, MaxWidth: 1280, VideoKbps: 2500},
	{ID: "720p-av1", Codec: "av1", Height: 720, MaxWidth: 1280, VideoKbps: 2000},
}

type ladderCaps struct {
	HD1080Codec     string
	HD720Codec      string
	ClientMaxHeight int
	H264MaxBitrate  int
	HEVC            bool
	HEVCMaxHeight   int
	HEVCMaxBitrate  int
	// CopyPeakBPS/CopyPeakAlgorithm are the measured copy-video segment peak
	// (bits/s) and the analyzer version that produced it; zero means unmeasured.
	CopyPeakBPS       int64
	CopyPeakAlgorithm int
}

// sourceRungID names the single rung offered when the source dimensions are
// unknown: encode at source size under the top ladder bitrate ceiling — the
// one claim that cannot upscale by construction.
const sourceRungID = "source"

// audioCopyRungID names the single rung offered for the audio-only-transcode
// case: the video is copied through and only the audio is
// transcoded, so it is the lone rung the master advertises — there is no
// resolution ladder to climb when the video is never re-encoded.
const audioCopyRungID = "audio-copy"

// audioOnlyRungID names the single rung of an audio-only stream.
const audioOnlyRungID = "audio"

// audioOnlyRung is the single rung an audio-only stream offers: an
// audio-class Media (whose only picture is embedded art) or an adjusted audio
// stream. No video is encoded, so there is no resolution ladder and no
// RESOLUTION attribute. Bandwidth is the peak of the audio the stream carries
// (audioOnlyBandwidth, CORE-1849); a non-positive value falls back to the
// stereo-AAC-and-mux allowance.
func audioOnlyRung(bandwidth int) Rung {
	if bandwidth <= 0 {
		bandwidth = bandwidthFor(0)
	}
	return Rung{ID: audioOnlyRungID, AudioOnly: true, Bandwidth: bandwidth}
}

// audioCopyRungFor builds the copy-video rung from measured evidence: the
// segment peak of the copied video plus the configured audio budget, saturating
// at MaxInt. It reports false when evidence is absent, non-positive or from
// another analyzer version, so a caller can never advertise a guess.
func audioCopyRungFor(audio ffmpeg.AudioProfile, adjusted bool, caps ladderCaps) (Rung, bool) {
	if caps.CopyPeakBPS <= 0 || caps.CopyPeakAlgorithm != ffmpeg.CopyPeakAlgorithmVersion {
		return Rung{}, false
	}
	return Rung{ID: audioCopyRungID, CopyVideo: true, Bandwidth: saturatingBandwidth(caps.CopyPeakBPS, encodedAudioMuxBudget(audio, adjusted))}, true
}

func saturatingBandwidth(videoBPS int64, audioBudget int) int {
	if audioBudget < 0 || videoBPS > int64(math.MaxInt)-int64(audioBudget) {
		return math.MaxInt
	}
	return int(videoBPS) + audioBudget
}

const (
	// audioMuxOverhead is the established fMP4/HLS container and segmentation
	// allowance above the configured encoded-audio rate.
	audioMuxOverhead = 128_000
	// audioMuxReserve is the exact zero-profile budget: FFmpeg's 192 kbit/s
	// stereo AAC target plus audioMuxOverhead. Keep this named constant for
	// persisted/precomputed validation that encodes the zero profile.
	audioMuxReserve = 320_000
	// legacyCopiedAudioMuxReserve preserves the copied-audio path until
	// CORE-220/CORE-222 provide measured source peak evidence. It must not be
	// presented as an encoded-audio calculation.
	legacyCopiedAudioMuxReserve = 256_000
)

// bandwidthFor converts a video maxrate ceiling into the peak stream rate
// advertised to clients: video plus a stereo-AAC-and-mux allowance.
func bandwidthFor(videoKbps int) int {
	return bandwidthForAudio(videoKbps, ffmpeg.AudioProfile{}, false)
}

// bandwidthForAudio returns the whole encoded variant peak: enforced video
// maxrate plus the exact audio target the FFmpeg command receives and the
// fMP4/HLS overhead allowance. Copy mode deliberately retains the old reserve
// until source packet/window evidence exists; that opaque compatibility value
// is not presented as a measured copied-media peak.
func bandwidthForAudio(videoKbps int, audio ffmpeg.AudioProfile, adjusted bool) int {
	audioBudget := encodedAudioMuxBudget(audio, adjusted)
	if videoKbps < 0 {
		return math.MaxInt
	}
	if videoKbps == 0 {
		return audioBudget
	}
	if videoKbps > math.MaxInt/1000 {
		return math.MaxInt
	}
	videoBits := videoKbps * 1000
	if videoBits > math.MaxInt-audioBudget {
		return math.MaxInt
	}
	return videoBits + audioBudget
}

func encodedAudioMuxBudget(audio ffmpeg.AudioProfile, adjusted bool) int {
	codec := strings.ToLower(strings.TrimSpace(audio.Codec))
	if codec == "" {
		codec = "aac"
	}
	if codec == "copy" && !adjusted {
		return legacyCopiedAudioMuxReserve
	}
	if codec == "copy" {
		codec = "aac"
	}
	channels, ok := ffmpeg.EncodedAudioChannels(codec, audio.Channels)
	if !ok {
		return math.MaxInt
	}
	kbps := ffmpeg.AudioBitrateKbps(codec, channels)
	if kbps <= 0 || kbps > (math.MaxInt-audioMuxOverhead)/1000 {
		return math.MaxInt
	}
	return kbps*1000 + audioMuxOverhead
}

// rungsFor returns the rungs the source can honestly back, best first, with no
// client-capability ceiling. A source below the lowest ladder rung gets a
// single rung at its own height; unknown dimensions get the single source rung.
// It is rungsForClient with the ceiling disabled — the existing callers that
// have no client height in hand (the byte layer, which never sees the
// capability profile — see decide() in playback.go) keep their behaviour
// exactly.
func rungsFor(sourceWidth, sourceHeight int) []Rung {
	return rungsForClient(sourceWidth, sourceHeight, 0)
}

// rungsForClient returns the rungs that are *honest twice over*:
// at or below the source height (never upscaled) and at or below what the
// client can actually consume. clientMaxHeight is the decode ceiling the
// CapabilityProfile declares for the codec the transcode targets (the smallest
// VideoCodecCap.MaxHeight that applies); 0 means "no client ceiling" — an
// unknown or unconstrained client, judged on the source alone, identical to the
// prior source-only behaviour.
//
// The never-upscale rule still wins: a rung is dropped if it exceeds either
// bound. When the two bounds together rule out every ladder rung — a tiny
// source, or a client whose ceiling sits below the lowest ladder rung — the
// floor is a single rung at min(source, ceiling), so the client is always
// offered exactly one rendition it can both receive (honest to the source) and
// play (honest to its capability), never zero.
func rungsForClient(sourceWidth, sourceHeight, clientMaxHeight int) []Rung {
	return rungsForLadder(sourceWidth, sourceHeight, ladderCaps{ClientMaxHeight: clientMaxHeight})
}

func rungsForLadder(sourceWidth, sourceHeight int, caps ladderCaps) []Rung {
	return rungsForLadderAudio(sourceWidth, sourceHeight, caps, ffmpeg.AudioProfile{}, false)
}

func rungsForLadderAudio(sourceWidth, sourceHeight int, caps ladderCaps, audio ffmpeg.AudioProfile, adjusted bool) []Rung {
	if sourceHeight <= 0 {
		rung, ok := unknownDimensionRungAudio(caps, audio, adjusted)
		if !ok {
			return nil
		}
		return []Rung{rung}
	}
	var rungs []Rung
	for _, rung := range efficientHD {
		codec := caps.HD720Codec
		if rung.Height == 1080 {
			codec = caps.HD1080Codec
		}
		if codec != rung.Codec {
			continue
		}
		height := fittedRungHeight(sourceWidth, sourceHeight, rung, sourceHeight)
		if height == 0 {
			continue
		}
		rung.Height = height
		rung.Width = rungWidth(sourceWidth, sourceHeight, height)
		rung.Bandwidth = bandwidthForAudio(rung.VideoKbps, audio, adjusted)
		rungs = append(rungs, rung)
	}
	for _, rung := range ladderVocabulary(caps.HEVC) {
		ceiling := sourceHeight
		switch rung.Codec {
		case "hevc":
			if caps.HEVCMaxHeight > 0 && caps.HEVCMaxHeight < ceiling {
				ceiling = caps.HEVCMaxHeight
			}
		default:
			if caps.ClientMaxHeight > 0 && caps.ClientMaxHeight < ceiling {
				ceiling = caps.ClientMaxHeight
			}
		}
		fitHeight := fittedRungHeight(sourceWidth, sourceHeight, rung, ceiling)
		if fitHeight <= 0 {
			continue // never advertise above the source or the client ceiling
		}
		bandwidth := bandwidthForAudio(rung.VideoKbps, audio, adjusted)
		if maxBitrate := rungMaxBitrate(caps, rung.Codec); maxBitrate > 0 && bandwidth > maxBitrate {
			continue
		}
		rung.Height = fitHeight
		rung.Width = rungWidth(sourceWidth, sourceHeight, rung.Height)
		rung.Bandwidth = bandwidth
		rungs = append(rungs, rung)
	}
	if len(rungs) == 0 {
		floor, ceiling, ok := capFittingFloor(caps, audio, adjusted)
		if !ok {
			return nil
		}
		ceiling = boundedHeight(sourceWidth, sourceHeight, floor.MaxWidth, ceiling)
		if ceiling == 0 {
			return nil
		}
		floor.Height = ceiling
		floor.Width = rungWidth(sourceWidth, sourceHeight, ceiling)
		if floor.Codec == "" {
			floor.ID = fmt.Sprintf("%dp", ceiling)
		}
		floor.Bandwidth = bandwidthForAudio(floor.VideoKbps, audio, adjusted)
		rungs = []Rung{floor}
	}
	return rungs
}

// fittedRungHeight returns the even output height for rung within the source
// and client ceiling. A scope/ultrawide source (e.g. 3840x1600 or 1920x800)
// qualifies for a tier by MaxWidth as well as Height, with Height clamped so
// the source is never upscaled and width never exceeds MaxWidth.
func fittedRungHeight(sourceWidth, sourceHeight int, rung Rung, ceiling int) int {
	if rung.Height > ceiling && ceiling < sourceHeight {
		return 0
	}
	if sourceHeight < rung.Height && (rung.MaxWidth <= 0 || sourceWidth < rung.MaxWidth || rung.Height > ceiling*2) {
		return 0
	}
	return boundedHeight(sourceWidth, sourceHeight, rung.MaxWidth, min(ceiling, rung.Height))
}

// ADR-0010 §8. FFmpeg scale=-2 rounds to the nearest even width. The
// midpoint at maxWidth+1 rounds up, so the height must stay strictly below it.
func boundedHeight(w, h, maxWidth, ceiling int) int {
	height := min(h, ceiling) &^ 1
	if w > 0 && maxWidth > 0 && rungWidth(w, h, height) > maxWidth {
		height = ((h*(maxWidth+1) - 1) / w) &^ 1
	}
	if w > 0 && rungWidth(w, h, height) == 0 {
		return 0
	}
	return height
}

// unknownDimensionRung is the single rung offered when the source dimensions
// were never probed. With no ceiling it is the unbounded source rung, exactly
// as before. With one, the rung is bounded at that ceiling instead — otherwise
// a probe-less file would ignore the ceiling entirely, which is the one place a
// height or bitrate cap could silently fail to reach the encoder. The rung is
// built by copying the WHOLE selected Rung value so its Codec survives; a
// field-by-field literal would turn a selected HEVC rung into an H.264 encode.
// Its Height is an upper bound for the encoder, never an advertised measured
// size — see advertisedRungHeight.
func unknownDimensionRung(caps ladderCaps) Rung {
	rung, _ := unknownDimensionRungAudio(caps, ffmpeg.AudioProfile{}, false)
	return rung
}

func unknownDimensionRungAudio(caps ladderCaps, audio ffmpeg.AudioProfile, adjusted bool) (Rung, bool) {
	if caps.ClientMaxHeight <= 0 && caps.H264MaxBitrate <= 0 && caps.HEVCMaxHeight <= 0 && caps.HEVCMaxBitrate <= 0 {
		top := h264LadderRungs[0]
		return Rung{ID: sourceRungID, VideoKbps: top.VideoKbps, Bandwidth: bandwidthForAudio(top.VideoKbps, audio, adjusted)}, true
	}
	rung, ceiling, ok := bestRungWithinCapsAudio(caps, audio, adjusted)
	if !ok {
		return Rung{}, false
	}
	rung.ID = fmt.Sprintf("%dp", ceiling)
	rung.Height = ceiling
	rung.Width = 0
	rung.Bandwidth = bandwidthForAudio(rung.VideoKbps, audio, adjusted)
	return rung, true
}

// bestRungWithinCaps returns the best ladder rung at or below the applicable
// ceiling, plus that ceiling. When no fixed rung fits, it returns a synthesized
// cap-fitting floor; if audio and muxing leave no positive video budget, its
// zero result makes the caller fail closed.
func bestRungWithinCaps(caps ladderCaps) (Rung, int) {
	rung, ceiling, _ := bestRungWithinCapsAudio(caps, ffmpeg.AudioProfile{}, false)
	return rung, ceiling
}

func bestRungWithinCapsAudio(caps ladderCaps, audio ffmpeg.AudioProfile, adjusted bool) (Rung, int, bool) {
	for _, rung := range ladderVocabulary(caps.HEVC) {
		ceiling := rung.Height
		switch rung.Codec {
		case "hevc":
			if caps.HEVCMaxHeight > 0 && caps.HEVCMaxHeight < ceiling {
				ceiling = caps.HEVCMaxHeight
			}
		default:
			if caps.ClientMaxHeight > 0 && caps.ClientMaxHeight < ceiling {
				ceiling = caps.ClientMaxHeight
			}
		}
		if rung.Height <= ceiling && (rungMaxBitrate(caps, rung.Codec) <= 0 || bandwidthForAudio(rung.VideoKbps, audio, adjusted) <= rungMaxBitrate(caps, rung.Codec)) {
			return rung, ceiling, true
		}
	}
	return capFittingFloor(caps, audio, adjusted)
}

// capFittingFloor synthesizes the cheapest legal live rung after every fixed
// rung has been excluded. The decoder cap is a whole-variant ceiling, so its
// remaining video budget is calculated only after the selected audio and mux
// peak. A cap that cannot fund even 1 kbit/s of video has no legal video rung
// and fails closed instead of preserving an over-cap compatibility fallback.
func capFittingFloor(caps ladderCaps, audio ffmpeg.AudioProfile, adjusted bool) (Rung, int, bool) {
	type candidate struct {
		rung    Rung
		ceiling int
		cap     int
	}
	lowestH264 := h264LadderRungs[len(h264LadderRungs)-1]
	candidates := []candidate{{rung: lowestH264, ceiling: minPositive(lowestH264.Height, caps.ClientMaxHeight), cap: caps.H264MaxBitrate}}
	if caps.HEVC {
		lowestHEVC := hevcLadderRungs[len(hevcLadderRungs)-1]
		candidates = append(candidates, candidate{rung: lowestHEVC, ceiling: minPositive(lowestHEVC.Height, caps.HEVCMaxHeight), cap: caps.HEVCMaxBitrate})
	}
	for _, candidate := range candidates {
		candidate.ceiling &^= 1
		if candidate.ceiling == 0 {
			continue
		}
		videoKbps := candidate.rung.VideoKbps
		if candidate.cap > 0 {
			audioAndMux := bandwidthForAudio(0, audio, adjusted)
			if audioAndMux == math.MaxInt || candidate.cap <= audioAndMux {
				continue
			}
			videoKbps = (candidate.cap - audioAndMux) / 1000
			if videoKbps <= 0 {
				continue
			}
			if videoKbps > candidate.rung.VideoKbps {
				videoKbps = candidate.rung.VideoKbps
			}
		}
		candidate.rung.VideoKbps = videoKbps
		if candidate.cap <= 0 || bandwidthForAudio(videoKbps, audio, adjusted) <= candidate.cap {
			return candidate.rung, candidate.ceiling, true
		}
	}
	return Rung{}, 0, false
}

func minPositive(value, ceiling int) int {
	if ceiling > 0 && ceiling < value {
		return ceiling
	}
	return value
}

func rungMaxBitrate(caps ladderCaps, codec string) int {
	if codec == "hevc" {
		return caps.HEVCMaxBitrate
	}
	return caps.H264MaxBitrate
}

func ladderVocabulary(hevc bool) []Rung {
	if !hevc {
		return h264LadderRungs
	}
	rungs := make([]Rung, 0, len(hevcLadderRungs)+len(h264LadderRungs))
	rungs = append(rungs, hevcLadderRungs...)
	rungs = append(rungs, h264LadderRungs...)
	return rungs
}

// lowestRung returns the lowest (cheapest) rung of a best-first rung list — the
// last element, since rungsFor/rungsForClient emit rungs highest-first and
// always return at least one. It is the rung a capacity-degraded Watch-Party
// session is capped to (ADR-0010 §6 "drop to this quality"; PANEL-16): the
// cheapest honest encode the source can back, so the member keeps a stream
// rather than being refused at the cap.
func lowestRung(rungs []Rung) Rung {
	return rungs[len(rungs)-1]
}

func validateKnownRungID(id string, height int) error {
	if !cleanRungSegment(id) {
		return fmt.Errorf("playback rung %q is not a clean relative segment", id)
	}
	for _, rung := range efficientHD {
		if id == rung.ID {
			return nil
		}
	}
	for _, rung := range ladderVocabulary(true) {
		if id == rung.ID {
			return nil
		}
	}
	if id == sourceRungID || id == audioCopyRungID || id == ComposedRungID {
		return nil
	}
	if height > 0 && id == fmt.Sprintf("%dp", height) {
		return nil
	}
	return fmt.Errorf("playback rung %q is not known", id)
}

func cleanRungSegment(id string) bool {
	if id == "" || id == "." || id == ".." {
		return false
	}
	if strings.TrimSpace(id) != id {
		return false
	}
	if filepath.IsAbs(id) {
		return false
	}
	return !strings.ContainsAny(id, `/\`)
}

// Match FFmpeg's squarePixelsFilter before fitting the bounding box.
func (v VideoSignal) squareWidth(width int) int {
	if width <= 0 || v.SampleAspectRatio == "" || v.SampleAspectRatio == "1:1" {
		return width
	}
	a, b, ok := strings.Cut(v.SampleAspectRatio, ":")
	if !ok {
		return width
	}
	n, errN := strconv.ParseUint(a, 10, 31)
	d, errD := strconv.ParseUint(b, 10, 31)
	if errN != nil || errD != nil || n == 0 || d == 0 || uint64(width) > math.MaxInt32 {
		return width
	}
	result := uint64(width) * n / d &^ 1
	if result < 2 || result > math.MaxInt32 {
		return width
	}
	return int(result)
}

// rungWidth scales the source width to the rung height, rounded to the even
// pixel the encoder's scale=-2 produces; 0 when the source width is unknown.
func rungWidth(sourceWidth, sourceHeight, rungHeight int) int {
	if sourceWidth <= 0 || sourceHeight <= 0 {
		return 0
	}
	return ((sourceWidth*rungHeight + sourceHeight) / (2 * sourceHeight)) * 2
}
