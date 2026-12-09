package playerspec

import (
	"slices"
	"strings"
)

// CapabilityPrefix starts every generated Player Spec rendering capability.
const CapabilityPrefix = "playerspec-"

// CapabilityEntry is one generated rendering capability with the schema
// field it is derived from, in the rendering-capability vocabulary's form.
type CapabilityEntry struct {
	ID     string `json:"id"`
	Source string `json:"source"`
}

// capabilityField describes how one schema field maps to capability IDs:
// playerspec-<name>-<value> for every value except none and the §6.2
// guaranteed surfaces.
type capabilityField struct {
	name   string
	source string
	values []string
	skip   []string
}

func capabilityFields() []capabilityField {
	return []capabilityField{
		{"control", "PlayerSpec.transport.*[]", controls, guaranteedControl},
		{"tab", "PlayerSpec.sheet.tabs[].tab", tabs, guaranteedTabs},
		{"option", "PlayerSpec.playbackOptions", optionKeys, nil},
		{"horizontal", "PlayerSpec.inputs.horizontal", horizontalValues, []string{None}},
		{"next-previous", "PlayerSpec.inputs.nextPrevious", nextPreviousValues, nil},
		{"vertical", "PlayerSpec.inputs.vertical", verticalValues, []string{None}},
		{"system-skip", "PlayerSpec.inputs.systemSkip", systemSkipValues, nil},
		{"up-next", "PlayerSpec.queue.upNext", upNextValues, []string{None}},
		{"post-play", "PlayerSpec.queue.postPlay", postPlayValues, []string{None}},
		{"marker", "PlayerSpec.markers.*", markerBehaviours, []string{MarkerNone}},
		{"more", "PlayerSpec.more[]", append(slices.Clone(hostMoreActions), "action"), nil},
	}
}

// CapabilityEntries returns every generated playerspec-* capability, sorted
// by ID. This is the generator the rendering-capability vocabulary consumes.
func CapabilityEntries() []CapabilityEntry {
	var out []CapabilityEntry
	for _, field := range capabilityFields() {
		for _, value := range field.values {
			if slices.Contains(field.skip, value) {
				continue
			}
			source := field.source + "=" + value
			if field.name == "more" && value == "action" {
				source = field.source + "=" + ActionPrefix + "*"
			}
			if field.name == "option" {
				source = field.source + "." + value + ".offered"
			}
			out = append(out, CapabilityEntry{ID: capabilityID(field.name, value), Source: source})
		}
	}
	slices.SortFunc(out, func(a, b CapabilityEntry) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// CapabilityIDs returns the sorted generated IDs.
func CapabilityIDs() []string {
	entries := CapabilityEntries()
	out := make([]string, len(entries))
	for i, entry := range entries {
		out[i] = entry.ID
	}
	return out
}

func capabilityID(field, value string) string {
	return CapabilityPrefix + field + "-" + value
}

// capabilityFor returns the capability ID a value needs, or "" when it is
// guaranteed or a none value and so never degrades.
func capabilityFor(field, value string) string {
	for _, f := range capabilityFields() {
		if f.name != field {
			continue
		}
		if field == "more" && strings.HasPrefix(value, ActionPrefix) {
			return capabilityID(field, "action")
		}
		if slices.Contains(f.skip, value) || !slices.Contains(f.values, value) {
			return ""
		}
		return capabilityID(field, value)
	}
	return ""
}

// UsedCapabilities derives the sorted playerspec-* capabilities a resolved
// (or merged, pre-filter) spec uses.
func UsedCapabilities(spec ResolvedPlayerSpec) []string {
	used := map[string]struct{}{}
	add := func(field, value string) {
		if id := capabilityFor(field, value); id != "" {
			used[id] = struct{}{}
		}
	}
	for _, c := range spec.Transport.Primary {
		add("control", c)
	}
	for _, c := range spec.Transport.Secondary {
		add("control", c)
	}
	for _, t := range spec.Sheet.Tabs {
		add("tab", t.Tab)
	}
	for _, key := range optionKeys {
		if optionOffered(spec, key) {
			add("option", key)
		}
	}
	add("horizontal", spec.Inputs.Horizontal)
	add("next-previous", spec.Inputs.NextPrevious)
	add("vertical", spec.Inputs.Vertical)
	add("system-skip", spec.Inputs.SystemSkip)
	add("up-next", spec.Queue.UpNext)
	add("post-play", spec.Queue.PostPlay)
	for _, kind := range segmentKinds {
		add("marker", spec.Markers.get(kind))
	}
	for _, m := range spec.More {
		add("more", m)
	}
	out := make([]string, 0, len(used))
	for id := range used {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func optionOffered(spec ResolvedPlayerSpec, key string) bool {
	o := spec.PlaybackOptions
	switch key {
	case OptionSpeed:
		return o.Speed.Offered
	case OptionSleepTimer:
		return o.SleepTimer.Offered
	case OptionTrimSilence:
		return o.TrimSilence.Offered
	case OptionKeyTempo:
		return o.KeyTempo.Offered
	case OptionQuality:
		return o.Quality.Offered
	case OptionVersion:
		return o.Version.Offered
	}
	return false
}

func setOptionOffered(spec *ResolvedPlayerSpec, key string, offered bool) {
	o := &spec.PlaybackOptions
	switch key {
	case OptionSpeed:
		o.Speed.Offered = offered
	case OptionSleepTimer:
		o.SleepTimer.Offered = offered
	case OptionTrimSilence:
		o.TrimSilence.Offered = offered
	case OptionKeyTempo:
		o.KeyTempo.Offered = offered
	case OptionQuality:
		o.Quality.Offered = offered
	case OptionVersion:
		o.Version.Offered = offered
	}
}
