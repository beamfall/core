package playerspec

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Diagnostic codes. Severity "error" fails the spec (and the plugin load);
// "warning" ignores the spec without failing the plugin.
const (
	CodeUnknownField               = "unknown-field"
	CodeUnknownValue               = "unknown-value"
	CodeInvalidType                = "invalid-type"
	CodeOutOfBounds                = "out-of-bounds"
	CodeMissingRequired            = "missing-required"
	CodeDuplicate                  = "duplicate"
	CodeSpeedStepsMissingOne       = "speed-steps-missing-one"
	CodeContradiction              = "contradiction"
	CodeEmptyTransport             = "empty-transport"
	CodeNoNavigation               = "no-navigation"
	CodeInvalidAction              = "invalid-action"
	CodeHostileMore                = "hostile-more"
	CodeAppliesToKind              = "applies-to-kind"
	CodeAppliesToClass             = "applies-to-class"
	CodeAmbiguousAppliesTo         = "ambiguous-applies-to"
	CodeUnknownExtends             = "unknown-extends"
	CodeInvalidID                  = "invalid-id"
	CodeRequiredCapabilityNotUsed  = "required-capability-not-used"
	CodeNewerSchemaVersion         = "newer-schema-version"
	CodePluginNotTrusted           = "plugin-not-trusted"
	CodeActionsDropped             = "actions-dropped"
	CodePinnedSpecMissing          = "pinned-spec-missing"
	CodeResolverFallback           = "resolver-fallback"
	SeverityError                  = "error"
	SeverityWarning                = "warning"
	maxPrimary, maxSecondary       = 5, 8
	maxMore, maxMoreActions        = 8, 4
	maxTabs, maxSpeedSteps         = 8, 10
	maxSleepPresets                = 8
	minSkip, maxSkip               = 5, 300
	minSpeedStep, maxSpeedStep     = 0.5, 3.0
	minSpeedDefault                = 0.75
	maxSpeedDefault                = 1.5
	minSleepMinutes, maxSleepMins  = 1, 720
	minCountdown, maxCountdown     = 5, 60
	defaultManagedMinCountdownSecs = 10
)

// Diagnostic is one validation or resolution finding.
type Diagnostic struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Path     string `json:"path"`
	SpecID   string `json:"specId,omitempty"`
}

// Context is what a spec is validated against: the declaring plugin's own
// entity kinds, media classes and Actions.
type Context struct {
	EntityKinds  []string `json:"entityKinds,omitempty"`
	MediaClasses []string `json:"mediaClasses,omitempty"`
	Actions      []string `json:"actions,omitempty"`
}

// AppliesTo is a spec's selector.
type AppliesTo struct {
	EntityKinds  []string `json:"entityKinds,omitempty"`
	MediaClasses []string `json:"mediaClasses,omitempty"`
}

// Validated is an accepted declared spec.
type Validated struct {
	ID                   string
	AppliesTo            AppliesTo
	Extends              string
	RequiredCapabilities []string
	// layer is the spec's presentational fields in declared form.
	layer map[string]any
}

var idPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

var declaredOnlyKeys = []string{"schemaVersion", "id", "appliesTo", "extends", "requiredCapabilities"}

var topLevelKeys = append(slices.Clone(declaredOnlyKeys),
	"stage", "audioStage", "transport", "skip", "inputs", "sheet", "playbackOptions", "queue", "markers", "more")

type validator struct {
	ctx    Context
	specID string
	diags  []Diagnostic
}

func (v *validator) add(code, path string) {
	severity := SeverityError
	if code == CodeNewerSchemaVersion {
		severity = SeverityWarning
	}
	v.diags = append(v.diags, Diagnostic{Code: code, Severity: severity, Path: path, SpecID: v.specID})
}

// ValidateSpec validates one declared spec fail-closed (ADR-0246 §3.3, §3.4,
// §4.1). ok is false when the spec must not be used; a newer schemaVersion is
// a warning, not an error, but the spec is still not used.
func ValidateSpec(raw []byte, ctx Context) (Validated, []Diagnostic, bool) {
	v := &validator{ctx: ctx}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil || dec.More() {
		v.add(CodeInvalidType, "")
		return Validated{}, v.diags, false
	}
	m, ok := doc.(map[string]any)
	if !ok {
		v.add(CodeInvalidType, "")
		return Validated{}, v.diags, false
	}
	if id, ok := m["id"].(string); ok {
		v.specID = id
	}
	version, present := m["schemaVersion"]
	if !present {
		v.add(CodeMissingRequired, "schemaVersion")
		return Validated{}, v.diags, false
	}
	n, isInt := intOf(version)
	if !isInt || n < 1 {
		v.add(CodeInvalidType, "schemaVersion")
		return Validated{}, v.diags, false
	}
	if n > SchemaVersion {
		v.add(CodeNewerSchemaVersion, "schemaVersion")
		return Validated{}, v.diags, false
	}
	out := v.walk(m)
	if v.failed() {
		return Validated{}, v.diags, false
	}
	v.checkMerged(out)
	if v.failed() {
		return Validated{}, v.diags, false
	}
	return out, v.diags, true
}

func (v *validator) failed() bool {
	return slices.ContainsFunc(v.diags, func(d Diagnostic) bool { return d.Severity == SeverityError })
}

func (v *validator) walk(m map[string]any) Validated {
	var out Validated
	v.keys(m, "", topLevelKeys)
	id, ok := m["id"]
	switch s, isString := id.(string); {
	case !ok:
		v.add(CodeMissingRequired, "id")
	case !isString:
		v.add(CodeInvalidType, "id")
	case !idPattern.MatchString(s):
		v.add(CodeInvalidID, "id")
	default:
		out.ID = s
	}
	if raw, ok := m["appliesTo"]; ok {
		out.AppliesTo = v.appliesTo(raw)
	}
	if raw, ok := m["extends"]; ok {
		s, isString := raw.(string)
		switch {
		case !isString:
			v.add(CodeInvalidType, "extends")
		case !slices.Contains(presetNames, s):
			v.add(CodeUnknownExtends, "extends")
		default:
			out.Extends = s
		}
	}
	if raw, ok := m["requiredCapabilities"]; ok {
		out.RequiredCapabilities = v.enumList(raw, "requiredCapabilities", CapabilityIDs(), 0)
	}
	v.enum(m, "stage", "stage", stages)
	if sub, ok := v.object(m, "audioStage", "audioStage", []string{"artworkSlot", "subtitleLine"}); ok {
		v.enum(sub, "artworkSlot", "audioStage.artworkSlot", artworkSlots())
		v.enum(sub, "subtitleLine", "audioStage.subtitleLine", subtitleLines)
	}
	if sub, ok := v.object(m, "transport", "transport", []string{"primary", "secondary"}); ok {
		if raw, ok := sub["primary"]; ok {
			v.enumList(raw, "transport.primary", controls, maxPrimary)
		}
		if raw, ok := sub["secondary"]; ok {
			v.enumList(raw, "transport.secondary", controls, maxSecondary)
		}
	}
	if sub, ok := v.object(m, "skip", "skip", []string{"back", "forward"}); ok {
		v.intRange(sub, "back", "skip.back", minSkip, maxSkip)
		v.intRange(sub, "forward", "skip.forward", minSkip, maxSkip)
	}
	if sub, ok := v.object(m, "inputs", "inputs", []string{"horizontal", "nextPrevious", "vertical", "systemSkip"}); ok {
		v.enum(sub, "horizontal", "inputs.horizontal", horizontalValues)
		v.enum(sub, "nextPrevious", "inputs.nextPrevious", nextPreviousValues)
		v.enum(sub, "vertical", "inputs.vertical", verticalValues)
		v.enum(sub, "systemSkip", "inputs.systemSkip", systemSkipValues)
	}
	if sub, ok := v.object(m, "sheet", "sheet", []string{"tabs"}); ok {
		v.sheetTabs(sub)
	}
	if sub, ok := v.object(m, "playbackOptions", "playbackOptions", optionKeys); ok {
		v.playbackOptions(sub)
	}
	if sub, ok := v.object(m, "queue", "queue", []string{"upNext", "autoplayNext", "postPlay", "countdownSeconds"}); ok {
		v.enum(sub, "upNext", "queue.upNext", upNextValues)
		v.boolean(sub, "autoplayNext", "queue.autoplayNext")
		v.enum(sub, "postPlay", "queue.postPlay", postPlayValues)
		v.intRange(sub, "countdownSeconds", "queue.countdownSeconds", minCountdown, maxCountdown)
	}
	if sub, ok := v.object(m, "markers", "markers", segmentKinds); ok {
		for _, kind := range segmentKinds {
			v.enum(sub, kind, "markers."+kind, markerBehaviours)
		}
	}
	if raw, ok := m["more"]; ok {
		v.more(raw)
	}
	out.layer = map[string]any{}
	for k, val := range m {
		if !slices.Contains(declaredOnlyKeys, k) {
			out.layer[k] = deepCopy(val)
		}
	}
	return out
}

func (v *validator) keys(m map[string]any, path string, allowed []string) {
	unknown := []string{}
	for k := range m {
		if !slices.Contains(allowed, k) {
			unknown = append(unknown, k)
		}
	}
	slices.Sort(unknown)
	for _, k := range unknown {
		v.add(CodeUnknownField, join(path, k))
	}
}

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func (v *validator) object(m map[string]any, key, path string, allowed []string) (map[string]any, bool) {
	raw, ok := m[key]
	if !ok {
		return nil, false
	}
	sub, ok := raw.(map[string]any)
	if !ok {
		v.add(CodeInvalidType, path)
		return nil, false
	}
	v.keys(sub, path, allowed)
	return sub, true
}

func (v *validator) enum(m map[string]any, key, path string, values []string) {
	raw, ok := m[key]
	if !ok {
		return
	}
	s, isString := raw.(string)
	if !isString {
		v.add(CodeInvalidType, path)
		return
	}
	if !slices.Contains(values, s) {
		v.add(CodeUnknownValue, path)
	}
}

func (v *validator) boolean(m map[string]any, key, path string) {
	if raw, ok := m[key]; ok {
		if _, isBool := raw.(bool); !isBool {
			v.add(CodeInvalidType, path)
		}
	}
}

func (v *validator) intRange(m map[string]any, key, path string, lo, hi int64) {
	raw, ok := m[key]
	if !ok {
		return
	}
	n, isInt := intOf(raw)
	if !isInt {
		v.add(CodeInvalidType, path)
		return
	}
	if n < lo || n > hi {
		v.add(CodeOutOfBounds, path)
	}
}

// enumList checks a list of closed values with no duplicates and an optional
// maximum length, returning the accepted values.
func (v *validator) enumList(raw any, path string, values []string, max int) []string {
	list, ok := raw.([]any)
	if !ok {
		v.add(CodeInvalidType, path)
		return nil
	}
	if max > 0 && len(list) > max {
		v.add(CodeOutOfBounds, path)
	}
	seen := map[string]bool{}
	out := []string{}
	for i, item := range list {
		itemPath := fmt.Sprintf("%s[%d]", path, i)
		s, isString := item.(string)
		switch {
		case !isString:
			v.add(CodeInvalidType, itemPath)
		case !slices.Contains(values, s):
			v.add(CodeUnknownValue, itemPath)
		case seen[s]:
			v.add(CodeDuplicate, itemPath)
		default:
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func (v *validator) appliesTo(raw any) AppliesTo {
	var out AppliesTo
	m, ok := raw.(map[string]any)
	if !ok {
		v.add(CodeInvalidType, "appliesTo")
		return out
	}
	v.keys(m, "appliesTo", []string{"entityKinds", "mediaClasses"})
	out.EntityKinds = v.selectorList(m, "entityKinds", v.ctx.EntityKinds, CodeAppliesToKind)
	out.MediaClasses = v.selectorList(m, "mediaClasses", v.ctx.MediaClasses, CodeAppliesToClass)
	return out
}

func (v *validator) selectorList(m map[string]any, key string, declared []string, code string) []string {
	raw, ok := m[key]
	if !ok {
		return nil
	}
	path := "appliesTo." + key
	list, ok := raw.([]any)
	if !ok {
		v.add(CodeInvalidType, path)
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for i, item := range list {
		itemPath := fmt.Sprintf("%s[%d]", path, i)
		s, isString := item.(string)
		switch {
		case !isString:
			v.add(CodeInvalidType, itemPath)
		case !slices.Contains(declared, s):
			v.add(code, itemPath)
		case seen[s]:
			v.add(CodeDuplicate, itemPath)
		default:
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func (v *validator) sheetTabs(sheet map[string]any) {
	raw, ok := sheet["tabs"]
	if !ok {
		return
	}
	list, ok := raw.([]any)
	if !ok {
		v.add(CodeInvalidType, "sheet.tabs")
		return
	}
	if len(list) > maxTabs {
		v.add(CodeOutOfBounds, "sheet.tabs")
	}
	seen := map[string]bool{}
	for i, item := range list {
		path := fmt.Sprintf("sheet.tabs[%d]", i)
		tab, ok := item.(map[string]any)
		if !ok {
			v.add(CodeInvalidType, path)
			continue
		}
		v.keys(tab, path, []string{"tab", "when"})
		name, present := tab["tab"]
		s, isString := name.(string)
		switch {
		case !present:
			v.add(CodeMissingRequired, path+".tab")
		case !isString:
			v.add(CodeInvalidType, path+".tab")
		case !slices.Contains(tabs, s):
			v.add(CodeUnknownValue, path+".tab")
		case seen[s]:
			v.add(CodeDuplicate, path+".tab")
		default:
			seen[s] = true
		}
		v.enum(tab, "when", path+".when", whens)
	}
}

func (v *validator) playbackOptions(options map[string]any) {
	if speed, ok := v.object(options, OptionSpeed, "playbackOptions.speed", []string{"offered", "steps", "default", "remember"}); ok {
		v.boolean(speed, "offered", "playbackOptions.speed.offered")
		v.speedSteps(speed)
		if raw, ok := speed["default"]; ok {
			f, isNumber := floatOf(raw)
			switch {
			case !isNumber:
				v.add(CodeInvalidType, "playbackOptions.speed.default")
			case f < minSpeedDefault || f > maxSpeedDefault:
				v.add(CodeOutOfBounds, "playbackOptions.speed.default")
			}
		}
		v.enum(speed, "remember", "playbackOptions.speed.remember", speedRemember)
	}
	sleepKeys := []string{"offered", "presetsMinutes", "endOfItem", "endOfChapter"}
	if sleep, ok := v.object(options, OptionSleepTimer, "playbackOptions.sleep-timer", sleepKeys); ok {
		v.boolean(sleep, "offered", "playbackOptions.sleep-timer.offered")
		v.boolean(sleep, "endOfItem", "playbackOptions.sleep-timer.endOfItem")
		v.boolean(sleep, "endOfChapter", "playbackOptions.sleep-timer.endOfChapter")
		v.sleepPresets(sleep)
	}
	for _, key := range []string{OptionTrimSilence, OptionKeyTempo} {
		if option, ok := v.object(options, key, "playbackOptions."+key, []string{"offered"}); ok {
			v.boolean(option, "offered", "playbackOptions."+key+".offered")
		}
	}
	conditional := map[string]string{OptionQuality: "when-video", OptionVersion: "when-multiple"}
	for _, key := range []string{OptionQuality, OptionVersion} {
		option, ok := v.object(options, key, "playbackOptions."+key, []string{"offered"})
		if !ok {
			continue
		}
		raw, ok := option["offered"]
		if !ok {
			continue
		}
		path := "playbackOptions." + key + ".offered"
		switch t := raw.(type) {
		case bool:
			if t {
				v.add(CodeUnknownValue, path)
			}
		case string:
			if t != conditional[key] {
				v.add(CodeUnknownValue, path)
			}
		default:
			v.add(CodeInvalidType, path)
		}
	}
}

func (v *validator) speedSteps(speed map[string]any) {
	raw, ok := speed["steps"]
	if !ok {
		return
	}
	path := "playbackOptions.speed.steps"
	list, ok := raw.([]any)
	if !ok {
		v.add(CodeInvalidType, path)
		return
	}
	if len(list) > maxSpeedSteps || len(list) == 0 {
		v.add(CodeOutOfBounds, path)
	}
	hasOne := false
	seen := map[float64]bool{}
	for i, item := range list {
		itemPath := fmt.Sprintf("%s[%d]", path, i)
		f, isNumber := floatOf(item)
		switch {
		case !isNumber:
			v.add(CodeInvalidType, itemPath)
		case f < minSpeedStep || f > maxSpeedStep:
			v.add(CodeOutOfBounds, itemPath)
		case seen[f]:
			v.add(CodeDuplicate, itemPath)
		default:
			seen[f] = true
			hasOne = hasOne || f == 1
		}
	}
	if len(list) > 0 && !hasOne {
		v.add(CodeSpeedStepsMissingOne, path)
	}
}

func (v *validator) sleepPresets(sleep map[string]any) {
	raw, ok := sleep["presetsMinutes"]
	if !ok {
		return
	}
	path := "playbackOptions.sleep-timer.presetsMinutes"
	list, ok := raw.([]any)
	if !ok {
		v.add(CodeInvalidType, path)
		return
	}
	if len(list) > maxSleepPresets {
		v.add(CodeOutOfBounds, path)
	}
	seen := map[int64]bool{}
	for i, item := range list {
		itemPath := fmt.Sprintf("%s[%d]", path, i)
		n, isInt := intOf(item)
		switch {
		case !isInt:
			v.add(CodeInvalidType, itemPath)
		case n < minSleepMinutes || n > maxSleepMins:
			v.add(CodeOutOfBounds, itemPath)
		case seen[n]:
			v.add(CodeDuplicate, itemPath)
		default:
			seen[n] = true
		}
	}
}

func (v *validator) more(raw any) {
	list, ok := raw.([]any)
	if !ok {
		v.add(CodeInvalidType, "more")
		return
	}
	if len(list) > maxMore {
		v.add(CodeOutOfBounds, "more")
	}
	seen := map[string]bool{}
	actions := 0
	for i, item := range list {
		path := fmt.Sprintf("more[%d]", i)
		s, isString := item.(string)
		if !isString {
			v.add(CodeInvalidType, path)
			continue
		}
		if seen[s] {
			v.add(CodeDuplicate, path)
			continue
		}
		seen[s] = true
		id, isAction := strings.CutPrefix(s, ActionPrefix)
		switch {
		case !isAction:
			if !slices.Contains(hostMoreActions, s) {
				v.add(CodeUnknownValue, path)
			}
		case slices.Contains(hostMoreActions, id) || slices.Contains(controls, id):
			// A plugin Action may not pass itself off as a host action.
			v.add(CodeHostileMore, path)
		case !slices.Contains(v.ctx.Actions, id):
			v.add(CodeInvalidAction, path)
		default:
			actions++
		}
	}
	if actions > maxMoreActions {
		v.add(CodeOutOfBounds, "more")
	}
}

// checkMerged runs the rules that need the inherited preset: one home per
// concept, transport and navigation sanity, and requiredCapabilities ⊆ used
// under every base the spec may resolve over.
// Without extends the spec must hold over either stream-shape preset.
func (v *validator) checkMerged(spec Validated) {
	bases := []string{PresetVideo, PresetAudioTrack}
	if spec.Extends != "" {
		bases = []string{spec.Extends}
	}
	reported := map[Diagnostic]bool{}
	// used counts the bases a capability is used under: a required
	// capability must be used whichever preset the spec resolves over.
	used := map[string]int{}
	for _, base := range bases {
		preset, _ := presetMap(base)
		merged, err := decodeMerged(deepMerge(preset, spec.layer))
		if err != nil {
			v.add(CodeInvalidType, "")
			return
		}
		for _, id := range UsedCapabilities(merged) {
			used[id]++
		}
		before := len(v.diags)
		v.mergedRules(merged)
		fresh := v.diags[before:]
		v.diags = v.diags[:before]
		for _, d := range fresh {
			if !reported[d] {
				reported[d] = true
				v.diags = append(v.diags, d)
			}
		}
	}
	for i, id := range spec.RequiredCapabilities {
		if used[id] != len(bases) {
			v.add(CodeRequiredCapabilityNotUsed, fmt.Sprintf("requiredCapabilities[%d]", i))
		}
	}
}

func (v *validator) mergedRules(spec ResolvedPlayerSpec) {
	t := spec.Transport
	if len(t.Primary) == 0 {
		v.add(CodeEmptyTransport, "transport.primary")
	}
	primary := t.Primary
	if !slices.Contains(primary, ControlPlayPause) {
		primary = append(slices.Clone(primary), ControlPlayPause)
	}
	if len(primary) > maxPrimary {
		v.add(CodeOutOfBounds, "transport.primary")
	}
	for i, c := range t.Secondary {
		if slices.Contains(t.Primary, c) {
			v.add(CodeDuplicate, fmt.Sprintf("transport.secondary[%d]", i))
		}
	}
	all := append(slices.Clone(t.Primary), t.Secondary...)
	homes := map[string]string{
		ControlSpeed: OptionSpeed, ControlSleepTimer: OptionSleepTimer, ControlKeyTempo: OptionKeyTempo,
	}
	for _, control := range []string{ControlSpeed, ControlSleepTimer, ControlKeyTempo} {
		if slices.Contains(all, control) && !optionOffered(spec, homes[control]) {
			v.add(CodeContradiction, "playbackOptions."+homes[control]+".offered")
		}
	}
	if spec.Inputs.Horizontal == None && spec.Inputs.Vertical == None {
		v.add(CodeNoNavigation, "inputs")
	}
}

// ValidateBundle validates every spec a plugin declares, then the bundle
// rules: unique ids and no two specs selecting the same target at the same
// specificity. It returns the specs that may be used.
func ValidateBundle(raws []json.RawMessage, ctx Context) ([]Validated, []Diagnostic) {
	var accepted []Validated
	var diags []Diagnostic
	ids := map[string]bool{}
	for i, raw := range raws {
		spec, d, ok := ValidateSpec(raw, ctx)
		diags = append(diags, d...)
		if !ok {
			continue
		}
		if ids[spec.ID] {
			diags = append(diags, Diagnostic{Code: CodeDuplicate, Severity: SeverityError, Path: fmt.Sprintf("playerSpecs[%d].id", i), SpecID: spec.ID})
			continue
		}
		ids[spec.ID] = true
		for _, other := range accepted {
			if selectorsOverlap(spec.AppliesTo, other.AppliesTo) {
				diags = append(diags, Diagnostic{Code: CodeAmbiguousAppliesTo, Severity: SeverityError, Path: fmt.Sprintf("playerSpecs[%d].appliesTo", i), SpecID: spec.ID})
			}
		}
		accepted = append(accepted, spec)
	}
	if slices.ContainsFunc(diags, func(d Diagnostic) bool { return d.Severity == SeverityError }) {
		return nil, diags
	}
	return accepted, diags
}

func selectorsOverlap(a, b AppliesTo) bool {
	if specificity(a) != specificity(b) {
		return false
	}
	kinds := len(a.EntityKinds) == 0 || intersects(a.EntityKinds, b.EntityKinds)
	classes := len(a.MediaClasses) == 0 || intersects(a.MediaClasses, b.MediaClasses)
	return kinds && classes
}

func intersects(a, b []string) bool {
	return slices.ContainsFunc(a, func(s string) bool { return slices.Contains(b, s) })
}

// specificity ranks a selector: kind+class (3) > kind (2) > class (1) >
// catch-all (0).
func specificity(a AppliesTo) int {
	switch {
	case len(a.EntityKinds) > 0 && len(a.MediaClasses) > 0:
		return 3
	case len(a.EntityKinds) > 0:
		return 2
	case len(a.MediaClasses) > 0:
		return 1
	}
	return 0
}

func (a AppliesTo) matches(kind, class string) bool {
	if len(a.EntityKinds) > 0 && !slices.Contains(a.EntityKinds, kind) {
		return false
	}
	if len(a.MediaClasses) > 0 && !slices.Contains(a.MediaClasses, class) {
		return false
	}
	return true
}

func intOf(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := n.Int64()
	return i, err == nil
}

func floatOf(v any) (float64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := n.Float64()
	return f, err == nil
}
