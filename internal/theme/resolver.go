// Package theme is core's port of the Beamfall theme resolver (ADR-0231 D2,
// D3, D5, D6): it validates theme documents and resolves an ordered list of
// them into the dark and light palettes, knobs, scales and contrast repairs.
//
// The normative text is the design system's docs/design/theme-resolver-spec.md
// and the reference implementation is tokens/theme/resolver.mjs. Both stay in
// the private design-system repo until CORE-1249 picks their licence, so the
// golden vectors are read from a sibling checkout at test time and are not
// copied here. Core stores theme documents, never resolved output: Resolve is
// how a write is checked and how its repairs are reported.
package theme

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

// SchemaVersion is the theme document version this port resolves.
const SchemaVersion = 3

// TokenRelease is the design-token release the base palettes come from
// (spec §4.1, §10). It is pinned together with SchemaVersion.
const TokenRelease = "1.3.0"

// Roles lists every colour role of a resolved scheme, in output order (§2).
var Roles = []string{
	"bg-root", "bg-surface", "bg-raised", "bg-overlay", "line", "line-soft", "border-strong",
	"text", "text-muted", "accent", "accent-ink", "accent-on-light", "focus-ring",
	"state-direct", "state-remote", "state-restricted", "state-warning", "state-danger",
}

// v2Roles are the 15 roles a v2 Skin may override (§3.2), in v2 order.
var v2Roles = []string{
	"accent", "accent-ink", "accent-on-light", "bg-raised", "bg-root", "bg-surface", "border-strong",
	"line", "state-danger", "state-direct", "state-remote", "state-restricted", "state-warning",
	"text", "text-muted",
}

var v2BaseScheme = map[string]string{"cinema": "dark", "workbench-dark": "dark", "workbench": "light"}

var (
	schemes      = []string{"dark", "light"}
	moods        = []string{"muted", "balanced", "vivid"}
	neutralRoles = []string{"bg-root", "bg-surface", "bg-raised", "bg-overlay", "line", "border-strong", "text", "text-muted"}
	accentRoles  = []string{"accent", "accent-ink", "accent-on-light", "focus-ring"}
	surfaces     = []string{"bg-root", "bg-surface", "bg-raised"}
)

// knobNames is the §3.1 knob table order; knobValues lists each knob's
// closed values, the first being the default.
var knobNames = []string{"shape", "density", "type_scale", "typeface", "motion", "material", "artwork_tint"}

var knobValues = map[string][]string{
	"shape":        {"standard", "sharp", "round"},
	"density":      {"standard", "compact", "comfortable"},
	"type_scale":   {"standard", "small", "large", "larger"},
	"typeface":     {"house", "system"},
	"motion":       {"full", "reduced", "none"},
	"material":     {"glass", "solid"},
	"artwork_tint": {"on", "off"},
}

var deviceKnobs = []string{"density", "type_scale"}

var neutralWeight = map[string]float64{
	"bg-root": 0.35, "bg-surface": 0.35, "bg-raised": 0.35, "bg-overlay": 0.35,
	"line": 0.45, "border-strong": 0.45, "text": 0.12, "text-muted": 0.35,
}

const neutralChromaCap = 0.06

type moodFactor struct{ neutral, accent float64 }

var moodFactors = map[string]moodFactor{
	"muted":    {neutral: 0.5, accent: 0.7},
	"balanced": {neutral: 1, accent: 1},
	"vivid":    {neutral: 1.6, accent: 1.2},
}

var surfaceRange = map[string][2]float64{"dark": {0, 0.32}, "light": {0.9, 1}}

var scaleValues = map[string]map[string]float64{
	"radius":  {"standard": 1, "sharp": 0.5, "round": 1.5},
	"spacing": {"standard": 1, "compact": 0.875, "comfortable": 1.125},
	"type":    {"standard": 1, "small": 0.9, "large": 1.15, "larger": 1.3},
}

const maxNameRunes = 64

// Rejection is the one error a resolution can return for its input (§3.3):
// a code from the spec, an RFC 6901 pointer into the offending layer, and the
// layer's zero-based index (-1 for device adjustments).
type Rejection struct {
	Code  string `json:"code"`
	Path  string `json:"path"`
	Layer int    `json:"layer"`
}

func (r *Rejection) Error() string {
	path := r.Path
	if path == "" {
		path = "/"
	}
	if r.Layer < 0 {
		return fmt.Sprintf("theme device adjustments: %s at %s", r.Code, path)
	}
	return fmt.Sprintf("theme layer %d: %s at %s", r.Layer, r.Code, path)
}

// Options carries the operating-system settings and device adjustments of §8.
type Options struct {
	HighContrast       bool
	ReduceTransparency bool
	ReduceMotion       bool
	// Device is the decoded device-adjustment object (ADR-0231 D5 layer 4);
	// it is used only when HasDevice is set, so a JSON null is still checked.
	Device    any
	HasDevice bool
}

// Knobs is the resolved knob set (§9).
type Knobs struct {
	Shape       string `json:"shape"`
	Density     string `json:"density"`
	TypeScale   string `json:"typeScale"`
	Typeface    string `json:"typeface"`
	Motion      string `json:"motion"`
	Material    string `json:"material"`
	ArtworkTint string `json:"artworkTint"`
}

// Scales are the multipliers a client applies to its own token scales (§8.4).
type Scales struct {
	Radius  float64 `json:"radius"`
	Spacing float64 `json:"spacing"`
	Type    float64 `json:"type"`
}

// Repair is one change the resolver made (§7). Floor and Against are set
// for contrast repairs only.
type Repair struct {
	Scheme  string   `json:"scheme"`
	Role    string   `json:"role"`
	From    string   `json:"from"`
	To      string   `json:"to"`
	Reason  string   `json:"reason"`
	Floor   *float64 `json:"floor,omitempty"`
	Against []string `json:"against,omitempty"`
}

// Result is a successful resolution (§9). Dark and Light map every role to
// canonical hex.
type Result struct {
	SchemaVersion int               `json:"schemaVersion"`
	Dark          map[string]string `json:"dark"`
	Light         map[string]string `json:"light"`
	Knobs         Knobs             `json:"knobs"`
	Scales        Scales            `json:"scales"`
	Repairs       []Repair          `json:"repairs"`
}

// Decode parses one JSON theme document into the generic form Validate and
// Resolve take. It checks JSON syntax only.
func Decode(raw []byte) (any, error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("theme document is not valid JSON: %w", err)
	}
	return v, nil
}

// Validate checks one decoded document against §3 and returns its
// Rejection (layer 0), or nil when it is valid.
func Validate(document any) error {
	if _, rej := validateDoc(document); rej != nil {
		return rej
	}
	return nil
}

// ---- validation (spec §3) ----------------------------------------------------

type layerDoc struct {
	accent, neutral *rgba
	mood            string
	overrides       map[string]map[string]rgba
	knobs           map[string]string
}

func newLayerDoc() layerDoc {
	return layerDoc{
		overrides: map[string]map[string]rgba{"dark": {}, "light": {}},
		knobs:     map[string]string{},
	}
}

func reject(code string, keys ...string) *Rejection {
	return &Rejection{Code: code, Path: pointer(keys...)}
}

// pointer builds an RFC 6901 pointer: "~" becomes "~0" and "/" becomes "~1".
func pointer(keys ...string) string {
	var b strings.Builder
	for _, k := range keys {
		b.WriteByte('/')
		b.WriteString(strings.ReplaceAll(strings.ReplaceAll(k, "~", "~0"), "/", "~1"))
	}
	return b.String()
}

// firstUnknown returns the first key of object outside allowed, in code-point
// order (byte order of valid UTF-8), or "" and false.
func firstUnknown(object map[string]any, allowed []string) (string, bool) {
	var unknown []string
	for k := range object {
		if !slices.Contains(allowed, k) {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) == 0 {
		return "", false
	}
	sort.Strings(unknown)
	return unknown[0], true
}

func isWhiteSpace(r rune) bool {
	switch r {
	case 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x20, 0x85, 0xa0, 0x1680,
		0x2028, 0x2029, 0x202f, 0x205f, 0x3000:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

// validName follows §3.1. JSON decoding has already replaced any lone
// surrogate with U+FFFD, so a stored name is always valid UTF-8.
func validName(v any) bool {
	name, ok := v.(string)
	if !ok || utf8.RuneCountInString(name) > maxNameRunes {
		return false
	}
	return strings.ContainsFunc(name, func(r rune) bool { return !isWhiteSpace(r) })
}

func isOpaqueHex(v any) (rgba, bool) {
	s, ok := v.(string)
	if !ok || len(s) != 7 {
		return rgba{}, false
	}
	return parseHex(s)
}

func validateRoleMap(m map[string]any, roles []string, path ...string) (map[string]rgba, *Rejection) {
	if k, ok := firstUnknown(m, roles); ok {
		return nil, reject("unknown-role", append(path, k)...)
	}
	out := map[string]rgba{}
	for _, role := range roles {
		v, ok := m[role]
		if !ok {
			continue
		}
		s, _ := v.(string)
		c, ok := parseHex(s)
		if !ok {
			return nil, reject("invalid-color", append(path, role)...)
		}
		out[role] = c
	}
	return out, nil
}

func validateDoc(input any) (layerDoc, *Rejection) {
	obj, ok := input.(map[string]any)
	if !ok {
		return layerDoc{}, &Rejection{Code: "not-an-object", Path: ""}
	}
	version, _ := obj["schema_version"].(float64)
	if version == 2 {
		return validateV2(obj)
	}
	if version != SchemaVersion {
		return layerDoc{}, reject("unsupported-schema-version", "schema_version")
	}
	if k, ok := firstUnknown(obj, []string{"schema_version", "name", "seeds", "color_overrides", "knobs"}); ok {
		return layerDoc{}, reject("unknown-field", k)
	}
	doc := newLayerDoc()
	if v, ok := obj["name"]; ok && !validName(v) {
		return layerDoc{}, reject("invalid-name", "name")
	}
	if v, ok := obj["seeds"]; ok {
		seeds, ok := v.(map[string]any)
		if !ok {
			return layerDoc{}, reject("invalid-seeds", "seeds")
		}
		if k, ok := firstUnknown(seeds, []string{"accent", "neutral", "mood"}); ok {
			return layerDoc{}, reject("unknown-field", "seeds", k)
		}
		for _, key := range []string{"accent", "neutral"} {
			sv, ok := seeds[key]
			if !ok {
				continue
			}
			c, ok := isOpaqueHex(sv)
			if !ok {
				return layerDoc{}, reject("invalid-color", "seeds", key)
			}
			if key == "accent" {
				doc.accent = &c
			} else {
				doc.neutral = &c
			}
		}
		if mv, ok := seeds["mood"]; ok {
			mood, _ := mv.(string)
			if !slices.Contains(moods, mood) {
				return layerDoc{}, reject("invalid-mood", "seeds", "mood")
			}
			doc.mood = mood
		}
	}
	if v, ok := obj["color_overrides"]; ok {
		overrides, ok := v.(map[string]any)
		if !ok {
			return layerDoc{}, reject("invalid-overrides", "color_overrides")
		}
		if k, ok := firstUnknown(overrides, schemes); ok {
			return layerDoc{}, reject("unknown-scheme", "color_overrides", k)
		}
		for _, scheme := range schemes {
			sv, ok := overrides[scheme]
			if !ok {
				continue
			}
			m, ok := sv.(map[string]any)
			if !ok {
				return layerDoc{}, reject("invalid-overrides", "color_overrides", scheme)
			}
			roles, rej := validateRoleMap(m, Roles, "color_overrides", scheme)
			if rej != nil {
				return layerDoc{}, rej
			}
			doc.overrides[scheme] = roles
		}
	}
	if v, ok := obj["knobs"]; ok {
		knobs, ok := v.(map[string]any)
		if !ok {
			return layerDoc{}, reject("invalid-knobs", "knobs")
		}
		if k, ok := firstUnknown(knobs, knobNames); ok {
			return layerDoc{}, reject("unknown-field", "knobs", k)
		}
		for _, knob := range knobNames {
			kv, ok := knobs[knob]
			if !ok {
				continue
			}
			value, _ := kv.(string)
			if !slices.Contains(knobValues[knob], value) {
				return layerDoc{}, reject("invalid-knob", "knobs", knob)
			}
			doc.knobs[knob] = value
		}
	}
	return doc, nil
}

func validateV2(obj map[string]any) (layerDoc, *Rejection) {
	if k, ok := firstUnknown(obj, []string{"schema_version", "base_theme_ref", "color_overrides"}); ok {
		return layerDoc{}, reject("unknown-field", k)
	}
	ref, _ := obj["base_theme_ref"].(string)
	scheme, ok := v2BaseScheme[ref]
	if !ok {
		return layerDoc{}, reject("invalid-base-theme", "base_theme_ref")
	}
	doc := newLayerDoc()
	if v, ok := obj["color_overrides"]; ok {
		m, ok := v.(map[string]any)
		if !ok {
			return layerDoc{}, reject("invalid-overrides", "color_overrides")
		}
		roles, rej := validateRoleMap(m, v2Roles, "color_overrides")
		if rej != nil {
			return layerDoc{}, rej
		}
		doc.overrides[scheme] = roles
	}
	return doc, nil
}

// ---- layering (spec §4.2) ----------------------------------------------------

func mergeLayers(docs []layerDoc) layerDoc {
	merged := newLayerDoc()
	for _, doc := range docs {
		// A later seed takes over its whole role family.
		if doc.accent != nil {
			for _, s := range schemes {
				for _, r := range accentRoles {
					delete(merged.overrides[s], r)
				}
			}
		}
		if doc.neutral != nil {
			for _, s := range schemes {
				for _, r := range neutralRoles {
					delete(merged.overrides[s], r)
				}
			}
		}
		if doc.accent != nil {
			merged.accent = doc.accent
		}
		if doc.neutral != nil {
			merged.neutral = doc.neutral
		}
		if doc.mood != "" {
			merged.mood = doc.mood
		}
		for k, v := range doc.knobs {
			merged.knobs[k] = v
		}
		for _, s := range schemes {
			for r, c := range doc.overrides[s] {
				merged.overrides[s][r] = c
			}
		}
	}
	return merged
}

// ---- derivation (spec §5) ----------------------------------------------------

type palette map[string]rgba

func retint(c rgba, hue, chroma float64) rgba {
	lch := toOklch(c)
	return fromOklch(oklch{l: lch.l, c: chroma, h: hue}, c.a)
}

func derive(base palette, merged layerDoc) palette {
	mood := moodFactors["balanced"]
	if merged.mood != "" {
		mood = moodFactors[merged.mood]
	}
	out := palette{}
	for k, v := range base {
		out[k] = v
	}
	var neutral *oklch
	if merged.neutral != nil {
		n := toOklch(*merged.neutral)
		neutral = &n
	}
	for _, role := range neutralRoles {
		lch := toOklch(base[role])
		if neutral != nil {
			c := min(neutral.c*neutralWeight[role], neutralChromaCap) * mood.neutral
			out[role] = retint(base[role], neutral.h, c)
		} else if mood.neutral != 1 {
			out[role] = retint(base[role], lch.h, lch.c*mood.neutral)
		}
	}
	if merged.accent != nil || mood.accent != 1 {
		source := base["accent"]
		if merged.accent != nil {
			source = *merged.accent
		}
		lch := toOklch(source)
		accent := fromOklch(oklch{l: lch.l, c: lch.c * mood.accent, h: lch.h}, 255)
		out["accent"] = accent
		out["accent-on-light"] = accent
	}
	return out
}

var (
	darkInk = rgba{r: 7, g: 12, b: 16, a: 255}
	white   = rgba{r: 255, g: 255, b: 255, a: 255}
)

// pickInk is §5.3: white only when it contrasts strictly more with the fill.
func pickInk(accent rgba) rgba {
	if contrast(white, accent) > contrast(darkInk, accent) {
		return white
	}
	return darkInk
}

// ---- contrast repair (spec §7) -------------------------------------------------

func textAccentRole(scheme string) string {
	if scheme == "dark" {
		return "accent"
	}
	return "accent-on-light"
}

type pairing struct {
	role    string
	against []string
	floor   float64
}

func pairings(scheme string, highContrast bool) []pairing {
	text, graphic := 4.5, 3.0
	if highContrast {
		text, graphic = 7, 4.5
	}
	rows := []pairing{
		{"text", surfaces, text},
		{"text-muted", surfaces, text},
		{textAccentRole(scheme), surfaces, text},
		{"state-direct", surfaces, text},
		{"state-remote", surfaces, text},
		{"state-restricted", surfaces, text},
		{"state-warning", surfaces, text},
		{"state-danger", surfaces, text},
		{"border-strong", []string{"bg-root", "bg-surface"}, graphic},
		{"accent-ink", []string{"accent"}, text},
		{"focus-ring", surfaces, graphic},
	}
	if highContrast {
		rows = slices.Insert(rows, 8, pairing{"line", []string{"bg-root", "bg-surface"}, graphic})
	}
	return rows
}

func passes(fg rgba, backdrops []rgba, floor float64) bool {
	for _, bg := range backdrops {
		if contrast(fg, bg) < floor {
			return false
		}
	}
	return true
}

// repairLightness moves c along OKLCH lightness in steps of 0.001, nearest
// first and away from the first backdrop first at each distance, to the first
// value that passes against every backdrop.
func repairLightness(c rgba, backdrops []rgba, floor float64) (rgba, bool) {
	lch := toOklch(c)
	away := -1
	if toOklch(backdrops[0]).l <= lch.l {
		away = 1
	}
	start := int(jsRound(lch.l * 1000))
	for d := 1; d <= 1000; d++ {
		for _, dir := range []int{away, -away} {
			step := start + dir*d
			if step < 0 || step > 1000 {
				continue
			}
			candidate := fromOklch(oklch{l: float64(step) / 1000, c: lch.c, h: lch.h}, c.a)
			if passes(candidate, backdrops, floor) {
				return candidate, true
			}
		}
	}
	return rgba{}, false
}

type follows struct{ ring, ink bool }

func contrastRepair(scheme, role string, from, to rgba, floor float64, against []string) Repair {
	f := floor
	return Repair{
		Scheme: scheme, Role: role, From: from.hex(), To: to.hex(),
		Reason: "contrast", Floor: &f, Against: slices.Clone(against),
	}
}

func repair(p palette, scheme string, opts Options, fl follows, repairs []Repair) ([]Repair, error) {
	for _, role := range surfaces {
		if p[role].a == 255 {
			continue
		}
		opaque := p[role]
		opaque.a = 255
		repairs = append(repairs, Repair{Scheme: scheme, Role: role, From: p[role].hex(), To: opaque.hex(), Reason: "surface-opaque"})
		p[role] = opaque
	}
	rng := surfaceRange[scheme]
	for _, role := range surfaces {
		c := p[role]
		lch := toOklch(c)
		l := min(rng[1], max(rng[0], lch.l))
		if l == lch.l {
			continue
		}
		fixed := fromOklch(oklch{l: l, c: lch.c, h: lch.h}, 255)
		repairs = append(repairs, Repair{Scheme: scheme, Role: role, From: c.hex(), To: fixed.hex(), Reason: "surface-range"})
		p[role] = fixed
	}
	if p["accent"].a != 255 {
		seen := overOpaque(p["accent"], p["bg-surface"])
		repairs = append(repairs, Repair{Scheme: scheme, Role: "accent", From: p["accent"].hex(), To: seen.hex(), Reason: "fill-opaque"})
		p["accent"] = seen
	}
	for _, row := range pairings(scheme, opts.HighContrast) {
		if row.role == "focus-ring" && fl.ring {
			ring := p[textAccentRole(scheme)]
			ring.a = p["focus-ring"].a
			p["focus-ring"] = ring
		}
		if row.role == "accent-ink" && fl.ink {
			p["accent-ink"] = pickInk(p["accent"])
		}
		backdrops := make([]rgba, len(row.against))
		for i, r := range row.against {
			backdrops[i] = p[r]
		}
		c := p[row.role]
		if passes(c, backdrops, row.floor) {
			continue
		}
		fixed, ok := repairLightness(c, backdrops, row.floor)
		if !ok && c.a != 255 {
			opaque := c
			opaque.a = 255
			fixed, ok = repairLightness(opaque, backdrops, row.floor)
		}
		if !ok && row.role == "accent-ink" {
			ink := pickInk(p["accent"])
			if fill, found := repairLightness(p["accent"], []rgba{ink}, row.floor); found {
				repairs = append(repairs, contrastRepair(scheme, "accent", p["accent"], fill, row.floor, []string{"accent-ink"}))
				p["accent"] = fill
				fixed, ok = ink, true
			}
		}
		if !ok {
			// Every row is repairable once surfaces are in range (§7.3).
			return nil, fmt.Errorf("theme resolver: no passing value for %s %s", scheme, row.role)
		}
		if fixed.hex() == c.hex() {
			continue
		}
		repairs = append(repairs, contrastRepair(scheme, row.role, c, fixed, row.floor, row.against))
		p[row.role] = fixed
	}
	return repairs, nil
}

// ---- knobs (spec §8) -----------------------------------------------------------

func validateDevice(opts Options) *Rejection {
	if !opts.HasDevice {
		return nil
	}
	device, ok := opts.Device.(map[string]any)
	if !ok {
		return &Rejection{Code: "invalid-device", Path: "/device", Layer: -1}
	}
	if k, ok := firstUnknown(device, deviceKnobs); ok {
		return &Rejection{Code: "unknown-field", Path: pointer("device", k), Layer: -1}
	}
	for _, knob := range deviceKnobs {
		v, ok := device[knob]
		if !ok {
			continue
		}
		value, _ := v.(string)
		if !slices.Contains(knobValues[knob], value) {
			return &Rejection{Code: "invalid-knob", Path: pointer("device", knob), Layer: -1}
		}
	}
	return nil
}

func resolveKnobs(themeKnobs map[string]string, opts Options) (Knobs, Scales) {
	k := map[string]string{}
	for _, name := range knobNames {
		k[name] = knobValues[name][0]
		if v, ok := themeKnobs[name]; ok {
			k[name] = v
		}
	}
	if device, ok := opts.Device.(map[string]any); ok && opts.HasDevice {
		for _, name := range deviceKnobs {
			if v, ok := device[name].(string); ok {
				k[name] = v
			}
		}
	}
	if opts.ReduceMotion && k["motion"] == "full" {
		k["motion"] = "reduced"
	}
	if opts.ReduceTransparency || opts.HighContrast {
		k["material"] = "solid"
	}
	return Knobs{
		Shape: k["shape"], Density: k["density"], TypeScale: k["type_scale"], Typeface: k["typeface"],
		Motion: k["motion"], Material: k["material"], ArtworkTint: k["artwork_tint"],
	}, Scales{
		Radius:  scaleValues["radius"][k["shape"]],
		Spacing: scaleValues["spacing"][k["density"]],
		Type:    scaleValues["type"][k["type_scale"]],
	}
}

// ---- the resolver ------------------------------------------------------------

// Resolve resolves an ordered list of decoded theme documents, earliest first
// (server default, then the person's theme, then an accent layer), over the
// built-in base. An invalid layer or device adjustment returns a *Rejection.
func Resolve(layers []any, opts Options) (Result, error) {
	if rej := validateDevice(opts); rej != nil {
		return Result{}, rej
	}
	docs := make([]layerDoc, 0, len(layers))
	for i, layer := range layers {
		doc, rej := validateDoc(layer)
		if rej != nil {
			rej.Layer = i
			return Result{}, rej
		}
		docs = append(docs, doc)
	}
	merged := mergeLayers(docs)
	knobs, scales := resolveKnobs(merged.knobs, opts)
	out := Result{SchemaVersion: SchemaVersion, Knobs: knobs, Scales: scales, Repairs: []Repair{}}
	for _, scheme := range schemes {
		p := derive(basePalette(scheme), merged)
		for role, c := range merged.overrides[scheme] {
			p[role] = c
		}
		_, ringSet := merged.overrides[scheme]["focus-ring"]
		_, inkSet := merged.overrides[scheme]["accent-ink"]
		fl := follows{ring: !ringSet, ink: merged.accent != nil && !inkSet}
		if opts.ReduceTransparency {
			for _, role := range Roles {
				if p[role].a != 255 && !slices.Contains(surfaces, role) {
					p[role] = overOpaque(p[role], p["bg-surface"])
				}
			}
		}
		var err error
		if out.Repairs, err = repair(p, scheme, opts, fl, out.Repairs); err != nil {
			return Result{}, err
		}
		resolved := make(map[string]string, len(Roles))
		for _, role := range Roles {
			resolved[role] = p[role].hex()
		}
		if scheme == "dark" {
			out.Dark = resolved
		} else {
			out.Light = resolved
		}
	}
	return out, nil
}
