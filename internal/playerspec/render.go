package playerspec

import "slices"

// ClientFacts are what a client knows at render time. Core resolves the
// static predicates, but a client rendering a compiled preset or an offline
// spec evaluates them itself, so every predicate has a fact here.
type ClientFacts struct {
	HasVideo            bool `json:"hasVideo"`
	HasChapters         bool `json:"hasChapters"`
	HasItems            bool `json:"hasItems"`
	HasLyrics           bool `json:"hasLyrics"`
	HasMultipleAudio    bool `json:"hasMultipleAudio"`
	HasSubtitles        bool `json:"hasSubtitles"`
	HasAudioDescription bool `json:"hasAudioDescription"`
	HasMultipleVersions bool `json:"hasMultipleVersions"`
	HasNextItem         bool `json:"hasNextItem"`
	ReduceMotion        bool `json:"reduceMotion"`
	Seekable            bool `json:"seekable"`
}

// RenderedControl is one visible control.
type RenderedControl struct {
	Control string `json:"control"`
	Enabled bool   `json:"enabled"`
}

// InputAction is the semantic action an input performs. Seconds is set for
// interval skips.
type InputAction struct {
	Action  string `json:"action"`
	Seconds int    `json:"seconds,omitempty"`
}

// RenderModel is the reference client rendering of a resolved spec: what
// vectors-render.json pins for every client.
type RenderModel struct {
	Primary        []RenderedControl `json:"primary"`
	Secondary      []RenderedControl `json:"secondary"`
	FoldedControls []string          `json:"foldedControls"`
	MoreEntries    []string          `json:"moreEntries"`
	Tabs           []string          `json:"tabs"`
	InitialFocus   string            `json:"initialFocus"`
	FocusOrder     []string          `json:"focusOrder"`
	Skip           Skip              `json:"skip"`
	ChromeHidden   DirectionalMap    `json:"chromeHidden"`
	Scrubber       ScrubberMap       `json:"scrubberFocused"`
	Commands       CommandMap        `json:"commands"`
	SystemSkip     SystemSkip        `json:"systemSkip"`
	Invariants     Invariants        `json:"invariants"`
}

// DirectionalMap maps the four directions while chrome is hidden.
type DirectionalMap struct {
	Left  InputAction `json:"left"`
	Right InputAction `json:"right"`
	Up    InputAction `json:"up"`
	Down  InputAction `json:"down"`
}

// ScrubberMap maps Left/Right while the scrubber has focus.
type ScrubberMap struct {
	Left  InputAction `json:"left"`
	Right InputAction `json:"right"`
}

// CommandMap maps media-key and remote commands.
type CommandMap struct {
	NextTrack     InputAction `json:"nextTrack"`
	PreviousTrack InputAction `json:"previousTrack"`
	FastForward   InputAction `json:"fastForward"`
	Rewind        InputAction `json:"rewind"`
	PlayPause     InputAction `json:"playPause"`
	Exit          InputAction `json:"exit"`
}

// SystemSkip is what the lock screen and Now Playing display.
type SystemSkip struct {
	Mode    string `json:"mode"`
	Back    int    `json:"back,omitempty"`
	Forward int    `json:"forward,omitempty"`
}

// Invariants are the §6.2 facts every client asserts on every render.
type Invariants struct {
	PositionShown       bool `json:"positionShown"`
	ScrubberSeekable    bool `json:"scrubberSeekable"`
	ExitRebindable      bool `json:"exitRebindable"`
	VisualizerAutoStart bool `json:"visualizerAutoStart"`
	AudioSubtitlesShown bool `json:"audioSubtitlesShown"`
}

// Render builds the render model. It re-asserts the §6.2 guarantees, so a
// compiled preset, offline spec or stale server copy renders safely.
func Render(spec ResolvedPlayerSpec, facts ClientFacts) RenderModel {
	spec = spec.clone()
	guarantees(&spec, Facts{
		HasVideo: facts.HasVideo, HasChapters: facts.HasChapters, HasMultipleAudio: facts.HasMultipleAudio,
		HasSubtitles: facts.HasSubtitles, HasAudioDescription: facts.HasAudioDescription,
		HasMultipleVersions: facts.HasMultipleVersions,
	})
	m := RenderModel{Skip: spec.Skip, FoldedControls: []string{}, MoreEntries: slices.Clone(spec.More)}
	visible := func(list []string) []string {
		out := []string{}
		for _, c := range list {
			switch {
			case c == ControlLyrics && !facts.HasLyrics:
			case c == ControlVisualizer && facts.ReduceMotion:
			case c == ControlChapters && !facts.HasChapters:
			default:
				out = append(out, c)
			}
		}
		return out
	}
	primary := visible(spec.Transport.Primary)
	secondary := visible(spec.Transport.Secondary)
	if len(secondary) > maxSecondary {
		secondary, m.FoldedControls = fold(secondary)
	}
	m.Primary = renderRow(primary, facts)
	m.Secondary = renderRow(secondary, facts)
	m.Tabs = []string{}
	for _, t := range spec.Sheet.Tabs {
		if whenHolds(t.When, facts) {
			m.Tabs = append(m.Tabs, t.Tab)
		}
	}
	if len(m.Tabs) == 0 {
		m.Tabs = []string{TabInfo}
	}
	m.InitialFocus = ControlPlayPause
	m.FocusOrder = append(slices.Clone(primary), secondary...)
	m.ChromeHidden, m.Scrubber, m.Commands = inputMap(spec, facts)
	m.SystemSkip = SystemSkip{Mode: spec.Inputs.SystemSkip}
	if spec.Inputs.SystemSkip == "interval" {
		m.SystemSkip.Back, m.SystemSkip.Forward = spec.Skip.Back, spec.Skip.Forward
	}
	m.Invariants = Invariants{
		PositionShown:       true,
		ScrubberSeekable:    facts.Seekable,
		AudioSubtitlesShown: slices.Contains(primary, ControlAudioSubtitles) || slices.Contains(secondary, ControlAudioSubtitles),
	}
	return m
}

// fold keeps at most maxSecondary entries, always keeping more and
// audio-subtitles, and moves the rest (from the end) into the More menu.
func fold(secondary []string) (kept, folded []string) {
	kept = slices.Clone(secondary)
	if !slices.Contains(kept, ControlMore) {
		kept = append(kept, ControlMore)
	}
	for len(kept) > maxSecondary {
		for i := len(kept) - 1; i >= 0; i-- {
			if kept[i] != ControlMore && kept[i] != ControlAudioSubtitles {
				folded = append([]string{kept[i]}, folded...)
				kept = slices.Delete(kept, i, i+1)
				break
			}
		}
	}
	return kept, folded
}

func renderRow(list []string, facts ClientFacts) []RenderedControl {
	out := []RenderedControl{}
	for _, c := range list {
		enabled := true
		switch c {
		case ControlPreviousChapter, ControlNextChapter:
			enabled = facts.HasChapters
		case ControlNextItem:
			enabled = facts.HasNextItem
		case ControlSkipBack, ControlSkipForward, ControlRestart:
			enabled = facts.Seekable
		}
		out = append(out, RenderedControl{Control: c, Enabled: enabled})
	}
	return out
}

func whenHolds(when string, f ClientFacts) bool {
	switch when {
	case WhenAlways, "":
		return true
	case WhenHasChapters:
		return f.HasChapters
	case WhenHasItems:
		return f.HasItems
	case WhenHasVideo:
		return f.HasVideo
	case WhenHasMultipleAudio:
		return f.HasMultipleAudio
	case WhenHasSubtitles:
		return f.HasSubtitles
	case WhenHasLyrics:
		return f.HasLyrics
	case WhenHasMultipleVersions:
		return f.HasMultipleVersions
	}
	return false
}

const (
	actionRevealChrome    = "reveal-chrome"
	actionScrubBackward   = "scrub-backward"
	actionScrubForward    = "scrub-forward"
	actionFocusControls   = "focus-controls"
	actionOpenSheet       = "open-sheet"
	actionOpenQueue       = "open-queue"
	actionTogglePlay      = "toggle-play"
	actionExit            = "exit"
	actionPreviousItem    = "previous-item"
	actionNextItem        = "next-item"
	actionPreviousChapter = "previous-chapter"
	actionNextChapter     = "next-chapter"
	actionSkipBack        = "skip-back"
	actionSkipForward     = "skip-forward"
	actionNone            = "none"
)

func inputMap(spec ResolvedPlayerSpec, f ClientFacts) (DirectionalMap, ScrubberMap, CommandMap) {
	back := InputAction{Action: actionSkipBack, Seconds: spec.Skip.Back}
	forward := InputAction{Action: actionSkipForward, Seconds: spec.Skip.Forward}
	scrubBack := InputAction{Action: actionScrubBackward}
	scrubForward := InputAction{Action: actionScrubForward}
	reveal := InputAction{Action: actionRevealChrome}
	pair := func(mode string) (InputAction, InputAction) {
		switch mode {
		case "scrub":
			if f.Seekable {
				return scrubBack, scrubForward
			}
		case "skip-interval", "skip-interval-scrubber":
			if f.Seekable {
				return back, forward
			}
		case "item":
			return InputAction{Action: actionPreviousItem}, InputAction{Action: actionNextItem}
		case "chapter":
			if f.HasChapters {
				return InputAction{Action: actionPreviousChapter}, InputAction{Action: actionNextChapter}
			}
			if f.Seekable {
				return back, forward
			}
		}
		return reveal, reveal
	}
	var d DirectionalMap
	d.Left, d.Right = pair(spec.Inputs.Horizontal)
	d.Up, d.Down = reveal, reveal
	switch spec.Inputs.Vertical {
	case "default":
		d.Up, d.Down = InputAction{Action: actionFocusControls}, InputAction{Action: actionOpenSheet}
	case "queue":
		d.Up, d.Down = InputAction{Action: actionFocusControls}, InputAction{Action: actionOpenQueue}
	}
	// The focused scrubber scrubs whatever horizontal says (§6.2), except
	// under skip-interval-scrubber: there Left/Right skip and Select on the
	// scrubber enters scrub mode, so the stream stays seekable.
	s := ScrubberMap{Left: InputAction{Action: actionNone}, Right: InputAction{Action: actionNone}}
	switch {
	case f.Seekable && spec.Inputs.Horizontal == "skip-interval-scrubber":
		s = ScrubberMap{Left: back, Right: forward}
	case f.Seekable:
		s = ScrubberMap{Left: scrubBack, Right: scrubForward}
	}
	var c CommandMap
	c.PreviousTrack, c.NextTrack = pair(spec.Inputs.NextPrevious)
	switch {
	case !f.Seekable:
		c.Rewind, c.FastForward = InputAction{Action: actionNone}, InputAction{Action: actionNone}
	case spec.Inputs.Horizontal == "scrub":
		c.Rewind, c.FastForward = scrubBack, scrubForward
	default:
		c.Rewind, c.FastForward = back, forward
	}
	c.PlayPause = InputAction{Action: actionTogglePlay}
	c.Exit = InputAction{Action: actionExit}
	return d, s, c
}
