package ffmpeg

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

const (
	interactiveMinWidth       = 640
	interactiveMaxWidth       = 1920
	interactiveMinHeight      = 360
	interactiveMaxHeight      = 1080
	interactiveMinVideoKbps   = 500
	interactiveMaxVideoKbps   = 20000
	interactiveMinAudioKbps   = 32
	interactiveMaxAudioKbps   = 256
	interactiveAudioChannels  = 2
	interactiveAudioRate      = 48000
	interactiveInputQueueSize = 1
)

// InteractiveCaptureFormat is the closed capture color/pixel format accepted
// by the first CORE-205 encoder-plan slice.
type InteractiveCaptureFormat string

// InteractiveCaptureSDRBT709Limited8Bit is canonical 8-bit, limited-range
// BT.709 YUV420P. HDR, wide-gamut, full-range and 10-bit inputs are refused.
const InteractiveCaptureSDRBT709Limited8Bit InteractiveCaptureFormat = "sdr-bt709-limited-8bit-yuv420p"

// InteractiveEncodeProfile is the closed first-slice H.264/Opus profile for
// CORE-205. It describes encoder input already captured at Width x Height; it
// does not name a source, output, packetizer, transport, runtime or emulator.
type InteractiveEncodeProfile struct {
	Width         int
	Height        int
	FPS           int
	VideoKbps     int
	AudioKbps     int
	OpusFrameMS   int
	CaptureFormat InteractiveCaptureFormat
}

// InteractiveEncodePlan is an immutable codec argument plan. The accessors
// clone their slices so a transport cannot mutate a plan after admission.
// Nothing in this type starts a process or chooses an output/muxer.
type InteractiveEncodePlan struct {
	profile  InteractiveEncodeProfile
	encoder  string
	hardware bool
	preInput []string
	video    []string
	audio    []string
}

// Profile is the validated capture shape this plan expects. A later capture
// slice must supply exactly this shape; this codec plan never inserts an
// implicit scaler or frame-rate converter that could add buffering.
func (p InteractiveEncodePlan) Profile() InteractiveEncodeProfile { return p.profile }

// VideoEncoder is the closed FFmpeg H.264 encoder selected for the plan.
func (p InteractiveEncodePlan) VideoEncoder() string { return p.encoder }

// Hardware reports whether VideoEncoder is a verified hardware encoder.
func (p InteractiveEncodePlan) Hardware() bool { return p.hardware }

// PreInputArgs returns options that must precede the capture input. Its
// thread_queue_size applies only to the immediately following video input
// packet queue; later spawn code must bound every other queue independently.
func (p InteractiveEncodePlan) PreInputArgs() []string { return slices.Clone(p.preInput) }

// VideoArgs returns codec/filter/rate arguments. It contains no output.
func (p InteractiveEncodePlan) VideoArgs() []string { return slices.Clone(p.video) }

// AudioArgs returns the low-delay Opus arguments. It contains no output.
func (p InteractiveEncodePlan) AudioArgs() []string { return slices.Clone(p.audio) }

// PlanInteractiveEncode builds a transport-free H.264/Opus plan. It reuses
// only a separate exact interactive recipe verdict together with the Runner's
// ordinary verified H.264 hardware selection and the operator's software-only
// policy. Ordinary Rendition/HLS settings are not mutated or reused because
// those may intentionally select buffered quality features.
//
//io:ignore — pure argument construction; no process, file or network I/O.
func (r *Runner) PlanInteractiveEncode(profile InteractiveEncodeProfile) (InteractiveEncodePlan, error) {
	if err := profile.validate(); err != nil {
		return InteractiveEncodePlan{}, err
	}

	policy := r.EncodePolicy()
	accel := HWAccel("")
	if !policy.SoftwareOnly && r.interactiveHW.Accel == r.hwAccel && r.interactiveHW.LowPower == r.hwLowPower {
		accel = r.interactiveHW.Accel
	}
	encoder := hwAccelVideoEncoder(accel, "h264")
	if _, reviewed := interactiveHardwareVideoArgs(accel); encoder == "" || !reviewed {
		accel = ""
		encoder = "libx264"
	}

	preInput := []string{
		"-nostdin",
		"-fflags", "nobuffer",
		"-max_delay", "0",
	}
	render := Rendition{VideoCodec: "h264"}.withHWAccel(accel)
	render.hwLowPower = accel != "" && r.interactiveHW.LowPower && hwAccelLowPowerCapable(accel)
	preInput = append(preInput, render.inputArgs()...)
	preInput = append(preInput, "-thread_queue_size", strconv.Itoa(interactiveInputQueueSize))

	video := interactiveVideoArgs(profile, render, encoder)
	audio := []string{
		"-c:a", "libopus",
		"-ar", strconv.Itoa(interactiveAudioRate),
		"-ac", strconv.Itoa(interactiveAudioChannels),
		"-b:a", strconv.Itoa(profile.AudioKbps) + "k",
		"-application", "lowdelay",
		"-frame_duration", strconv.Itoa(profile.OpusFrameMS),
		"-vbr", "constrained",
		"-compression_level", "5",
	}
	return InteractiveEncodePlan{
		profile:  profile,
		encoder:  encoder,
		hardware: accel != "",
		preInput: slices.Clip(preInput),
		video:    slices.Clip(video),
		audio:    slices.Clip(audio),
	}, nil
}

func (p InteractiveEncodeProfile) validate() error {
	switch {
	case p.Width < interactiveMinWidth || p.Width > interactiveMaxWidth || p.Width%2 != 0:
		return fmt.Errorf("ffmpeg interactive encode: width must be an even integer from %d to %d", interactiveMinWidth, interactiveMaxWidth)
	case p.Height < interactiveMinHeight || p.Height > interactiveMaxHeight || p.Height%2 != 0:
		return fmt.Errorf("ffmpeg interactive encode: height must be an even integer from %d to %d", interactiveMinHeight, interactiveMaxHeight)
	case p.FPS != 30 && p.FPS != 60:
		return errors.New("ffmpeg interactive encode: fps must be 30 or 60")
	case p.VideoKbps < interactiveMinVideoKbps || p.VideoKbps > interactiveMaxVideoKbps:
		return fmt.Errorf("ffmpeg interactive encode: video bitrate must be from %d to %d kbps", interactiveMinVideoKbps, interactiveMaxVideoKbps)
	case p.AudioKbps < interactiveMinAudioKbps || p.AudioKbps > interactiveMaxAudioKbps:
		return fmt.Errorf("ffmpeg interactive encode: audio bitrate must be from %d to %d kbps", interactiveMinAudioKbps, interactiveMaxAudioKbps)
	case p.OpusFrameMS != 5 && p.OpusFrameMS != 10:
		return errors.New("ffmpeg interactive encode: Opus frame duration must be 5 or 10 milliseconds")
	case p.CaptureFormat != InteractiveCaptureSDRBT709Limited8Bit:
		return errors.New("ffmpeg interactive encode: capture must be 8-bit limited-range BT.709 YUV420P")
	default:
		return nil
	}
}

func interactiveVideoArgs(profile InteractiveEncodeProfile, render Rendition, encoder string) []string {
	frameBufferKbps := max((profile.VideoKbps+profile.FPS-1)/profile.FPS, 1)
	args := []string{"-c:v", encoder}
	if filters := render.encoderIngestFilters(ToneMapChain{}); len(filters) > 0 {
		args = append(args, "-vf", strings.Join(filters, ","))
	}
	if render.hwAccel == "" {
		args = append(args,
			"-preset", "veryfast",
			"-tune", "zerolatency",
			"-pix_fmt", "yuv420p",
			"-x264-params", fmt.Sprintf("bframes=0:rc-lookahead=0:sync-lookahead=0:keyint=%d:min-keyint=%d:scenecut=0", profile.FPS, profile.FPS),
		)
	} else if hardwareArgs, ok := interactiveHardwareVideoArgs(render.hwAccel); ok {
		args = append(args, render.lowPowerArgs()...)
		args = append(args, hardwareArgs...)
	}
	return append(args,
		"-fps_mode", "passthrough",
		"-flags", "low_delay",
		"-profile:v", "high",
		"-level:v", "4.2",
		"-color_primaries", "bt709",
		"-color_trc", "bt709",
		"-colorspace", "bt709",
		"-color_range", "tv",
		"-g", strconv.Itoa(profile.FPS),
		"-keyint_min", strconv.Itoa(profile.FPS),
		"-sc_threshold", "0",
		"-bf", "0",
		"-b:v", strconv.Itoa(profile.VideoKbps)+"k",
		"-maxrate", strconv.Itoa(profile.VideoKbps)+"k",
		"-bufsize", strconv.Itoa(frameBufferKbps)+"k",
	)
}

func interactiveHardwareVideoArgs(accel HWAccel) ([]string, bool) {
	switch accel {
	case HWAccelNVENC:
		return []string{"-preset", "p1", "-tune", "ull", "-rc", "cbr", "-zerolatency", "1", "-delay", "0", "-rc-lookahead", "0", "-forced-idr", "1"}, true
	case HWAccelQSV:
		return []string{"-preset", "veryfast", "-look_ahead", "0", "-low_delay_brc", "1", "-async_depth", "1", "-forced_idr", "1"}, true
	case HWAccelVAAPI:
		return []string{"-rc_mode", "CBR", "-async_depth", "1"}, true
	case HWAccelVideoToolbox:
		return []string{"-realtime", "1", "-prio_speed", "1", "-constant_bit_rate", "1"}, true
	case HWAccelAMF:
		return []string{"-usage", "ultralowlatency", "-quality", "speed", "-rc", "cbr", "-preanalysis", "0", "-forced_idr", "1"}, true
	default:
		return nil, false
	}
}
