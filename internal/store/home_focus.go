package store

import "time"

// HomeFocusData is stored in the Profile's navigation override.
type HomeFocusData struct {
	Modes      []HomeFocusMode                      `json:"modes"`
	Windows    []HomeFocusWindow                    `json:"windows"`
	Override   *HomeFocusOverride                   `json:"override,omitempty"`
	MediaViews map[DeviceID]HomeMediaViewPreference `json:"mediaViews,omitempty"`
}

type HomeFocusMode struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	SectionOverrideData
	Destination string `json:"destination,omitempty"`
}

// HomeFocusWindow uses Sunday = 0 and minutes since local midnight.
type HomeFocusWindow struct {
	ModeID string `json:"modeID"`
	Days   []int  `json:"days"`
	Start  int    `json:"start"`
	End    int    `json:"end"`
}

type HomeFocusOverride struct {
	ModeID    string     `json:"modeID"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
}

// HomeMediaViewPreference keeps the device's ordinary selection and any
// explicit choice made while a Focus mode or its schedule was in effect.
type HomeMediaViewPreference struct {
	View     string                 `json:"view,omitempty"`
	Override *HomeMediaViewOverride `json:"override,omitempty"`
}

type HomeMediaViewOverride struct {
	HomeFocusOverride
	View string `json:"view"`
}
