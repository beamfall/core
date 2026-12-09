package playerspec

// ResolvedPlayerSpec is the one Player Spec a play renders (ADR-0246 §4.3).
// Every field is populated: core resolves conditional offers, static
// predicates and host guarantees before it leaves the server. It is carried
// non-null on every playback-info response.
type ResolvedPlayerSpec struct {
	SchemaVersion   int             `json:"schemaVersion"`
	Ref             Ref             `json:"ref"`
	Stage           string          `json:"stage"`
	AudioStage      AudioStage      `json:"audioStage"`
	Transport       Transport       `json:"transport"`
	Skip            Skip            `json:"skip"`
	Inputs          Inputs          `json:"inputs"`
	Sheet           Sheet           `json:"sheet"`
	PlaybackOptions PlaybackOptions `json:"playbackOptions"`
	Queue           Queue           `json:"queue"`
	Markers         Markers         `json:"markers"`
	More            []string        `json:"more"`
	// Refusal is set when the client lacks a capability the spec requires.
	// The client must not start the play; browse surfaces are unaffected.
	Refusal *Refusal `json:"refusal,omitempty"`
}

// Ref names what was rendered. PluginID is empty for a host preset, whose
// SpecID is the preset name. Digest is lowercase hex SHA-256 over the RFC 8785
// canonical JSON of the resolved spec without ref.
type Ref struct {
	PluginID       string `json:"pluginId"`
	SpecID         string `json:"specId"`
	PluginVersion  string `json:"pluginVersion"`
	PresetsVersion string `json:"presetsVersion"`
	Digest         string `json:"digest"`
}

// AudioStage configures the audio-only stage.
type AudioStage struct {
	ArtworkSlot  string `json:"artworkSlot"`
	SubtitleLine string `json:"subtitleLine"`
}

// Transport holds the ordered control rows.
type Transport struct {
	Primary   []string `json:"primary"`
	Secondary []string `json:"secondary"`
}

// Skip intervals in whole seconds.
type Skip struct {
	Back    int `json:"back"`
	Forward int `json:"forward"`
}

// Inputs maps directional, next/previous and system-skip input.
type Inputs struct {
	Horizontal   string `json:"horizontal"`
	NextPrevious string `json:"nextPrevious"`
	Vertical     string `json:"vertical"`
	SystemSkip   string `json:"systemSkip"`
}

// Sheet lists the info sheet's tabs in order.
type Sheet struct {
	Tabs []SheetTab `json:"tabs"`
}

// SheetTab is one tab. When is "always" unless the predicate can change during
// playback (has-items, has-lyrics); core evaluates every other predicate.
type SheetTab struct {
	Tab  string `json:"tab"`
	When string `json:"when"`
}

// PlaybackOptions lists every option with its resolved offer.
type PlaybackOptions struct {
	Speed       SpeedOption      `json:"speed"`
	SleepTimer  SleepTimerOption `json:"sleep-timer"`
	TrimSilence Offer            `json:"trim-silence"`
	KeyTempo    Offer            `json:"key-tempo"`
	Quality     Offer            `json:"quality"`
	Version     Offer            `json:"version"`
}

// SpeedOption configures playback speed.
type SpeedOption struct {
	Offered  bool      `json:"offered"`
	Steps    []float64 `json:"steps"`
	Default  float64   `json:"default"`
	Remember string    `json:"remember"`
}

// SleepTimerOption configures the sleep timer.
type SleepTimerOption struct {
	Offered        bool  `json:"offered"`
	PresetsMinutes []int `json:"presetsMinutes"`
	EndOfItem      bool  `json:"endOfItem"`
	EndOfChapter   bool  `json:"endOfChapter"`
}

// Offer is an option with only an offered flag.
type Offer struct {
	Offered bool `json:"offered"`
}

// Queue configures up-next and post-play.
type Queue struct {
	UpNext           string `json:"upNext"`
	AutoplayNext     bool   `json:"autoplayNext"`
	PostPlay         string `json:"postPlay"`
	CountdownSeconds int    `json:"countdownSeconds"`
	// StillWatchingPrompt is the policy result (§4.2 step 5); clients
	// re-check it for managed Profiles.
	StillWatchingPrompt bool `json:"stillWatchingPrompt"`
}

// Markers gives the affordance for each Marker segment kind.
type Markers struct {
	Intro   string `json:"intro"`
	Recap   string `json:"recap"`
	Credits string `json:"credits"`
	Ad      string `json:"ad"`
}

// Refusal is the ADR-0138 per-play "unsupported on this client" answer.
type Refusal struct {
	ReasonCode          string   `json:"reasonCode"`
	MissingCapabilities []string `json:"missingCapabilities"`
}

// RefusalMissingCapability is the only v1 refusal reason.
const RefusalMissingCapability = "missing-rendering-capability"

// OfflineSpec is what an offline pack stores: the spec resolved without the
// user layer, with the versions a client needs to re-apply overrides locally.
type OfflineSpec struct {
	SchemaVersion  int                `json:"schema_version"`
	PresetsVersion string             `json:"presets_version"`
	Spec           ResolvedPlayerSpec `json:"spec"`
}

func (m Markers) get(kind string) string {
	switch kind {
	case "intro":
		return m.Intro
	case "recap":
		return m.Recap
	case "credits":
		return m.Credits
	case "ad":
		return m.Ad
	}
	return ""
}

func (m *Markers) set(kind, value string) {
	switch kind {
	case "intro":
		m.Intro = value
	case "recap":
		m.Recap = value
	case "credits":
		m.Credits = value
	case "ad":
		m.Ad = value
	}
}

func (s ResolvedPlayerSpec) clone() ResolvedPlayerSpec {
	out := s
	out.Transport.Primary = append([]string{}, s.Transport.Primary...)
	out.Transport.Secondary = append([]string{}, s.Transport.Secondary...)
	out.Sheet.Tabs = append([]SheetTab{}, s.Sheet.Tabs...)
	out.PlaybackOptions.Speed.Steps = append([]float64{}, s.PlaybackOptions.Speed.Steps...)
	out.PlaybackOptions.SleepTimer.PresetsMinutes = append([]int{}, s.PlaybackOptions.SleepTimer.PresetsMinutes...)
	out.More = append([]string{}, s.More...)
	if s.Refusal != nil {
		r := *s.Refusal
		r.MissingCapabilities = append([]string{}, s.Refusal.MissingCapabilities...)
		out.Refusal = &r
	}
	return out
}
