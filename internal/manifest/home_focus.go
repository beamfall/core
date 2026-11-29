package manifest

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

const (
	maxFocusModes   = 8
	maxFocusWindows = 64
	// FocusLibrarySource uses Value to identify the Library for a recent shelf.
	FocusLibrarySource = "focus-library"
)

var focusModeID = regexp.MustCompile("^[A-Za-z0-9_-]{1,80}$")

type HomeFocusModeSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Destination string `json:"destination,omitempty"`
}

// HomeFocusState describes the effective mode and the next change in UTC.
type HomeFocusState struct {
	ActiveMode   *HomeFocusModeSummary  `json:"activeMode,omitempty"`
	NextChangeAt *time.Time             `json:"nextChangeAt,omitempty"`
	Manual       bool                   `json:"manual"`
	Modes        []HomeFocusModeSummary `json:"modes"`
}

type HomeFocusSettings struct {
	Modes          []store.HomeFocusMode   `json:"modes"`
	Windows        []store.HomeFocusWindow `json:"windows"`
	Sections       []HomeFocusSection      `json:"sections"`
	ListeningOrder []string                `json:"listeningOrder"`
	WatchingOrder  []string                `json:"watchingOrder"`
}

type HomeFocusSection struct {
	ID    string              `json:"id"`
	Title plugin.LocaleString `json:"title"`
}

func summarizeMode(mode store.HomeFocusMode) HomeFocusModeSummary {
	return HomeFocusModeSummary{ID: mode.ID, Name: mode.Name, Destination: mode.Destination}
}

func focusModeIndex(modes []store.HomeFocusMode, id string) int {
	return slices.IndexFunc(modes, func(mode store.HomeFocusMode) bool { return mode.ID == id })
}

func resolveHomeFocus(data *store.HomeFocusData, now time.Time) (store.SectionOverrideData, *HomeFocusState) {
	if data == nil || len(data.Modes) == 0 {
		return store.SectionOverrideData{}, nil
	}
	state := &HomeFocusState{Modes: make([]HomeFocusModeSummary, len(data.Modes))}
	for i, mode := range data.Modes {
		state.Modes[i] = summarizeMode(mode)
	}
	week := compileFocusWeek(data.Windows)
	id := week.slot(now).modeID
	if manual := data.Override; manual != nil && (manual.ExpiresAt == nil || now.Before(*manual.ExpiresAt)) {
		id, state.Manual, state.NextChangeAt = manual.ModeID, true, manual.ExpiresAt
	} else if len(data.Windows) > 0 {
		state.NextChangeAt = week.next(now, false)
	}
	if index := focusModeIndex(data.Modes, id); index >= 0 {
		state.ActiveMode = &state.Modes[index]
		return data.Modes[index].SectionOverrideData, state
	}
	return store.SectionOverrideData{}, state
}

func (s *Service) profileNavOverride(ctx context.Context, scope auth.Scope) (store.NavOverrideData, error) {
	if scope.ProfileID == "" {
		return store.NavOverrideData{}, nil
	}
	profileID := string(scope.ProfileID)
	return s.store.NavOverride(ctx, navScopeProfile, &profileID)
}

func (s *Service) HomeFocusSettings(ctx context.Context, scope auth.Scope) (HomeFocusSettings, error) {
	if scope.ProfileID == "" {
		return HomeFocusSettings{}, errHomeLayoutNoProfile
	}
	data, err := s.profileNavOverride(ctx, scope)
	if err != nil {
		return HomeFocusSettings{}, err
	}
	return s.homeFocusSettings(ctx, scope, data)
}

func (s *Service) homeFocusSettings(ctx context.Context, scope auth.Scope, data store.NavOverrideData) (HomeFocusSettings, error) {
	layout, libraries, override, cfg, err := s.profileFocusBase(ctx, scope)
	if err != nil {
		return HomeFocusSettings{}, err
	}
	layout = focusLayout(layout, libraries, override)
	classes := s.focusSectionClasses(layout.Sections, libraries, cfg)
	result := HomeFocusSettings{
		Modes: []store.HomeFocusMode{}, Windows: []store.HomeFocusWindow{},
		Sections:       make([]HomeFocusSection, 0, len(layout.Sections)),
		ListeningOrder: focusPresetOrder(layout.Sections, classes, "audio"),
		WatchingOrder:  focusPresetOrder(layout.Sections, classes, "video"),
	}
	known := make(map[string]bool, len(layout.Sections))
	for _, section := range orderSections(layout.Sections, store.SectionOverrideData{}) {
		result.Sections = append(result.Sections, HomeFocusSection{ID: section.ID, Title: section.Title})
		known[section.ID] = true
	}
	if data.HomeFocus != nil {
		for _, mode := range data.HomeFocus.Modes {
			// Omit inaccessible shelf IDs. Saving while relocked preserves them.
			mode.SectionOrder = knownIDs(mode.SectionOrder, known)
			mode.HiddenSectionIDs = knownIDs(mode.HiddenSectionIDs, known)
			result.Modes = append(result.Modes, mode)
		}
		result.Windows = append(result.Windows, data.HomeFocus.Windows...)
	}

	return result, nil
}

// SaveHomeFocus replaces a Profile's modes and weekly schedule together.
func (s *Service) SaveHomeFocus(ctx context.Context, scope auth.Scope, modes []store.HomeFocusMode, windows []store.HomeFocusWindow) (HomeFocusSettings, error) {
	if scope.ProfileID == "" {
		return HomeFocusSettings{}, errHomeLayoutNoProfile
	}
	modes = slices.Clone(modes)
	windows = slices.Clone(windows)
	for i := range windows {
		windows[i].Days = slices.Clone(windows[i].Days)
	}
	if err := validateHomeFocus(modes, windows); err != nil {
		return HomeFocusSettings{}, err
	}
	settings, err := s.homeFocusSettings(ctx, scope, store.NavOverrideData{})
	if err != nil {
		return HomeFocusSettings{}, err
	}
	known := make(map[string]bool, len(settings.Sections))
	for _, section := range settings.Sections {
		known[section.ID] = true
	}
	err = s.store.UpdateProfileNavOverride(ctx, string(scope.ProfileID), s.clock(), func(data *store.NavOverrideData) error {
		next := &store.HomeFocusData{Modes: modes, Windows: windows}
		settings.Modes = make([]store.HomeFocusMode, len(modes))
		copy(settings.Modes, modes)
		settings.Windows = append(settings.Windows, windows...)
		for i := range modes {
			out := &settings.Modes[i]
			out.SectionOrder = knownIDs(modes[i].SectionOrder, known)
			out.HiddenSectionIDs = knownIDs(modes[i].HiddenSectionIDs, known)
			var previous store.SectionOverrideData
			if data.HomeFocus != nil {
				if index := focusModeIndex(data.HomeFocus.Modes, modes[i].ID); index >= 0 {
					previous = data.HomeFocus.Modes[index].SectionOverrideData
				}
			}
			modes[i].SectionOrder = withUnseen(slices.Clone(out.SectionOrder), previous.SectionOrder, known)
			modes[i].HiddenSectionIDs = withUnseen(slices.Clone(out.HiddenSectionIDs), previous.HiddenSectionIDs, known)
		}
		if previous := data.HomeFocus; previous != nil && previous.Override != nil &&
			focusModeIndex(modes, previous.Override.ModeID) >= 0 && slices.EqualFunc(previous.Windows, windows, sameFocusWindow) {
			next.Override = previous.Override
		}
		if len(modes) == 0 {
			next = nil
		}
		data.HomeFocus = next
		return nil
	})
	return settings, err
}

func sameFocusWindow(a, b store.HomeFocusWindow) bool {
	return a.ModeID == b.ModeID && a.Start == b.Start && a.End == b.End && slices.Equal(a.Days, b.Days)
}

func validateHomeFocus(modes []store.HomeFocusMode, windows []store.HomeFocusWindow) error {
	if len(modes) > maxFocusModes || len(windows) > maxFocusWindows {
		return store.ValidationError("too many Home Focus modes or windows")
	}
	ids := make(map[string]bool, len(modes))
	for i := range modes {
		mode := &modes[i]
		mode.Name = strings.TrimSpace(mode.Name)
		if !focusModeID.MatchString(mode.ID) || ids[mode.ID] || mode.Name == "" || utf8.RuneCountInString(mode.Name) > 80 {
			return store.ValidationError("invalid Home Focus mode")
		}
		if len(mode.SectionOrder) > MaxHomeLayoutIDs || len(mode.HiddenSectionIDs) > MaxHomeLayoutIDs {
			return store.ValidationError("too many Home Focus sections")
		}
		if mode.Destination != "" && mode.Destination != "listen" && mode.Destination != "watch" {
			return store.ValidationError("invalid Home Focus destination")
		}
		ids[mode.ID] = true
	}
	for i := range windows {
		window := &windows[i]
		if !ids[window.ModeID] || window.Start < 0 || window.Start >= focusDay ||
			window.End < 0 || window.End > focusDay || window.Start == window.End ||
			window.Start%focusStep != 0 || window.End%focusStep != 0 ||
			len(window.Days) == 0 || len(window.Days) > 7 {
			return store.ValidationError("invalid Home Focus window")
		}
		slices.Sort(window.Days)
		for j, day := range window.Days {
			if day < 0 || day > 6 || (j > 0 && day == window.Days[j-1]) {
				return store.ValidationError("invalid Home Focus days")
			}
		}
	}
	return nil
}

// SwitchHomeFocus sets a manual mode until the next scheduled boundary in the
// requesting zone. An empty mode ID returns control to the schedule.
func (s *Service) SwitchHomeFocus(ctx context.Context, scope auth.Scope, modeID string, loc *time.Location) (*HomeFocusState, error) {
	if scope.ProfileID == "" {
		return nil, errHomeLayoutNoProfile
	}
	var state *HomeFocusState
	err := s.store.UpdateProfileNavOverride(ctx, string(scope.ProfileID), s.clock(), func(data *store.NavOverrideData) error {
		now := s.clock().In(loc)
		focus := data.HomeFocus
		if modeID != "" {
			if focus == nil || focusModeIndex(focus.Modes, modeID) < 0 {
				return store.ValidationError("unknown Home Focus mode")
			}
			week := compileFocusWeek(focus.Windows)
			var expires *time.Time
			if len(focus.Windows) > 0 {
				expires = week.next(now, true)
			}
			focus.Override = &store.HomeFocusOverride{ModeID: modeID, ExpiresAt: expires}
		} else if focus != nil {
			focus.Override = nil
		}
		_, state = resolveHomeFocus(focus, now)
		return nil
	})
	return state, err
}
