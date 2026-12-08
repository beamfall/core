package stalldiag

import (
	"slices"
	"time"
)

// Cause is a stall cause from the closed vocabulary clients localize.
type Cause string

const (
	CauseTranscodeSlow     Cause = "transcode-slow"
	CauseCPUSaturated      Cause = "cpu-saturated"
	CauseUploadSaturated   Cause = "upload-saturated"
	CauseBitrateOverPath   Cause = "bitrate-over-path"
	CauseServerUnavailable Cause = "server-unavailable"
	CauseServerSlow        Cause = "server-slow"
	CauseClient            Cause = "client"
)

// Evidence keys, a closed vocabulary.
const (
	EvidenceEncodeSpeed           = "encode-speed"
	EvidenceEncodeLeadSeconds     = "encode-lead-seconds"
	EvidenceCPUPercent            = "cpu-percent"
	EvidenceConcurrentTranscodes  = "concurrent-transcodes"
	EvidenceUploadBPS             = "upload-bps"
	EvidenceUploadCapacityBPS     = "upload-capacity-bps"
	EvidenceStreamBitrateBPS      = "stream-bitrate-bps"
	EvidenceRemoteStreams         = "remote-streams"
	EvidenceFailedChecks          = "failed-checks"
	EvidenceServerLatencyMS       = "server-latency-ms"
	EvidenceServerLatencyMedianMS = "server-latency-median-ms"
)

// Fix codes, a closed vocabulary.
const (
	FixEnableHardwareTranscode    = "enable-hardware-transcode"
	FixReduceConcurrentTranscodes = "reduce-concurrent-transcodes"
	FixPauseBackgroundWork        = "pause-background-work"
	FixLowerRemoteBitrate         = "lower-remote-bitrate"
	FixSetUploadCapacity          = "set-upload-capacity"
	FixUseWiredConnection         = "use-wired-connection"
	FixCheckServerLogs            = "check-server-logs"
	FixCheckStorage               = "check-storage"
	FixCheckClientNetwork         = "check-client-network"
	FixRestartClient              = "restart-client"
	FixTryAnotherClient           = "try-another-client"
)

// Evidence is one measured value behind a finding.
type Evidence struct {
	Key   string
	Value float64
}

// Finding is one candidate cause of an incident. Confidence is in [0, 1]
// when ConfidenceKnown.
type Finding struct {
	Cause           Cause
	Confidence      float64
	ConfidenceKnown bool
	Evidence        []Evidence
	Fixes           []string
}

// Analysis is an incident with its ranked findings.
type Analysis struct {
	Incident     Incident
	Findings     []Finding
	OtherStreams int
	// UploadCapacity is the configured upload capacity in bits per second,
	// or, when none is set, the peak this server sent in the timeline, in
	// which case UploadCapacityEstimated is true. Zero means unknown.
	UploadCapacity          float64
	UploadCapacityEstimated bool
}

// Settings tune analysis. UploadCapacity is the operator's upload capacity
// in bits per second; zero means unset.
type Settings struct {
	UploadCapacity float64
}

// Analysis thresholds.
const (
	slowEncodeSpeed      = 0.95
	verySlowEncodeSpeed  = 0.8
	starvedEncodeLead    = 10 * time.Second
	cpuSaturated         = 85.0
	cpuPegged            = 95.0
	uploadSaturatedRatio = 0.85
	remoteBitrateRatio   = 0.6
	remoteBitrateCeiling = 25_000_000
	localBitrateCeiling  = 80_000_000
	slowLatencyFloor     = time.Second
	slowLatencyRatio     = 4
)

// window is the slice of ticks an analysis reads: all of them for context
// and the near ones, from shortly before the stall to its end, for signals.
type window struct {
	all, near []Tick
}

func sliceWindow(ticks []Tick, inc Incident) window {
	var w window
	allFrom, allTo := inc.From.Add(-analysisLeadIn), inc.To.Add(analysisTrailOut)
	nearFrom := inc.From.Add(-nearLeadIn)
	for _, tk := range ticks {
		if tk.At.Before(allFrom) || tk.At.After(allTo) {
			continue
		}
		w.all = append(w.all, tk)
		if !tk.At.Before(nearFrom) && !tk.At.After(inc.To) {
			w.near = append(w.near, tk)
		}
	}
	return w
}

// Analyse ranks the likely causes of inc from the timeline.
func Analyse(t Timeline, inc Incident, s Settings) Analysis {
	w := sliceWindow(t.Ticks, inc)
	a := Analysis{Incident: inc}
	a.UploadCapacity, a.UploadCapacityEstimated = uploadCapacity(t.Ticks, s)

	var own []StreamSample
	others := map[StreamKey]struct{}{}
	for _, tk := range w.near {
		for _, st := range tk.Streams {
			if st.Stream == inc.Stream {
				own = append(own, st)
			} else {
				others[st.Stream] = struct{}{}
			}
		}
	}
	a.OtherStreams = len(others)
	remote := slices.ContainsFunc(own, func(st StreamSample) bool { return st.Remote })

	for _, f := range []func() (Finding, bool){
		func() (Finding, bool) { return transcodeFinding(own) },
		func() (Finding, bool) { return cpuFinding(w.near) },
		func() (Finding, bool) {
			return uploadFinding(w.near, remote, a.UploadCapacity, a.UploadCapacityEstimated)
		},
		func() (Finding, bool) { return bitrateFinding(own, remote, s.UploadCapacity) },
		func() (Finding, bool) { return unavailableFinding(w.near) },
		func() (Finding, bool) { return latencyFinding(w) },
	} {
		if finding, ok := f(); ok {
			a.Findings = append(a.Findings, finding)
		}
	}
	if !slices.ContainsFunc(a.Findings, func(f Finding) bool { return f.Confidence >= fallbackConfidence }) {
		a.Findings = append(a.Findings, Finding{
			Cause: CauseClient,
			Fixes: []string{FixCheckClientNetwork, FixRestartClient, FixTryAnotherClient},
		})
	}
	sortFindings(a.Findings)
	return a
}

func uploadCapacity(ticks []Tick, s Settings) (float64, bool) {
	if s.UploadCapacity > 0 {
		return s.UploadCapacity, false
	}
	var peak float64
	for _, tk := range ticks {
		if tk.Host.SentKnown {
			peak = max(peak, tk.Host.SentBitsPerSecond)
		}
	}
	return peak, peak > 0
}

func transcodeFinding(own []StreamSample) (Finding, bool) {
	speed, lead := -1.0, time.Duration(-1)
	for _, st := range own {
		if st.EncoderPaused {
			continue
		}
		if st.EncodeSpeedKnown && st.EncodeSpeed > 0 && (speed < 0 || st.EncodeSpeed < speed) {
			speed = st.EncodeSpeed
		}
		if st.EncodeLeadKnown && (lead < 0 || st.EncodeLead < lead) {
			lead = st.EncodeLead
		}
	}
	slow := speed >= 0 && speed < slowEncodeSpeed
	starved := lead >= 0 && lead < starvedEncodeLead
	var conf float64
	switch {
	case slow && starved:
		conf = 0.9
	case slow && speed < verySlowEncodeSpeed:
		conf = 0.85
	case slow:
		conf = 0.7
	case starved:
		conf = 0.6
	default:
		return Finding{}, false
	}
	f := Finding{
		Cause:           CauseTranscodeSlow,
		Confidence:      conf,
		ConfidenceKnown: true,
		Fixes:           []string{FixEnableHardwareTranscode, FixReduceConcurrentTranscodes},
	}
	if speed >= 0 {
		f.Evidence = append(f.Evidence, Evidence{EvidenceEncodeSpeed, speed})
	}
	if lead >= 0 {
		f.Evidence = append(f.Evidence, Evidence{EvidenceEncodeLeadSeconds, lead.Seconds()})
	}
	return f, true
}

func cpuFinding(near []Tick) (Finding, bool) {
	peak, known, transcodes := 0.0, false, 0
	for _, tk := range near {
		if tk.Host.CPUKnown {
			known = true
			peak = max(peak, tk.Host.CPUPercent)
		}
		n := 0
		for _, st := range tk.Streams {
			if st.Method == "transcode" {
				n++
			}
		}
		transcodes = max(transcodes, n)
	}
	if !known || peak < cpuSaturated {
		return Finding{}, false
	}
	conf := 0.5
	switch {
	case peak >= cpuPegged && transcodes > 0:
		conf = 0.8
	case transcodes > 0:
		conf = 0.65
	}
	fixes := []string{FixPauseBackgroundWork}
	if transcodes > 0 {
		fixes = []string{FixReduceConcurrentTranscodes, FixEnableHardwareTranscode, FixPauseBackgroundWork}
	}
	return Finding{
		Cause:           CauseCPUSaturated,
		Confidence:      conf,
		ConfidenceKnown: true,
		Evidence: []Evidence{
			{EvidenceCPUPercent, peak},
			{EvidenceConcurrentTranscodes, float64(transcodes)},
		},
		Fixes: fixes,
	}, true
}

func uploadFinding(near []Tick, remote bool, capacity float64, estimated bool) (Finding, bool) {
	if !remote || capacity <= 0 {
		return Finding{}, false
	}
	peak, remotes := 0.0, 0
	for _, tk := range near {
		if tk.Host.SentKnown {
			peak = max(peak, tk.Host.SentBitsPerSecond)
		}
		n := 0
		for _, st := range tk.Streams {
			if st.Remote {
				n++
			}
		}
		remotes = max(remotes, n)
	}
	if peak < uploadSaturatedRatio*capacity {
		return Finding{}, false
	}
	conf := 0.75
	fixes := []string{FixLowerRemoteBitrate}
	if estimated {
		conf -= 0.1
		fixes = append(fixes, FixSetUploadCapacity)
	}
	return Finding{
		Cause:           CauseUploadSaturated,
		Confidence:      conf,
		ConfidenceKnown: true,
		Evidence: []Evidence{
			{EvidenceUploadBPS, peak},
			{EvidenceUploadCapacityBPS, capacity},
			{EvidenceRemoteStreams, float64(remotes)},
		},
		Fixes: fixes,
	}, true
}

// bitrateFinding compares the stream's bitrate with the configured upload
// capacity only: against a capacity estimated from the peak sent, any busy
// stream would look over the path.
func bitrateFinding(own []StreamSample, remote bool, capacity float64) (Finding, bool) {
	bitrate := 0
	for _, st := range own {
		bitrate = max(bitrate, st.BitsPerSecond)
	}
	if bitrate <= 0 {
		return Finding{}, false
	}
	b := float64(bitrate)
	var conf float64
	var fixes []string
	switch {
	case remote && ((capacity > 0 && b > remoteBitrateRatio*capacity) || b > remoteBitrateCeiling):
		conf, fixes = 0.55, []string{FixLowerRemoteBitrate, FixCheckClientNetwork}
	case !remote && b > localBitrateCeiling:
		conf, fixes = 0.45, []string{FixUseWiredConnection, FixCheckClientNetwork}
	default:
		return Finding{}, false
	}
	ev := []Evidence{{EvidenceStreamBitrateBPS, b}}
	if remote && capacity > 0 {
		ev = append(ev, Evidence{EvidenceUploadCapacityBPS, capacity})
	}
	return Finding{Cause: CauseBitrateOverPath, Confidence: conf, ConfidenceKnown: true, Evidence: ev, Fixes: fixes}, true
}

func unavailableFinding(near []Tick) (Finding, bool) {
	failed := 0
	for _, tk := range near {
		if tk.Server.Known && !tk.Server.OK {
			failed++
		}
	}
	if failed == 0 {
		return Finding{}, false
	}
	return Finding{
		Cause:           CauseServerUnavailable,
		Confidence:      0.75,
		ConfidenceKnown: true,
		Evidence:        []Evidence{{EvidenceFailedChecks, float64(failed)}},
		Fixes:           []string{FixCheckServerLogs, FixCheckStorage},
	}, true
}

func latencyFinding(w window) (Finding, bool) {
	var all []time.Duration
	for _, tk := range w.all {
		if tk.Server.Known && tk.Server.OK {
			all = append(all, tk.Server.Latency)
		}
	}
	if len(all) < 3 {
		return Finding{}, false
	}
	var worst time.Duration
	for _, tk := range w.near {
		if tk.Server.Known && tk.Server.OK {
			worst = max(worst, tk.Server.Latency)
		}
	}
	slices.Sort(all)
	median := all[len(all)/2]
	if worst <= max(slowLatencyFloor, slowLatencyRatio*median) {
		return Finding{}, false
	}
	return Finding{
		Cause:           CauseServerSlow,
		Confidence:      0.5,
		ConfidenceKnown: true,
		Evidence: []Evidence{
			{EvidenceServerLatencyMS, float64(worst.Milliseconds())},
			{EvidenceServerLatencyMedianMS, float64(median.Milliseconds())},
		},
		Fixes: []string{FixCheckStorage, FixCheckServerLogs, FixPauseBackgroundWork},
	}, true
}
