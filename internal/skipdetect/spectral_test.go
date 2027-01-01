package skipdetect

import (
	"context"
	"errors"
	"math/rand/v2"
	"testing"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// noise returns seconds of unrelated, detailed sub-fingerprints.
func noise(seed uint64, seconds float64) []uint32 {
	rng := rand.New(rand.NewPCG(seed, ^seed)) // #nosec G404 -- deterministic test signature
	frames := make([]uint32, int(seconds*float64(spectralFramesPerWindow)))
	for i := range frames {
		for !spectralFrameDetailed(frames[i]) {
			frames[i] = rng.Uint32()
		}
	}
	return frames
}

// jitter flips up to two random bits per frame, as a re-encode does.
func jitter(seed uint64, frames []uint32) []uint32 {
	rng := rand.New(rand.NewPCG(seed, seed+1)) // #nosec G404 -- deterministic test signature
	out := append([]uint32(nil), frames...)
	for i := range out {
		flips := rng.IntN(3)
		if !spectralFrameDetailed(frames[i]) {
			continue // a re-encode keeps a lone tone's hash
		}
		for range flips {
			out[i] ^= 1 << rng.IntN(32)
		}
		if !spectralFrameDetailed(out[i]) {
			out[i] = frames[i]
		}
	}
	return out
}

func join(parts ...[]uint32) []uint32 {
	var out []uint32
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

type spectralSibling struct {
	title    string
	duration int
	frames   []uint32
}

// detectSpectral seeds ordered siblings, runs detection for the one at index
// target with the spectral detector, and returns its markers.
func detectSpectral(t *testing.T, target int, siblings ...spectralSibling) []store.Marker {
	t.Helper()
	st := storetest.Open(t)
	enable(t, st, "library-local")
	det := &fakeDetector{
		chaptersByPath:    map[string][]ffmpeg.Chapter{},
		fingerprintByPath: map[string][]float64{},
		framesByPath:      map[string][]uint32{},
	}
	var ids []store.MediaID
	for _, sib := range siblings {
		media, path := seedVideo(t, st, "library-local", sib.title, sib.duration)
		det.framesByPath[path] = sib.frames
		ids = append(ids, media.ID)
	}
	linkOrderedContainer(t, st, "library-local", "container-spectral", ids...)
	svc := &Service{store: st, detector: det, now: fixedClock()}
	if err := svc.DetectForMedia(context.Background(), ids[target]); err != nil {
		t.Fatalf("DetectForMedia: %v", err)
	}
	return markersOf(t, st, ids[target])
}

func wantSegment(t *testing.T, markers []store.Marker, kind string, start, end float64) {
	t.Helper()
	m, ok := segmentOfKind(markers, kind)
	if !ok {
		t.Fatalf("no %s segment; markers = %+v", kind, markers)
	}
	if m.EndSeconds == nil || m.StartSeconds != start || *m.EndSeconds != end {
		t.Fatalf("%s = [%v, %v], want [%v, %v]", kind, m.StartSeconds, m.EndSeconds, start, end)
	}
	if m.Method != MethodFingerprint || m.Confidence < fingerprintAutoApplyThreshold {
		t.Fatalf("%s method/confidence = %q/%v", kind, m.Method, m.Confidence)
	}
}

func wantNoSegment(t *testing.T, markers []store.Marker, kinds ...string) {
	t.Helper()
	for _, kind := range kinds {
		if m, ok := segmentOfKind(markers, kind); ok {
			t.Errorf("unexpected %s over [%v, %v]", kind, m.StartSeconds, m.EndSeconds)
		}
	}
}

// TestSpectralIntroAtDifferentTimes: the shared theme starts at 10 s in this
// Media (after a cold open) and at 4 s in its sibling, re-encoded. Loudness
// matching from window 0 cannot see it; the offset search finds it in both.
func TestSpectralIntroAtDifferentTimes(t *testing.T) {
	theme := noise(1, 30)
	a := spectralSibling{"cold-open-a", 1800, join(noise(2, 10), theme, noise(3, 1760))}
	b := spectralSibling{"cold-open-b", 1800, join(noise(4, 4), jitter(5, theme), noise(6, 1766))}
	wantSegment(t, detectSpectral(t, 0, a, b), "intro", 10, 40)
	wantSegment(t, detectSpectral(t, 1, a, b), "intro", 4, 34)
}

// TestSpectralIntroOffsetBySubWindowShift: the sibling's theme sits 3 frames
// (375 ms) off this Media's window grid; the run still covers the theme to
// within a window.
func TestSpectralIntroOffsetBySubWindowShift(t *testing.T) {
	theme := noise(1, 30)
	a := spectralSibling{"shift-a", 1800, join(noise(2, 12), theme, noise(3, 1758))}
	b := spectralSibling{"shift-b", 1800, join(noise(4, 6), noise(7, 3.0/8), jitter(5, theme), noise(6, 1764))}
	wantSegment(t, detectSpectral(t, 0, a, b), "intro", 12, 42)
}

func TestSpectralDifferentAudioDoesNotMatch(t *testing.T) {
	a := spectralSibling{"diff-a", 1800, noise(1, 1800)}
	b := spectralSibling{"diff-b", 1800, noise(2, 1800)}
	wantNoSegment(t, detectSpectral(t, 0, a, b), "intro", "credits")
}

// TestSpectralSharedSilenceDoesNotMatch: two files silent at the same time
// share no audio.
func TestSpectralSharedSilenceDoesNotMatch(t *testing.T) {
	silence := make([]uint32, 40*spectralFramesPerWindow)
	a := spectralSibling{"silent-a", 1800, join(silence, noise(1, 1760))}
	b := spectralSibling{"silent-b", 1800, join(silence, noise(2, 1760))}
	wantNoSegment(t, detectSpectral(t, 0, a, b), "intro", "credits")
}

// TestSpectralIdenticalFilesYieldNoIntro: a duplicate encode matches over the
// whole overlap, so no boundary was seen and nothing is written (CORE-3079).
func TestSpectralIdenticalFilesYieldNoIntro(t *testing.T) {
	frames := noise(1, 1800)
	a := spectralSibling{"dup-a", 1800, frames}
	b := spectralSibling{"dup-b", 1800, jitter(2, frames)}
	wantNoSegment(t, detectSpectral(t, 0, a, b), "intro", "credits")
}

// TestSpectralLongestRunWins: one sibling shares 20 s of the opening, another
// shares 26 s; the longer run is the intro.
func TestSpectralLongestRunWins(t *testing.T) {
	theme := noise(1, 26)
	a := spectralSibling{"long-a", 1800, join(noise(2, 5), theme, noise(3, 1769))}
	b := spectralSibling{"long-b", 1800, join(noise(4, 8), theme[:20*spectralFramesPerWindow], noise(5, 1772))}
	c := spectralSibling{"long-c", 1800, join(noise(6, 2), theme, noise(7, 1772))}
	wantSegment(t, detectSpectral(t, 0, a, b, c), "intro", 5, 31)
}

// TestSpectralCreditsBeforePostCreditsScene: credits shared at different
// distances from EOF (each file closes with its own scene) map onto this
// Media's timeline through the tail offset.
func TestSpectralCreditsBeforePostCreditsScene(t *testing.T) {
	credits := noise(1, 50)
	a := spectralSibling{"tail-a", 1800, join(noise(2, 1730), credits, noise(3, 20))}
	b := spectralSibling{"tail-b", 1900, join(noise(4, 1845), jitter(5, credits), noise(6, 5))}
	wantSegment(t, detectSpectral(t, 0, a, b), "credits", 1730, 1780)
}

// TestSpectralShortFileKeepsIntroAndCreditsApart: on a short file the head
// and tail regions both cover the whole runtime. The intro must come from the
// first half and the credits from the second, even when the intro is the
// longer shared run.
func TestSpectralShortFileKeepsIntroAndCreditsApart(t *testing.T) {
	theme, credits := noise(1, 25), noise(2, 18)
	episode := func(title string, seed uint64) spectralSibling {
		return spectralSibling{title, 111, join(noise(seed, 6), theme, noise(seed+1, 61), credits, noise(seed+2, 1))}
	}
	markers := detectSpectral(t, 1, episode("short-a", 10), episode("short-b", 20), episode("short-c", 30))
	wantSegment(t, markers, "intro", 6, 31)
	wantSegment(t, markers, "credits", 92, 110)
}

func TestSpectralSharedRunConfidence(t *testing.T) {
	theme := noise(1, 30)
	self := join(noise(2, 10), theme, noise(3, 60))
	run := spectralSharedRun(self, join(noise(4, 4), jitter(5, theme), noise(6, 60)), runLimits{maxWindows: maxIntroWindows, durationSeconds: 100})
	if run.startWindow != 10 || run.windows != 30 {
		t.Fatalf("run = %+v, want 30 windows from window 10", run)
	}
	if run.avgDiff > 1.5 || run.confidence() < fingerprintAutoApplyThreshold {
		t.Fatalf("re-encoded theme avgDiff = %.2f confidence = %.2f", run.avgDiff, run.confidence())
	}
	if run.windows >= run.compared {
		t.Fatalf("compared = %d does not exceed the run", run.compared)
	}
}

// constFrames returns seconds of one sub-fingerprint.
func constFrames(hash uint32, seconds float64) []uint32 {
	frames := make([]uint32, int(seconds*float64(spectralFramesPerWindow)))
	for i := range frames {
		frames[i] = hash
	}
	return frames
}

// CORE-3111 review: silence inside an otherwise identical pair breaks the
// match into runs shorter than the overlap, but the pair never diverges, so it
// is the same file and yields no intro.
func TestSpectralIdenticalBrokenBySilenceYieldNoIntro(t *testing.T) {
	frames := join(noise(1, 40), constFrames(ffmpeg.SpectralSilentFrame, 2), noise(2, 138))
	limits := runLimits{maxWindows: maxIntroWindows, durationSeconds: 1800}
	if run := spectralSharedRun(frames, jitter(3, frames), limits); run.windows != 0 {
		t.Fatalf("identical pair matched %+v", run)
	}
	markers := detectSpectral(t, 0,
		spectralSibling{"Silence 1", 1800, join(frames, noise(4, 1620))},
		spectralSibling{"Silence 2", 1800, join(jitter(5, frames), noise(6, 1620))},
	)
	wantNoSegment(t, markers, "intro")
}

// CORE-3111 review: a pure tone sets about one bit, so two different tones sit
// a few bits apart. Different low-detail frames count as unrelated.
func TestSpectralLowDetailFramesDoNotMatch(t *testing.T) {
	markers := detectSpectral(t, 0,
		spectralSibling{"Tone 1", 1800, join(constFrames(0x100, 30), noise(1, 1770))},
		spectralSibling{"Tone 2", 1800, join(constFrames(0x200, 30), noise(2, 1770))},
	)
	wantNoSegment(t, markers, "intro")
	for _, hash := range []uint32{0, 0x100, 0x7, ^uint32(0x7)} {
		if spectralFrameDetailed(hash) {
			t.Errorf("hash %#x counted as detailed", hash)
		}
	}
	if !spectralFrameDetailed(0xF0F0) {
		t.Error("hash 0xF0F0 not detailed")
	}
}

// CORE-3111 review: an intro must end in the first half and credits start in
// the second, so the two can never overlap.
func TestSpectralIntroAndCreditsCannotOverlap(t *testing.T) {
	intro := runLimits{maxWindows: maxIntroWindows, durationSeconds: 100}
	if (sharedRun{startWindow: 30, windows: 40, compared: 100}).plausible(intro) {
		t.Error("intro [30,70) on a 100 s file accepted")
	}
	if !(sharedRun{startWindow: 10, windows: 40, compared: 100}).plausible(intro) {
		t.Error("intro [10,50) on a 100 s file rejected")
	}
	credits := runLimits{durationSeconds: 100, closing: true}
	if (sharedRun{startWindow: 45, windows: 30, compared: 100}).plausible(credits) {
		t.Error("credits [45,75) on a 100 s file accepted")
	}
	if !(sharedRun{startWindow: 55, windows: 30, compared: 100}).plausible(credits) {
		t.Error("credits [55,85) on a 100 s file rejected")
	}
}

// CORE-3111 review: a longer loose run must not hide a shorter trusted one.
func TestSpectralTrustedRunBeatsLongerLooseRun(t *testing.T) {
	loose := sharedRun{windows: 21, compared: 100, avgDiff: 5, diffScale: spectralChanceBits}
	tight := sharedRun{windows: 20, compared: 100, avgDiff: 0, diffScale: spectralChanceBits}
	if loose.trusted() || !tight.trusted() {
		t.Fatalf("trusted: loose %v (%.2f), tight %v (%.2f)", loose.trusted(), loose.confidence(), tight.trusted(), tight.confidence())
	}
	if !tight.beats(loose) || loose.beats(tight) {
		t.Fatal("loose 21-window run beat the trusted 20-window run")
	}
	longer := sharedRun{windows: 25, compared: 100, avgDiff: 0.5, diffScale: spectralChanceBits}
	if !longer.beats(tight) {
		t.Fatal("longer trusted run did not win")
	}
}

// A shared intro made of tones still matches: identical low-detail frames
// agree, as long as each window holds enough detailed frames.
func TestSpectralSharedTonesMatchExactly(t *testing.T) {
	theme := noise(7, 25)
	for i := range theme {
		if i%8 >= 2 {
			theme[i] = 1 << (i % 5)
		}
	}
	markers := detectSpectral(t, 0,
		spectralSibling{"Tones 1", 1800, join(noise(1, 6), theme, noise(2, 1769))},
		spectralSibling{"Tones 2", 1800, join(noise(3, 6), jitter(4, theme), noise(5, 1769))},
	)
	wantSegment(t, markers, "intro", 6, 31)
	if _, verdict := spectralWindowDistance(constFrames(0x100, 1), constFrames(0x100, 1), 0, 0); verdict != windowIncomparable {
		t.Error("a window with no detailed frames compared")
	}
}

// CORE-3111 review r1: a slowly changing opening still matches itself one
// frame off; the aligned offset never diverges, so the pair is one recording.
func TestSpectralIdenticalSlowOpeningYieldsNoIntro(t *testing.T) {
	var opening []uint32
	for _, hash := range noise(8, 4) { // 32 one-second steps
		opening = append(opening, constFrames(hash, 1)...)
	}
	frames := join(opening, constFrames(ffmpeg.SpectralSilentFrame, 2), noise(9, 146))
	limits := runLimits{maxWindows: maxIntroWindows, durationSeconds: 1800}
	if run := spectralSharedRun(frames, frames, limits); run.windows != 0 {
		t.Fatalf("identical pair matched %+v", run)
	}
}

// CORE-3111 review r1: silence on one side after a shared intro is a
// difference, so the intro keeps its end.
func TestSpectralOneSidedSilenceEndsIntro(t *testing.T) {
	theme := noise(10, 24)
	self := join(theme, constFrames(ffmpeg.SpectralSilentFrame, 60))
	sibling := join(jitter(11, theme), noise(12, 60))
	limits := runLimits{maxWindows: maxIntroWindows, durationSeconds: 1800}
	run := spectralSharedRun(self, sibling, limits)
	if run.startWindow != 0 || run.windows != 24 || !run.trusted() {
		t.Fatalf("got %+v, want a trusted 24-window intro at 0", run)
	}
}

// CORE-3111 review r2: one sibling reprises the theme at 156-180 s. That
// offset overlaps only the other's intro and never diverges; it must not void
// the real 0-24 s intro.
func TestSpectralThemeRepriseKeepsIntro(t *testing.T) {
	theme := noise(11, 24)
	markers := detectSpectral(t, 0,
		spectralSibling{"Reprise 1", 1800, join(theme, noise(12, 1776))},
		spectralSibling{"Reprise 2", 1800, join(jitter(13, theme), noise(14, 132), jitter(15, theme), noise(16, 1620))},
	)
	wantSegment(t, markers, "intro", 0, 24)
}

// CORE-3111 review r2: after a shared intro both siblings carry the same hum
// in six frames a second; the other two are silence in one and a tone in the
// other. Two differences around identical hum are not a match, so the intro
// ends at 24 s.
func TestSpectralHumAroundDifferencesDoesNotExtendIntro(t *testing.T) {
	theme := noise(21, 24)
	humA, humB := constFrames(0x100, 24), constFrames(0x100, 24)
	for i := range humA {
		if i%spectralFramesPerWindow >= 6 {
			humA[i], humB[i] = ffmpeg.SpectralSilentFrame, 0x400
		}
	}
	markers := detectSpectral(t, 0,
		spectralSibling{"Hum 1", 1800, join(theme, humA, noise(22, 1752))},
		spectralSibling{"Hum 2", 1800, join(jitter(23, theme), humB, noise(24, 1752))},
	)
	wantSegment(t, markers, "intro", 0, 24)
}

// slowOpening is seconds of detailed audio whose fingerprint changes once a
// second and holds for the rest of it.
func slowOpening(seed uint64, seconds int) []uint32 {
	frames := noise(seed, float64(seconds))
	for i := range frames {
		frames[i] = frames[i-i%spectralFramesPerWindow]
	}
	return frames
}

// CORE-3111 review r3: a copy of a recording padded with 100 s of leading
// silence overlaps the original's head by only 80 s. It is still one
// recording, so neither a nearby offset nor the exact one yields an intro.
func TestSpectralSilencePaddedDuplicateYieldsNoIntro(t *testing.T) {
	recording := join(slowOpening(31, 32), noise(32, 1768))
	markers := detectSpectral(t, 0,
		spectralSibling{"Original", 1800, recording},
		spectralSibling{"Padded", 1900, join(constFrames(ffmpeg.SpectralSilentFrame, 100), recording)},
	)
	wantNoSegment(t, markers, "intro")
}

// CORE-3111 review r3: the same at the end, with 130 s of trailing silence.
func TestSpectralSilencePaddedDuplicateYieldsNoCredits(t *testing.T) {
	recording := join(noise(33, 1768), slowOpening(34, 32))
	markers := detectSpectral(t, 0,
		spectralSibling{"Original", 1800, recording},
		spectralSibling{"Padded", 1930, join(recording, constFrames(ffmpeg.SpectralSilentFrame, 130))},
	)
	wantNoSegment(t, markers, "credits")
}

// CORE-3111 review r3: a 25 s melody where six frames a second are the same
// changing tones in both siblings, one is detailed and one is silence in one
// sibling and a tone in the other. Seven agreeing frames out of eight match.
func TestSpectralSharedMelodyKeepsIntro(t *testing.T) {
	detailed := noise(41, 25)
	melodyA, melodyB := make([]uint32, len(detailed)), make([]uint32, len(detailed))
	for i := range melodyA {
		switch k := i % spectralFramesPerWindow; {
		case k < 6:
			melodyA[i] = 1 << ((i/spectralFramesPerWindow*7 + k) % 31)
			melodyB[i] = melodyA[i]
		case k == 6:
			melodyA[i], melodyB[i] = detailed[i], detailed[i]
		default:
			melodyA[i], melodyB[i] = ffmpeg.SpectralSilentFrame, 0x400
		}
	}
	markers := detectSpectral(t, 0,
		spectralSibling{"Melody 1", 1800, join(melodyA, noise(42, 1775))},
		spectralSibling{"Melody 2", 1800, join(melodyB, noise(43, 1775))},
	)
	wantSegment(t, markers, "intro", 0, 25)
}

// CORE-3111 review r3: 72 s siblings share a 24 s theme, and one reprises it
// at 36-60 s. In the reprise's offset both theme copies are followed by 12 s of
// silence, so that offset never diverges; it matches nothing beyond the
// intro, so it is a reprise, not a duplicate.
func TestSpectralReprisedThemeBeforeSilenceKeepsIntro(t *testing.T) {
	theme := noise(51, 24)
	silence := constFrames(ffmpeg.SpectralSilentFrame, 12)
	markers := detectSpectral(t, 0,
		spectralSibling{"Reprise 1", 72, join(theme, silence, noise(52, 36))},
		spectralSibling{"Reprise 2", 72, join(jitter(53, theme), noise(54, 12), jitter(55, theme), silence)},
	)
	wantSegment(t, markers, "intro", 0, 24)
}

// CORE-3111 review r3: after a shared intro both siblings hold the same hum
// for six frames a second and carry unrelated detailed audio in the other two.
// Held hum is no evidence, the detailed frames disagree, so the intro ends.
func TestSpectralHumAroundUnrelatedAudioDoesNotExtendIntro(t *testing.T) {
	theme := noise(61, 24)
	humA, humB := constFrames(0x100, 24), constFrames(0x100, 24)
	otherA, otherB := noise(62, 24), noise(63, 24)
	for i := range humA {
		if i%spectralFramesPerWindow >= 6 {
			humA[i], humB[i] = otherA[i], otherB[i]
		}
	}
	markers := detectSpectral(t, 0,
		spectralSibling{"Hum 1", 1800, join(theme, humA, noise(64, 1752))},
		spectralSibling{"Hum 2", 1800, join(jitter(65, theme), humB, noise(66, 1752))},
	)
	wantSegment(t, markers, "intro", 0, 24)
}

// CORE-3111 review r3: the hum of TestSpectralHumAroundDifferencesDoesNotExtendIntro
// runs to the end of the analysed head. Its differences still prove the two
// siblings differ, so the shared intro is kept.
func TestSpectralHumDifferencesToEndOfHeadKeepIntro(t *testing.T) {
	theme := noise(71, 24)
	humA, humB := constFrames(0x100, 156), constFrames(0x100, 156)
	for i := range humA {
		if i%spectralFramesPerWindow >= 6 {
			humA[i], humB[i] = ffmpeg.SpectralSilentFrame, 0x400
		}
	}
	markers := detectSpectral(t, 0,
		spectralSibling{"Hum 1", 1800, join(theme, humA, noise(72, 1620))},
		spectralSibling{"Hum 2", 1800, join(jitter(73, theme), humB, noise(74, 1620))},
	)
	wantSegment(t, markers, "intro", 0, 24)
}

// CORE-3111 review r4: a 46 s clip compared with itself. Its 24 s arpeggio
// repeats every 2 s, so a 2 s offset matches most of it and diverges after;
// the exact offset matches two 10 s passages beyond that run. Short matches
// outside the run still prove one recording, so no intro.
func TestSpectralIdenticalClipWithRepeatingOpeningYieldsNoIntro(t *testing.T) {
	notes := noise(81, 0.5) // four detailed notes, one frame each
	var arpeggio []uint32
	for range 12 {
		for _, note := range notes[:4] {
			arpeggio = append(arpeggio, constFrames(note, 0.5)...)
		}
	}
	silence := constFrames(ffmpeg.SpectralSilentFrame, 1)
	clip := join(arpeggio, silence, noise(82, 10), silence, noise(83, 10))
	markers := detectSpectral(t, 0,
		spectralSibling{"Clip", 46, clip},
		spectralSibling{"Clip copy", 46, append([]uint32(nil), clip...)},
	)
	wantNoSegment(t, markers, "intro")
}

// CORE-3111 review r4: TestSpectralThemeRepriseKeepsIntro from the episode
// that reprises the theme. The reprise matches the sibling's intro, so it is
// part of the shared segment, not a duplicate.
func TestSpectralThemeRepriseKeepsIntroOnRepriseEpisode(t *testing.T) {
	theme := noise(11, 24)
	markers := detectSpectral(t, 1,
		spectralSibling{"Reprise 1", 1800, join(theme, noise(12, 1776))},
		spectralSibling{"Reprise 2", 1800, join(jitter(13, theme), noise(14, 132), jitter(15, theme), noise(16, 1620))},
	)
	wantSegment(t, markers, "intro", 0, 24)
}

// CORE-3111 review r4: TestSpectralReprisedThemeBeforeSilenceKeepsIntro from
// the episode that reprises the theme.
func TestSpectralReprisedThemeBeforeSilenceKeepsIntroOnRepriseEpisode(t *testing.T) {
	theme := noise(51, 24)
	silence := constFrames(ffmpeg.SpectralSilentFrame, 12)
	markers := detectSpectral(t, 1,
		spectralSibling{"Reprise 1", 72, join(theme, silence, noise(52, 36))},
		spectralSibling{"Reprise 2", 72, join(jitter(53, theme), noise(54, 12), jitter(55, theme), silence)},
	)
	wantSegment(t, markers, "intro", 0, 24)
}

// CORE-3111 review r4: after distinct cold opens both episodes share 12 s of
// audio, a 3 s held chord and 11 s more. A held chord is detailed audio, so
// it keeps the intro whole.
func TestSpectralHeldChordKeepsIntroWhole(t *testing.T) {
	before, after := noise(91, 12), noise(92, 11)
	chord := constFrames(noise(93, 0.125)[0], 3)
	markers := detectSpectral(t, 0,
		spectralSibling{"Chord 1", 1800, join(noise(94, 5), before, chord, after, noise(95, 1769))},
		spectralSibling{"Chord 2", 1800, join(noise(96, 5), jitter(97, before), chord, jitter(98, after), noise(99, 1769))},
	)
	wantSegment(t, markers, "intro", 5, 31)
}

// CORE-3111 review r5: an exact copy of a clip that plays one passage twice.
// The passage matches its own repeat at a shifted offset, which diverges; the
// aligned copy shares that run against reprises on both sides at once, which
// the run does not explain.
func TestSpectralIdenticalClipWithRepeatedPassageYieldsNoIntro(t *testing.T) {
	passage := noise(91, 20)
	clip := join(passage, passage, noise(92, 5))
	markers := detectSpectral(t, 0,
		spectralSibling{"Clip", 45, clip},
		spectralSibling{"Clip copy", 45, append([]uint32(nil), clip...)},
	)
	wantNoSegment(t, markers, "intro")
}

// CORE-3111 review r5: two different steady chords one bit apart. Held frames
// can carry a run but cannot make one, so a steady near-match is no intro.
func TestSpectralSteadyNearMatchYieldsNoIntro(t *testing.T) {
	markers := detectSpectral(t, 0,
		spectralSibling{"Steady 1", 100, join(constFrames(0x11111111, 24), noise(93, 76))},
		spectralSibling{"Steady 2", 100, join(constFrames(0x11111110, 24), noise(94, 76))},
	)
	wantNoSegment(t, markers, "intro")
}

// CORE-3111 review r6: a theme whose synth changes once per second. Each
// window has one fresh agreeing frame and seven held ones; that is still the
// shared theme moving, so the whole cue is the intro.
func TestSpectralOnTheBeatThemeKeepsIntro(t *testing.T) {
	notes := noise(95, 10)
	var synth []uint32
	for k := range 10 {
		synth = append(synth, constFrames(notes[k], 1)...)
	}
	cue := join(noise(96, 10), synth)
	markers := detectSpectral(t, 0,
		spectralSibling{"Beat 1", 100, join(noise(97, 5), cue, noise(98, 75))},
		spectralSibling{"Beat 2", 100, join(noise(99, 5), cue, noise(100, 75))},
	)
	wantSegment(t, markers, "intro", 5, 25)
}

// CORE-3111 review r6: a steady chord against a near chord with vibrato. The
// vibrato side changes every frame but the steady side never does, so the two
// share no change and the near match is no intro.
func TestSpectralSteadyChordAgainstVibratoYieldsNoIntro(t *testing.T) {
	const chord uint32 = 0x0f0f0f0f
	vibrato := make([]uint32, 24*spectralFramesPerWindow)
	for i := range vibrato {
		vibrato[i] = chord ^ 1<<(i%3) // one or two bits off, never the same twice running
		if i%3 == 2 {
			vibrato[i] ^= 1 << 8
		}
	}
	markers := detectSpectral(t, 0,
		spectralSibling{"Steady", 100, join(constFrames(chord, 24), noise(101, 76))},
		spectralSibling{"Vibrato", 100, join(vibrato, noise(102, 76))},
	)
	wantNoSegment(t, markers, "intro")
}

// CORE-3111 review r6: an exact copy of a clip that loops a 4 s bumper six
// times. The loop matches itself at a 4 s shift; at the aligned offset the run
// meets itself, which no reprise explains.
func TestSpectralIdenticalLoopedBumperYieldsNoIntro(t *testing.T) {
	loop := noise(103, 4)
	var bumper []uint32
	for range 6 {
		bumper = append(bumper, loop...)
	}
	clip := join(bumper, noise(104, 4), constFrames(ffmpeg.SpectralSilentFrame, 14))
	markers := detectSpectral(t, 0,
		spectralSibling{"Bumper", 42, clip},
		spectralSibling{"Bumper copy", 42, append([]uint32(nil), clip...)},
	)
	wantNoSegment(t, markers, "intro")
}

// CORE-3111 review r7: a held chord at the very start has no predecessor, so
// its first frame is no evidence of a change. Twenty held seconds before a
// 14 s sting must not lift the sting to the 15-window minimum.
func TestSpectralHeldOpeningBeforeShortStingYieldsNoIntro(t *testing.T) {
	sting := noise(105, 14)
	markers := detectSpectral(t, 0,
		spectralSibling{"Held 1", 100, join(constFrames(0x0f0f0f0f, 20), sting, noise(106, 66))},
		spectralSibling{"Held 2", 100, join(constFrames(0x0f0f0f0e, 20), sting, noise(107, 66))},
	)
	wantNoSegment(t, markers, "intro")
}

// CORE-3111 review r7: a theme that changes chord every half second, opening
// one episode and closing the other's 180 s head region. One frame off the
// true alignment the held chords still match but never change together; that
// offset is no duplicate evidence, so the intro stands.
func TestSpectralThemeAtHeadBoundaryKeepsIntro(t *testing.T) {
	chords := noise(108, 6)
	var theme []uint32
	for k := range 48 {
		theme = append(theme, constFrames(chords[k], 0.5)...)
	}
	markers := detectSpectral(t, 0,
		spectralSibling{"Opens", 1200, join(theme, noise(109, 156))},
		spectralSibling{"Closes", 1200, join(noise(110, 155), theme, noise(111, 1))},
	)
	wantSegment(t, markers, "intro", 0, 24)
}

// CORE-3516 #12: long prior siblings (> 1,048 s single-spawn spectral capture
// limit) still feed reverse recap detection by decoding bounded candidate spans.
func TestReverseFingerprintLongSourcesWithinCaptureLimit(t *testing.T) {
	st := storetest.Open(t)
	enable(t, st, "library-local")
	const dur = 2700 // 45 min > ffmpeg.SpectralFingerprintMaxSeconds (1048s)
	clip1 := repeat(0.41, 6)
	clip2 := repeat(0.67, 6)
	spec1 := noise(201, 6)
	spec2 := noise(202, 6)

	loudEp1 := append(repeat(0.22, 1300), append(clip1, repeat(0.22, dur-1306)...)...)
	loudEp2 := append(repeat(0.25, 1900), append(clip2, repeat(0.25, dur-1906)...)...)
	loudEp3 := append(append(clip1, clip2...), repeat(0.31, dur-12)...)

	specEp1 := join(noise(203, 1300), spec1, noise(204, dur-1306))
	specEp2 := join(noise(205, 1900), spec2, noise(206, dur-1906))
	specEp3 := join(jitter(207, spec1), jitter(208, spec2), noise(209, dur-12))

	ep1, p1 := seedVideo(t, st, "library-local", "Ep 1", dur)
	ep2, p2 := seedVideo(t, st, "library-local", "Ep 2", dur)
	ep3, p3 := seedVideo(t, st, "library-local", "Ep 3", dur)
	linkOrderedContainer(t, st, "library-local", "container-long-recap", ep1.ID, ep2.ID, ep3.ID)

	det := &fakeDetector{
		chaptersByPath:     map[string][]ffmpeg.Chapter{},
		fingerprintByPath:  map[string][]float64{p1: loudEp1, p2: loudEp2, p3: loudEp3},
		framesByPath:       map[string][]uint32{p1: specEp1, p2: specEp2, p3: specEp3},
		maxSpectralSeconds: ffmpeg.SpectralFingerprintMaxSeconds,
	}
	svc := &Service{store: st, detector: det, now: fixedClock()}
	if err := svc.DetectForMedia(context.Background(), ep3.ID); err != nil {
		t.Fatalf("DetectForMedia on 45m sources: %v", err)
	}
	wantSegmentMethod(t, markersOf(t, st, ep3.ID), "recap", 0, 12, MethodReverseFingerprint)
}

// CORE-3516 #13: an equal-loudness unrelated passage (decoy) earlier in the
// prior sibling must never mask a genuine spectral match later in the file.
func TestReverseFingerprintDecoyDoesNotMaskSpectralMatch(t *testing.T) {
	st := storetest.Open(t)
	enable(t, st, "library-local")
	const dur = 600
	clip1 := repeat(0.42, 6)
	clip2 := repeat(0.68, 6)
	spec1 := noise(301, 6)
	spec2 := noise(302, 6)

	// ep1 has a decoy with IDENTICAL loudness clip1 at 50s (unrelated audio!)
	// and the genuine match at 250s. Without spectral-during-selection, backwardMatches
	// picks origin=50, advances past selfStart=0..6, and misses origin=250.
	loudEp1 := make([]float64, dur)
	for i := range loudEp1 {
		loudEp1[i] = 0.20
	}
	copy(loudEp1[50:], clip1)
	copy(loudEp1[250:], clip1)

	loudEp2 := append(repeat(0.25, 300), append(clip2, repeat(0.25, dur-306)...)...)
	loudEp3 := append(append(clip1, clip2...), repeat(0.30, dur-12)...)

	specEp1 := join(noise(303, 250), spec1, noise(304, dur-256))
	specEp2 := join(noise(305, 300), spec2, noise(306, dur-306))
	specEp3 := join(jitter(307, spec1), jitter(308, spec2), noise(309, dur-12))

	ep1, p1 := seedVideo(t, st, "library-local", "Ep 1", dur)
	ep2, p2 := seedVideo(t, st, "library-local", "Ep 2", dur)
	ep3, p3 := seedVideo(t, st, "library-local", "Ep 3", dur)
	linkOrderedContainer(t, st, "library-local", "container-decoy-recap", ep1.ID, ep2.ID, ep3.ID)

	det := &fakeDetector{
		chaptersByPath:    map[string][]ffmpeg.Chapter{},
		fingerprintByPath: map[string][]float64{p1: loudEp1, p2: loudEp2, p3: loudEp3},
		framesByPath:      map[string][]uint32{p1: specEp1, p2: specEp2, p3: specEp3},
	}
	svc := &Service{store: st, detector: det, now: fixedClock()}
	if err := svc.DetectForMedia(context.Background(), ep3.ID); err != nil {
		t.Fatalf("DetectForMedia with decoy: %v", err)
	}
	wantSegmentMethod(t, markersOf(t, st, ep3.ID), "recap", 0, 12, MethodReverseFingerprint)
}

func wantSegmentMethod(t *testing.T, markers []store.Marker, kind string, start, end float64, method string) {
	t.Helper()
	m, ok := segmentOfKind(markers, kind)
	if !ok {
		t.Fatalf("no %s segment; markers = %+v", kind, markers)
	}
	if m.EndSeconds == nil || m.StartSeconds != start || *m.EndSeconds != end || m.Method != method {
		t.Fatalf("%s = [%v, %v] method=%q, want [%v, %v] method=%q", kind, m.StartSeconds, m.EndSeconds, m.Method, start, end, method)
	}
}

// TestSpectralPredecessorPreservedAcrossSlice verifies CORE-3534: slicing a
// non-zero origin span preserves the predecessor frame before minJ so the first
// window is not misclassified as held.
func TestSpectralPredecessorPreservedAcrossSlice(t *testing.T) {
	frames := func(v uint32, n int) []uint32 {
		out := make([]uint32, n)
		for i := range out {
			out[i] = v
		}
		return out
	}
	self := join(frames(0xaaaaaaaa, 8), frames(0x55555555, 16), frames(0x33333333, 16), frames(0xaaaaaaaa, 8))
	origin := join(frames(0xaaaaaaaa, 80), frames(0x55555555, 16), frames(0x33333333, 16), frames(0xaaaaaaaa, 8))
	if !spectrallyConfirmed(self, origin, reverseMatch{selfStart: 1, selfEnd: 5, originStart: 10}) {
		t.Fatal("lost predecessor rejected valid held-chord clip")
	}
}

func TestLateOpeningNeedsTwoIndependentMatches(t *testing.T) {
	for _, start := range []int{163, 286} {
		theme := noise(52, 35)
		a := spectralSibling{"late-a", 1800, join(noise(53, float64(start)), theme, noise(54, float64(1765-start)))}
		b := spectralSibling{"late-b", 1800, join(noise(55, 240), theme, noise(56, 1525))}
		c := spectralSibling{"late-c", 1800, join(noise(57, 210), jitter(58, theme), noise(59, 1555))}
		other := spectralSibling{"unrelated", 1800, noise(60, 1800)}
		wantNoSegment(t, detectSpectral(t, 0, a, b, other), "intro")
		wantSegment(t, detectSpectral(t, 0, a, b, c), "intro", float64(start), float64(start+35))
	}
}

func TestLateOpeningRejectsUncertainBoundaries(t *testing.T) {
	theme := noise(73, 48)
	a := spectralSibling{"main", 1800, join(noise(71, 286), theme, noise(72, 1466))}
	b := spectralSibling{"second", 1800, join(noise(74, 220), theme, noise(75, 1532))}
	c := spectralSibling{"shorter", 1800, join(noise(76, 265), theme[:30*spectralFramesPerWindow], noise(77, 1505))}
	wantNoSegment(t, detectSpectral(t, 0, a, b, c), "intro")
	c.frames = join(noise(78, 200), theme, noise(79, 1552))
	a.frames = join(noise(80, 390), theme, noise(81, 1362))
	wantNoSegment(t, detectSpectral(t, 0, a, b, c), "intro")
}

func TestMissingLateOpeningPeerPreservesCredits(t *testing.T) {
	st := storetest.Open(t)
	enable(t, st, "library-local")
	a, pa := seedVideo(t, st, "library-local", "current", 1800)
	b, pb := seedVideo(t, st, "library-local", "available", 1800)
	c, pc := seedVideo(t, st, "library-local", "missing", 1800)
	linkOrderedContainer(t, st, "library-local", "mixed", a.ID, b.ID, c.ID)
	if err := st.MarkMediaFileMissing(t.Context(), "library-local", pc); err != nil {
		t.Fatal(err)
	}
	tail := noise(90, 60)
	det := &fakeDetector{framesByPath: map[string][]uint32{
		pa: join(noise(91, 1740), tail),
		pb: join(noise(92, 1740), tail),
	}}
	if err := NewService(st, det).DetectForMedia(t.Context(), a.ID); err != nil {
		t.Fatal(err)
	}
	markers := markersOf(t, st, a.ID)
	wantNoSegment(t, markers, "intro")
	wantSegment(t, markers, "credits", 1740, 1800)
}

func TestLateOpeningRejectsCutoffInBothPeers(t *testing.T) {
	theme := noise(101, 48)
	a := spectralSibling{"main", 1800, join(noise(102, 286), theme, noise(103, 1466))}
	b := spectralSibling{"second", 1800, join(noise(104, 390), theme, noise(105, 1362))}
	c := spectralSibling{"third", 1800, join(noise(106, 390), theme, noise(107, 1362))}
	wantNoSegment(t, detectSpectral(t, 0, a, b, c), "intro")
}

func TestLateOpeningDecodeErrorKeepsIntroAndSavesCredits(t *testing.T) {
	st := storetest.Open(t)
	enable(t, st, "library-local")
	a, pa := seedVideo(t, st, "library-local", "current", 1800)
	b, pb := seedVideo(t, st, "library-local", "available", 1800)
	c, pc := seedVideo(t, st, "library-local", "broken", 1800)
	linkOrderedContainer(t, st, "library-local", "decode-failure", a.ID, b.ID, c.ID)
	if written, err := st.ReplaceDetectedSegment(t.Context(), a.ID, "intro", 220, 250, MethodFingerprint, 0.91, store.FlavorNone, fixedClock()()); err != nil || !written {
		t.Fatalf("seed intro: %v %v", written, err)
	}
	tail := noise(110, 60)
	failed := false
	det := &fakeDetector{framesByPath: map[string][]uint32{
		pa: join(noise(111, 1740), tail),
		pb: join(noise(112, 1740), tail),
	}, onFingerprint: func(path string) error {
		if path == pc {
			failed = true
			return errors.New("unreadable test input")
		}
		return nil
	}}
	if err := NewService(st, det).DetectForMedia(t.Context(), a.ID); err != nil {
		t.Fatal(err)
	}
	if !failed {
		t.Fatal("unreadable sibling was not exercised")
	}
	markers := markersOf(t, st, a.ID)
	wantSegment(t, markers, "intro", 220, 250)
	wantSegment(t, markers, "credits", 1740, 1800)
}

func BenchmarkSpectralSharedRun(b *testing.B) {
	for _, tc := range []struct {
		name    string
		seconds int
		start   int
		limits  runLimits
	}{
		{"intro", fingerprintHeadWindows, 30, runLimits{durationSeconds: 1800, maxWindows: maxIntroWindows}},
		{"credits", fingerprintTailWindows, 155, runLimits{durationSeconds: 1800, offsetSeconds: 1800 - fingerprintTailWindows, closing: true}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			self, sibling := noise(1, float64(tc.seconds)), noise(2, float64(tc.seconds))
			start := tc.start * spectralFramesPerWindow
			end := start + 60*spectralFramesPerWindow
			copy(sibling[start+3:], jitter(3, self[start:end]))
			for b.Loop() {
				run := spectralSharedRun(self, sibling, tc.limits)
				if run.startWindow != tc.start || run.windows != 60 {
					b.Fatalf("unexpected shared run: %+v", run)
				}
			}
		})
	}
}

func TestSpectralWindowDistanceBoundaries(t *testing.T) {
	const detailed uint32 = 0xaaaaaaaa
	for _, tc := range []struct {
		name     string
		a, b     uint32
		distance int
		verdict  windowVerdict
	}{
		{"shared silence", 0, 0, 0, windowIncomparable},
		{"silent self", 0, 1, spectralChanceBits, windowDiverges},
		{"silent sibling", 1, 0, spectralChanceBits, windowDiverges},
		{"low detail", 7, 15, spectralChanceBits, windowDiverges},
		{"at limit", detailed, detailed ^ 0x3ff, 10, windowSustains},
		{"above limit", detailed, detailed ^ 0x7ff, spectralChanceBits, windowDiverges},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, v := spectralWindowDistance(constFrames(tc.a, 1), constFrames(tc.b, 1), 0, 0)
			if d != tc.distance*spectralFramesPerWindow || v != tc.verdict {
				t.Fatalf("got distance %d verdict %v, want %d and %v", d, v, tc.distance*spectralFramesPerWindow, tc.verdict)
			}
		})
	}
}
