// Package playerspec validates plugin-declared Player Specs and resolves the
// one spec each play renders (ADR-0246). Every vocabulary here is closed and
// shape-named; the contract artifact under contracts/player-spec/v1 is the
// shared truth these lists are checked against.
package playerspec

import (
	"slices"

	sdk "github.com/beamfall/plugin-sdk"
)

// SchemaVersion is the newest Player Spec schema this core understands.
const SchemaVersion = 1

// Stage values.
const (
	StageVideo = "video"
	StageAudio = "audio"
	StageAuto  = "auto"
)

// Control names a transport control.
const (
	ControlPlayPause       = "play-pause"
	ControlSkipBack        = "skip-back"
	ControlSkipForward     = "skip-forward"
	ControlPreviousItem    = "previous-item"
	ControlNextItem        = "next-item"
	ControlPreviousChapter = "previous-chapter"
	ControlNextChapter     = "next-chapter"
	ControlRestart         = "restart"
	ControlLiveEdge        = "live-edge"
	ControlSpeed           = "speed"
	ControlSleepTimer      = "sleep-timer"
	ControlChapters        = "chapters"
	ControlUpNext          = "up-next"
	ControlLyrics          = "lyrics"
	ControlVisualizer      = "visualizer"
	ControlFavorite        = "favorite"
	ControlAudioSubtitles  = "audio-subtitles"
	ControlKeyTempo        = "key-tempo"
	ControlInfo            = "info"
	ControlMore            = "more"
)

// Sheet tab names.
const (
	TabInfo      = "info"
	TabTech      = "tech"
	TabChapters  = "chapters"
	TabItems     = "items"
	TabAudio     = "audio"
	TabSubtitles = "subtitles"
	TabPlayback  = "playback"
	TabLyrics    = "lyrics"
	TabQueue     = "queue"
)

// When predicates.
const (
	WhenAlways              = "always"
	WhenHasChapters         = "has-chapters"
	WhenHasItems            = "has-items"
	WhenHasVideo            = "has-video"
	WhenHasMultipleAudio    = "has-multiple-audio"
	WhenHasSubtitles        = "has-subtitles"
	WhenHasLyrics           = "has-lyrics"
	WhenHasMultipleVersions = "has-multiple-versions"
)

// Playback option keys.
const (
	OptionSpeed       = "speed"
	OptionSleepTimer  = "sleep-timer"
	OptionTrimSilence = "trim-silence"
	OptionKeyTempo    = "key-tempo"
	OptionQuality     = "quality"
	OptionVersion     = "version"
)

// Marker behaviours.
const (
	MarkerOfferSkip = "offer-skip"
	MarkerAutoSkip  = "auto-skip"
	MarkerOfferNext = "offer-next"
	MarkerNone      = "none"
)

// ActionPrefix marks a plugin-declared Action in `more`.
const ActionPrefix = "action:"

// None is the shared "no behaviour" value.
const None = "none"

var (
	stages   = []string{StageVideo, StageAudio, StageAuto}
	controls = []string{
		ControlPlayPause, ControlSkipBack, ControlSkipForward, ControlPreviousItem, ControlNextItem,
		ControlPreviousChapter, ControlNextChapter, ControlRestart, ControlLiveEdge, ControlSpeed,
		ControlSleepTimer, ControlChapters, ControlUpNext, ControlLyrics, ControlVisualizer,
		ControlFavorite, ControlAudioSubtitles, ControlKeyTempo, ControlInfo, ControlMore,
	}
	horizontalValues   = []string{"scrub", "skip-interval", "skip-interval-scrubber", "item", "chapter", None}
	nextPreviousValues = []string{"item", "chapter", "skip-interval"}
	verticalValues     = []string{"default", "queue", None}
	systemSkipValues   = []string{"interval", "track"}
	tabs               = []string{TabInfo, TabTech, TabChapters, TabItems, TabAudio, TabSubtitles, TabPlayback, TabLyrics, TabQueue}
	whens              = []string{
		WhenAlways, WhenHasChapters, WhenHasItems, WhenHasVideo, WhenHasMultipleAudio,
		WhenHasSubtitles, WhenHasLyrics, WhenHasMultipleVersions,
	}
	optionKeys        = []string{OptionSpeed, OptionSleepTimer, OptionTrimSilence, OptionKeyTempo, OptionQuality, OptionVersion}
	subtitleLines     = []string{"container", "artist", None}
	upNextValues      = []string{"container-order", "queue", None}
	postPlayValues    = []string{"next-card", "countdown", "return", None}
	markerBehaviours  = []string{MarkerOfferSkip, MarkerAutoSkip, MarkerOfferNext, MarkerNone}
	hostMoreActions   = []string{"mark-played", "go-to-container", "share", "add-to-playlist", "download"}
	speedRemember     = []string{None, "per-item", "per-container", "global"}
	presetNames       = []string{PresetVideo, PresetAudioTrack, PresetAudioLongForm, PresetLive}
	segmentKinds      = []string{"intro", "recap", "credits", "ad"}
	guaranteedControl = []string{ControlPlayPause, ControlAudioSubtitles}
	guaranteedTabs    = []string{TabInfo, TabAudio, TabSubtitles}
)

// Preset names (ADR-0246 §5). Shape-named, never domain-named.
const (
	PresetVideo         = "video"
	PresetAudioTrack    = "audio-track"
	PresetAudioLongForm = "audio-long-form"
	PresetLive          = "live"
)

// Vocabulary lists the closed v1 vocabularies by schema field, for the
// contract checks and generators.
func Vocabulary() map[string][]string {
	return map[string][]string{
		"stage":                   slices.Clone(stages),
		"controls":                slices.Clone(controls),
		"inputs.horizontal":       slices.Clone(horizontalValues),
		"inputs.nextPrevious":     slices.Clone(nextPreviousValues),
		"inputs.vertical":         slices.Clone(verticalValues),
		"inputs.systemSkip":       slices.Clone(systemSkipValues),
		"sheet.tab":               slices.Clone(tabs),
		"sheet.when":              slices.Clone(whens),
		"playbackOptions":         slices.Clone(optionKeys),
		"audioStage.artworkSlot":  append(sdk.ArtworkSlots(), None),
		"audioStage.subtitleLine": slices.Clone(subtitleLines),
		"queue.upNext":            slices.Clone(upNextValues),
		"queue.postPlay":          slices.Clone(postPlayValues),
		"markers.behaviour":       slices.Clone(markerBehaviours),
		"markers.segmentKind":     slices.Clone(segmentKinds),
		"more.host":               slices.Clone(hostMoreActions),
		"speed.remember":          slices.Clone(speedRemember),
		"presets":                 slices.Clone(presetNames),
	}
}

// GuaranteedControls and GuaranteedTabs are the ADR-0246 §6.2 surfaces every
// client renders. They are never rendering capabilities and never filtered.
func GuaranteedControls() []string { return slices.Clone(guaranteedControl) }

// GuaranteedTabs lists the sheet tabs that are never capabilities.
func GuaranteedTabs() []string { return slices.Clone(guaranteedTabs) }

func artworkSlots() []string { return append(sdk.ArtworkSlots(), None) }
