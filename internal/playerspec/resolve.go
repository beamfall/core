package playerspec

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
)

// Trust states that may shape the player (ADR-0246 §4.1). Every other state
// falls back to the stream-shape preset.
const (
	TrustBundled = "Bundled"
	TrustTrusted = "Trusted"
)

// Plugin is the played entity's owning plugin as the resolver sees it.
type Plugin struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Trust   string `json:"trust"`
	// ActionsAllowed is false when the plugin's executable handler is
	// refused or halted; action: entries are then dropped.
	ActionsAllowed bool              `json:"actionsAllowed"`
	Actions        []string          `json:"actions,omitempty"`
	EntityKinds    []string          `json:"entityKinds,omitempty"`
	MediaClasses   []string          `json:"mediaClasses,omitempty"`
	Specs          []json.RawMessage `json:"specs,omitempty"`
}

// LibraryPin pins a host preset or another spec of the same plugin.
type LibraryPin struct {
	Preset string `json:"preset,omitempty"`
	SpecID string `json:"specId,omitempty"`
}

// SkipOverride overrides one or both skip intervals.
type SkipOverride struct {
	Back    *int `json:"back,omitempty"`
	Forward *int `json:"forward,omitempty"`
}

// LibraryLayer is Manage → Library → Playback (§4.2 step 2).
type LibraryLayer struct {
	Pin          *LibraryPin   `json:"pin,omitempty"`
	Skip         *SkipOverride `json:"skip,omitempty"`
	SpeedDefault *float64      `json:"speedDefault,omitempty"`
	AutoplayNext *bool         `json:"autoplayNext,omitempty"`
}

// UserLayer is the Profile's overrides for this (plugin, spec) (§4.2 step 3).
// On a player display it is the originator Profile's.
type UserLayer struct {
	Skip          *SkipOverride `json:"skip,omitempty"`
	SpeedDefault  *float64      `json:"speedDefault,omitempty"`
	AutoplayNext  *bool         `json:"autoplayNext,omitempty"`
	AutoSkipIntro *bool         `json:"autoSkipIntro,omitempty"`
	// LegacySkipInterval is a pre-ADR-0246 Profile skip interval the user
	// set; it becomes a fixed override for the video stage only.
	LegacySkipInterval *int `json:"legacySkipInterval,omitempty"`
}

// SpecKey names the spec a resolution selected, the key Profile overrides are
// stored under (§4.2 step 3): the plugin and spec id, or an empty PluginID and
// the preset name for a host preset.
type SpecKey struct {
	PluginID string
	SpecID   string
}

// Key returns the SpecKey of a resolved spec's ref.
func (r Ref) Key() SpecKey {
	return SpecKey{PluginID: r.PluginID, SpecID: r.SpecID}
}

// Overlay lays o over u field by field: a field o sets wins.
func (u UserLayer) Overlay(o UserLayer) UserLayer {
	if o.Skip != nil {
		u.Skip = o.Skip
	}
	if o.SpeedDefault != nil {
		u.SpeedDefault = o.SpeedDefault
	}
	if o.AutoplayNext != nil {
		u.AutoplayNext = o.AutoplayNext
	}
	if o.AutoSkipIntro != nil {
		u.AutoSkipIntro = o.AutoSkipIntro
	}
	if o.LegacySkipInterval != nil {
		u.LegacySkipInterval = o.LegacySkipInterval
	}
	return u
}

// UserLayerFor is the user layer a resolution that selected key applies: the
// Profile-wide User with the stored override for that spec laid over it.
func (in Input) UserLayerFor(key SpecKey) UserLayer {
	return in.User.Overlay(in.UserOverrides[key])
}

// effectiveUserSkip is the user skip for a spec of the given stage: the legacy
// Profile skip interval applies to video-stage specs only, and a direction the
// Profile set for this spec beats it.
func effectiveUserSkip(u UserLayer, stage string) *SkipOverride {
	var skip SkipOverride
	if u.LegacySkipInterval != nil && stage == StageVideo {
		legacy := *u.LegacySkipInterval
		skip = SkipOverride{Back: &legacy, Forward: &legacy}
	}
	if u.Skip != nil {
		if u.Skip.Back != nil {
			skip.Back = u.Skip.Back
		}
		if u.Skip.Forward != nil {
			skip.Forward = u.Skip.Forward
		}
	}
	if skip.Back == nil && skip.Forward == nil {
		return nil
	}
	return &skip
}

// ClientUserLayer is the user layer a client lays over a spec resolved
// without it (§4.3: an offline pack's spec): the override stored for that
// spec over the Profile-wide layer, with the legacy skip interval folded into
// Skip for the spec's stage. The client clamps it to the §3.3 bounds and
// applies the same Profile policy core does.
func (in Input) ClientUserLayer(spec ResolvedPlayerSpec) UserLayer {
	u := in.UserLayerFor(spec.Ref.Key())
	u.Skip = effectiveUserSkip(u, spec.Stage)
	u.LegacySkipInterval = nil
	return u
}

// Policy is the managed-Profile clamp (§4.2 step 5).
type Policy struct {
	Managed             bool `json:"managed"`
	AutoplayAllowed     bool `json:"autoplayAllowed"`
	MinCountdownSeconds int  `json:"minCountdownSeconds,omitempty"`
}

// Facts are what core knows about the played Media before playback.
type Facts struct {
	HasVideo                 bool `json:"hasVideo"`
	HasChapters              bool `json:"hasChapters"`
	HasMultipleAudio         bool `json:"hasMultipleAudio"`
	HasSubtitles             bool `json:"hasSubtitles"`
	HasAudioDescription      bool `json:"hasAudioDescription"`
	AudioDescriptionSelected bool `json:"audioDescriptionSelected"`
	HasMultipleVersions      bool `json:"hasMultipleVersions"`
}

// Input is one resolution request: play × client × Profile.
type Input struct {
	Plugin     *Plugin      `json:"plugin,omitempty"`
	EntityKind string       `json:"entityKind,omitempty"`
	MediaClass string       `json:"mediaClass,omitempty"`
	Library    LibraryLayer `json:"library"`
	User       UserLayer    `json:"user"`
	// UserOverrides are the Profile's stored per-spec overrides. The one for
	// the selected spec is laid over User once step 1 has picked it, so an
	// override for one spec leaves every other spec alone.
	UserOverrides map[SpecKey]UserLayer `json:"-"`
	// OmitUserLayer resolves without the user layer (offline packs).
	OmitUserLayer bool   `json:"omitUserLayer,omitempty"`
	Policy        Policy `json:"policy"`
	Facts         Facts  `json:"facts"`
	// RenderingCapabilities is the client's declared profile. Nil means the
	// client declared none: nothing is filtered and nothing is refused.
	RenderingCapabilities []string `json:"renderingCapabilities"`
}

// Result is a resolution with its diagnostics. It never fails.
type Result struct {
	Spec        ResolvedPlayerSpec `json:"spec"`
	Diagnostics []Diagnostic       `json:"diagnostics"`
	Fallback    bool               `json:"fallback"`
}

// Resolve produces exactly one resolved spec (ADR-0246 §4.2). Any error in
// steps 1–7 falls back to the stream-shape preset with clamp, policy and host
// guarantees applied.
func Resolve(in Input) Result {
	return resolve(in, 0)
}

// ResolveInjectingFault runs Resolve with a fault injected at the given step
// (1–7). It exists for the conformance vectors that pin the fallback.
func ResolveInjectingFault(in Input, step int) Result {
	return resolve(in, step)
}

type autoplaySource string

const (
	sourcePreset  autoplaySource = "preset"
	sourcePlugin  autoplaySource = "plugin"
	sourceLibrary autoplaySource = "library"
	sourceUser    autoplaySource = "user"
)

type resolution struct {
	in       Input
	fault    int
	spec     ResolvedPlayerSpec
	ref      Ref
	required []string
	fromSpec bool
	source   autoplaySource
	diags    []Diagnostic
}

var errInjected = errors.New("injected fault")

func (r *resolution) step(n int) error {
	if r.fault == n {
		return fmt.Errorf("step %d: %w", n, errInjected)
	}
	return nil
}

func resolve(in Input, fault int) (result Result) {
	r := &resolution{in: in, fault: fault}
	err := func() (err error) {
		defer func() {
			if p := recover(); p != nil {
				err = fmt.Errorf("resolver panic: %v", p)
			}
		}()
		return r.full()
	}()
	if err != nil {
		return r.fallback()
	}
	return Result{Spec: r.finish(), Diagnostics: r.nonNilDiags()}
}

func (r *resolution) nonNilDiags() []Diagnostic {
	if r.diags == nil {
		return []Diagnostic{}
	}
	return r.diags
}

func (r *resolution) diag(code, path, specID string) {
	severity := SeverityWarning
	r.diags = append(r.diags, Diagnostic{Code: code, Severity: severity, Path: path, SpecID: specID})
}

func (r *resolution) full() error {
	base, pluginLayer, err := r.selectSpec()
	if err != nil {
		return err
	}
	merged, ok := presetMap(base)
	if !ok {
		return fmt.Errorf("unknown preset %q", base)
	}
	r.source = sourcePreset
	if pluginLayer != nil {
		if queue, ok := pluginLayer["queue"].(map[string]any); ok {
			if _, ok := queue["autoplayNext"]; ok {
				r.source = sourcePlugin
			}
		}
		merged = deepMerge(merged, pluginLayer)
	}
	if err := r.step(2); err != nil {
		return err
	}
	merged = deepMerge(merged, r.libraryLayer())
	if err := r.step(3); err != nil {
		return err
	}
	if !r.in.OmitUserLayer {
		// Step 1 has picked the spec: lay its stored override over the
		// Profile-wide layer, so policy below sees the same consent.
		r.in.User = r.in.UserLayerFor(r.ref.Key())
		merged = deepMerge(merged, r.userLayer(merged))
	}
	spec, err := decodeMerged(merged)
	if err != nil {
		return err
	}
	r.spec = spec
	r.resolveStage()
	if err := r.step(4); err != nil {
		return err
	}
	r.clamp()
	if err := r.step(5); err != nil {
		return err
	}
	r.policy()
	if err := r.step(6); err != nil {
		return err
	}
	r.filter()
	if err := r.step(7); err != nil {
		return err
	}
	r.predicates()
	return nil
}

// selectSpec is step 1 plus the Library pin of step 2. It returns the base
// preset and the plugin layer (nil when no plugin spec applies).
func (r *resolution) selectSpec() (string, map[string]any, error) {
	if err := r.step(1); err != nil {
		return "", nil, err
	}
	stream := StreamShapePreset(r.in.Facts.HasVideo)
	r.ref = Ref{SpecID: stream}
	pin := r.in.Library.Pin
	if pin != nil && pin.Preset != "" {
		if !slices.Contains(presetNames, pin.Preset) {
			return "", nil, fmt.Errorf("library pins unknown preset %q", pin.Preset)
		}
		r.ref = Ref{SpecID: pin.Preset}
		return pin.Preset, nil, nil
	}
	p := r.in.Plugin
	if p == nil {
		return stream, nil, nil
	}
	if p.Trust != TrustBundled && p.Trust != TrustTrusted {
		if len(p.Specs) > 0 {
			r.diag(CodePluginNotTrusted, "plugin.trust", "")
		}
		return stream, nil, nil
	}
	specs, diags := ValidateBundle(p.Specs, Context{EntityKinds: p.EntityKinds, MediaClasses: p.MediaClasses, Actions: p.Actions})
	r.diags = append(r.diags, diags...)
	var chosen *Validated
	if pin != nil && pin.SpecID != "" {
		for i := range specs {
			if specs[i].ID == pin.SpecID {
				chosen = &specs[i]
			}
		}
		if chosen == nil {
			r.diag(CodePinnedSpecMissing, "library.pin.specId", pin.SpecID)
		}
	}
	if chosen == nil {
		chosen = mostSpecific(specs, r.in.EntityKind, r.in.MediaClass)
	}
	if chosen == nil {
		return stream, nil, nil
	}
	base := chosen.Extends
	if base == "" {
		base = stream
	}
	layer := deepCopy(chosen.layer).(map[string]any)
	if !p.ActionsAllowed {
		if dropActions(layer) {
			r.diag(CodeActionsDropped, "more", chosen.ID)
		}
	}
	r.ref = Ref{PluginID: p.ID, SpecID: chosen.ID, PluginVersion: p.Version}
	r.required = slices.Clone(chosen.RequiredCapabilities)
	r.fromSpec = true
	return base, layer, nil
}

func mostSpecific(specs []Validated, kind, class string) *Validated {
	var best *Validated
	for i := range specs {
		if !specs[i].AppliesTo.matches(kind, class) {
			continue
		}
		if best == nil || specificity(specs[i].AppliesTo) > specificity(best.AppliesTo) {
			best = &specs[i]
		}
	}
	return best
}

func dropActions(layer map[string]any) bool {
	list, ok := layer["more"].([]any)
	if !ok {
		return false
	}
	kept := []any{}
	for _, item := range list {
		if s, _ := item.(string); len(s) >= len(ActionPrefix) && s[:len(ActionPrefix)] == ActionPrefix {
			continue
		}
		kept = append(kept, item)
	}
	layer["more"] = kept
	return len(kept) != len(list)
}

func skipLayer(o *SkipOverride) map[string]any {
	skip := map[string]any{}
	if o.Back != nil {
		skip["back"] = json.Number(fmt.Sprint(*o.Back))
	}
	if o.Forward != nil {
		skip["forward"] = json.Number(fmt.Sprint(*o.Forward))
	}
	return skip
}

func floatNumber(f float64) json.Number {
	return json.Number(es6Number(f))
}

func (r *resolution) libraryLayer() map[string]any {
	l := r.in.Library
	layer := map[string]any{}
	if l.Skip != nil {
		layer["skip"] = skipLayer(l.Skip)
	}
	if l.SpeedDefault != nil && !math.IsNaN(*l.SpeedDefault) && !math.IsInf(*l.SpeedDefault, 0) {
		layer["playbackOptions"] = map[string]any{"speed": map[string]any{"default": floatNumber(*l.SpeedDefault)}}
	}
	if l.AutoplayNext != nil {
		layer["queue"] = map[string]any{"autoplayNext": *l.AutoplayNext}
		r.source = sourceLibrary
	}
	return layer
}

func (r *resolution) userLayer(merged map[string]any) map[string]any {
	u := r.in.User
	layer := map[string]any{}
	if skip := effectiveUserSkip(u, r.stageOf(merged)); skip != nil {
		layer["skip"] = skipLayer(skip)
	}
	if u.SpeedDefault != nil && !math.IsNaN(*u.SpeedDefault) && !math.IsInf(*u.SpeedDefault, 0) {
		layer["playbackOptions"] = map[string]any{"speed": map[string]any{"default": floatNumber(*u.SpeedDefault)}}
	}
	if u.AutoplayNext != nil {
		layer["queue"] = map[string]any{"autoplayNext": *u.AutoplayNext}
		r.source = sourceUser
	}
	if u.AutoSkipIntro != nil && *u.AutoSkipIntro {
		markers, _ := merged["markers"].(map[string]any)
		if intro, _ := markers["intro"].(string); intro == MarkerOfferSkip || intro == MarkerAutoSkip {
			layer["markers"] = map[string]any{"intro": MarkerAutoSkip}
		}
	}
	return layer
}

func (r *resolution) stageOf(merged map[string]any) string {
	stage, _ := merged["stage"].(string)
	if stage == StageAuto {
		if r.in.Facts.HasVideo {
			return StageVideo
		}
		return StageAudio
	}
	return stage
}

func (r *resolution) resolveStage() {
	if r.spec.Stage == StageAuto {
		r.spec.Stage = StageAudio
		if r.in.Facts.HasVideo {
			r.spec.Stage = StageVideo
		}
	}
}

// clamp is step 4: the §3.3 host bounds.
func (r *resolution) clamp() {
	s := &r.spec
	s.Skip.Back = clampInt(s.Skip.Back, minSkip, maxSkip)
	s.Skip.Forward = clampInt(s.Skip.Forward, minSkip, maxSkip)
	steps := []float64{1}
	for _, step := range s.PlaybackOptions.Speed.Steps {
		if step >= minSpeedStep && step <= maxSpeedStep && !slices.Contains(steps, step) {
			steps = append(steps, step)
		}
	}
	sort.Float64s(steps)
	steps = keepNearestOne(steps, maxSpeedSteps)
	s.PlaybackOptions.Speed.Steps = steps
	s.PlaybackOptions.Speed.Default = math.Min(math.Max(s.PlaybackOptions.Speed.Default, minSpeedDefault), maxSpeedDefault)
	if r.in.Facts.AudioDescriptionSelected {
		s.PlaybackOptions.Speed.Default = 1
	}
	presets := []int{}
	for _, m := range s.PlaybackOptions.SleepTimer.PresetsMinutes {
		if m >= minSleepMinutes && m <= maxSleepMins && !slices.Contains(presets, m) && len(presets) < maxSleepPresets {
			presets = append(presets, m)
		}
	}
	s.PlaybackOptions.SleepTimer.PresetsMinutes = presets
	s.Transport.Primary = capList(dedupe(s.Transport.Primary), maxPrimary)
	secondary := []string{}
	for _, c := range dedupe(s.Transport.Secondary) {
		if !slices.Contains(s.Transport.Primary, c) {
			secondary = append(secondary, c)
		}
	}
	s.Transport.Secondary = capList(secondary, maxSecondary)
	more := []string{}
	actions := 0
	for _, m := range dedupe(s.More) {
		if len(more) == maxMore {
			break
		}
		if len(m) > len(ActionPrefix) && m[:len(ActionPrefix)] == ActionPrefix {
			if actions == maxMoreActions {
				continue
			}
			actions++
		}
		more = append(more, m)
	}
	s.More = more
	tabsSeen := map[string]bool{}
	tabsOut := []SheetTab{}
	for _, t := range s.Sheet.Tabs {
		if !tabsSeen[t.Tab] && len(tabsOut) < maxTabs {
			tabsSeen[t.Tab] = true
			tabsOut = append(tabsOut, t)
		}
	}
	s.Sheet.Tabs = tabsOut
	s.Queue.CountdownSeconds = clampInt(s.Queue.CountdownSeconds, minCountdown, maxCountdown)
}

// keepNearestOne trims sorted steps to max entries while keeping 1.0, by
// dropping the step farthest from 1.0 first.
func keepNearestOne(steps []float64, max int) []float64 {
	for len(steps) > max {
		lo, hi := steps[0], steps[len(steps)-1]
		if 1-lo >= hi-1 {
			steps = steps[1:]
		} else {
			steps = steps[:len(steps)-1]
		}
	}
	return steps
}

func clampInt(v, lo, hi int) int {
	return min(max(v, lo), hi)
}

func dedupe(list []string) []string {
	out := []string{}
	for _, s := range list {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func capList(list []string, n int) []string {
	if len(list) > n {
		return list[:n]
	}
	return list
}

// policy is step 5: managed-Profile limits and auto-skip consent.
func (r *resolution) policy() {
	s := &r.spec
	p := r.in.Policy
	if p.Managed && !p.AutoplayAllowed {
		s.Queue.AutoplayNext = false
	}
	// Audio is exempt from the still-watching prompt only when autoplay is
	// the host preset's or the user's own choice.
	s.Queue.StillWatchingPrompt = s.Queue.AutoplayNext &&
		(s.Stage == StageVideo || r.source == sourcePlugin || r.source == sourceLibrary)
	if p.Managed {
		floor := p.MinCountdownSeconds
		if floor <= 0 {
			floor = defaultManagedMinCountdownSecs
		}
		floor = clampInt(floor, minCountdown, maxCountdown)
		s.Queue.CountdownSeconds = max(s.Queue.CountdownSeconds, floor)
	}
	consent := !r.in.OmitUserLayer && r.in.User.AutoSkipIntro != nil && *r.in.User.AutoSkipIntro
	for _, kind := range segmentKinds {
		if s.Markers.get(kind) == MarkerAutoSkip && (!consent || kind != "intro") {
			s.Markers.set(kind, MarkerOfferSkip)
		}
	}
}

// filter is step 6: the client's rendering-capability profile.
func (r *resolution) filter() {
	caps := r.in.RenderingCapabilities
	if caps == nil {
		return
	}
	has := func(field, value string) bool {
		id := capabilityFor(field, value)
		return id == "" || slices.Contains(caps, id)
	}
	if r.fromSpec {
		var missing []string
		for _, id := range r.required {
			if !slices.Contains(caps, id) {
				missing = append(missing, id)
			}
		}
		if len(missing) > 0 {
			slices.Sort(missing)
			r.spec.Refusal = &Refusal{ReasonCode: RefusalMissingCapability, MissingCapabilities: missing}
		}
	}
	s := &r.spec
	optionControl := map[string]string{OptionSpeed: ControlSpeed, OptionSleepTimer: ControlSleepTimer, OptionKeyTempo: ControlKeyTempo}
	dropped := map[string]bool{}
	for _, key := range optionKeys {
		if optionOffered(*s, key) && !has("option", key) {
			setOptionOffered(s, key, false)
			if c, ok := optionControl[key]; ok {
				dropped[c] = true
			}
		}
	}
	keep := func(list []string) []string {
		out := []string{}
		for _, c := range list {
			if has("control", c) && !dropped[c] {
				out = append(out, c)
			}
		}
		return out
	}
	s.Transport.Primary = keep(s.Transport.Primary)
	s.Transport.Secondary = keep(s.Transport.Secondary)
	tabsOut := []SheetTab{}
	for _, t := range s.Sheet.Tabs {
		if has("tab", t.Tab) {
			tabsOut = append(tabsOut, t)
		}
	}
	s.Sheet.Tabs = tabsOut
	more := []string{}
	for _, m := range s.More {
		if has("more", m) {
			more = append(more, m)
		}
	}
	s.More = more
	shape, _ := Preset(StreamShapePreset(r.in.Facts.HasVideo))
	scalar := func(field string, value *string, presetValue string, allowsNone bool) {
		if has(field, *value) {
			return
		}
		switch {
		case has(field, presetValue):
			*value = presetValue
		case allowsNone:
			*value = None
		default:
			*value = presetValue
		}
	}
	scalar("horizontal", &s.Inputs.Horizontal, shape.Inputs.Horizontal, true)
	scalar("next-previous", &s.Inputs.NextPrevious, shape.Inputs.NextPrevious, false)
	scalar("vertical", &s.Inputs.Vertical, shape.Inputs.Vertical, true)
	scalar("system-skip", &s.Inputs.SystemSkip, shape.Inputs.SystemSkip, false)
	scalar("up-next", &s.Queue.UpNext, shape.Queue.UpNext, true)
	scalar("post-play", &s.Queue.PostPlay, shape.Queue.PostPlay, true)
	for _, kind := range segmentKinds {
		value := s.Markers.get(kind)
		scalar("marker", &value, shape.Markers.get(kind), true)
		s.Markers.set(kind, value)
	}
}

// predicates is step 7: the static predicates core already knows.
func (r *resolution) predicates() {
	s := &r.spec
	f := r.in.Facts
	known := map[string]bool{
		WhenAlways:              true,
		WhenHasChapters:         f.HasChapters,
		WhenHasVideo:            f.HasVideo,
		WhenHasMultipleAudio:    f.HasMultipleAudio,
		WhenHasSubtitles:        f.HasSubtitles,
		WhenHasMultipleVersions: f.HasMultipleVersions,
	}
	tabsOut := []SheetTab{}
	for _, t := range s.Sheet.Tabs {
		value, static := known[t.When]
		switch {
		case !static:
			tabsOut = append(tabsOut, t)
		case value:
			tabsOut = append(tabsOut, SheetTab{Tab: t.Tab, When: WhenAlways})
		}
	}
	s.Sheet.Tabs = tabsOut
	if !f.HasChapters {
		s.Transport.Primary = without(s.Transport.Primary, ControlChapters)
		s.Transport.Secondary = without(s.Transport.Secondary, ControlChapters)
	}
	s.PlaybackOptions.Quality.Offered = s.PlaybackOptions.Quality.Offered && f.HasVideo
	s.PlaybackOptions.Version.Offered = s.PlaybackOptions.Version.Offered && f.HasMultipleVersions
}

func without(list []string, drop string) []string {
	out := []string{}
	for _, s := range list {
		if s != drop {
			out = append(out, s)
		}
	}
	return out
}

// guarantees is step 8: the §6.2 surfaces nothing above may remove.
func guarantees(s *ResolvedPlayerSpec, f Facts) {
	if !slices.Contains(s.Transport.Primary, ControlPlayPause) {
		if len(s.Transport.Primary) >= maxPrimary {
			s.Transport.Primary = s.Transport.Primary[:maxPrimary-1]
		}
		at := len(s.Transport.Primary) / 2
		s.Transport.Primary = slices.Insert(s.Transport.Primary, at, ControlPlayPause)
	}
	if f.HasSubtitles || f.HasAudioDescription || f.HasMultipleAudio {
		if !slices.Contains(s.Transport.Primary, ControlAudioSubtitles) && !slices.Contains(s.Transport.Secondary, ControlAudioSubtitles) {
			s.Transport.Secondary = append(s.Transport.Secondary, ControlAudioSubtitles)
		}
		// A declared tab keeps its place, but no condition may hide it.
		for _, tab := range []string{TabAudio, TabSubtitles} {
			i := slices.IndexFunc(s.Sheet.Tabs, func(t SheetTab) bool { return t.Tab == tab })
			if i < 0 {
				s.Sheet.Tabs = append(s.Sheet.Tabs, SheetTab{Tab: tab, When: WhenAlways})
			} else {
				s.Sheet.Tabs[i].When = WhenAlways
			}
		}
	}
	if len(s.Sheet.Tabs) == 0 {
		s.Sheet.Tabs = []SheetTab{{Tab: TabInfo, When: WhenAlways}}
	}
}

func (r *resolution) finish() ResolvedPlayerSpec {
	guarantees(&r.spec, r.in.Facts)
	r.ref.PresetsVersion = PresetsVersion
	r.spec.SchemaVersion = SchemaVersion
	r.spec.Ref = r.ref
	r.spec.Ref.Digest = Digest(r.spec)
	return r.spec
}

// fallback applies steps 4, 5 and 8 to the stream-shape preset.
func (r *resolution) fallback() Result {
	name := StreamShapePreset(r.in.Facts.HasVideo)
	spec, err := Preset(name)
	if err != nil {
		panic(fmt.Sprintf("playerspec: embedded preset %s: %v", name, err))
	}
	fb := &resolution{in: r.in, spec: spec, ref: Ref{SpecID: name}, source: sourcePreset}
	fb.in.OmitUserLayer = true
	fb.clamp()
	fb.policy()
	diags := append(r.diags, Diagnostic{Code: CodeResolverFallback, Severity: SeverityWarning, Path: ""})
	return Result{Spec: fb.finish(), Diagnostics: diags, Fallback: true}
}
