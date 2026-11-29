package manifest

import (
	"time"
	_ "time/tzdata"

	"github.com/beamfall/core/internal/store"
)

const (
	focusStep = 30
	focusDay  = 24 * 60
)

type focusSlot struct {
	modeID   string
	boundary bool
}

type focusWeek [7][focusDay / focusStep]focusSlot

func compileFocusWeek(windows []store.HomeFocusWindow) focusWeek {
	var week focusWeek
	for _, window := range windows {
		duration := window.End - window.Start
		if duration < 0 {
			duration += focusDay
		}
		for _, day := range window.Days {
			for minute := 0; minute <= duration; minute += focusStep {
				wall := day*focusDay + window.Start + minute
				slot := &week[(wall/focusDay)%7][wall%focusDay/focusStep]
				if minute == 0 || minute == duration {
					slot.boundary = true
				}
				if minute < duration && slot.modeID == "" {
					slot.modeID = window.ModeID
				}
			}
		}
	}
	return week
}

// LoadHomeTimeZone accepts an IANA identifier and defaults to the server's zone.
func LoadHomeTimeZone(zone string) (*time.Location, error) {
	if zone == "" {
		return time.Local, nil
	}
	if zone == "Local" || len(zone) > 128 {
		return nil, store.ValidationError("invalid Home time zone")
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return nil, store.ValidationError("invalid Home time zone")
	}
	return loc, nil
}

func (week *focusWeek) slot(at time.Time) focusSlot {
	return week[at.Weekday()][(at.Hour()*60+at.Minute())/focusStep]
}

// next visits actual instants at half-hour marks and time-zone transitions.
// Local marks skipped by a clock change do not exist, and repeated marks
// are visited twice. Two weeks cover a weekly window skipped during a jump.
func (week *focusWeek) next(now time.Time, anyBoundary bool) *time.Time {
	previous := week.slot(now).modeID
	until := now.Add(15 * 24 * time.Hour)
	for at := now; at.Before(until); {
		wallSeconds := at.Minute()*60 + at.Second()
		next := at.Truncate(time.Second).Add(time.Duration(focusStep*60-wallSeconds%(focusStep*60)) * time.Second)
		_, zoneEnd := at.ZoneBounds()
		if !zoneEnd.IsZero() && zoneEnd.Before(next) {
			next = zoneEnd.In(at.Location())
		}
		slot := week.slot(next)
		atBoundary := next.Minute()%focusStep == 0 && next.Second() == 0
		if slot.modeID != previous || (anyBoundary && atBoundary && slot.boundary) {
			utc := next.UTC()
			return &utc
		}
		at = next
	}
	return nil
}
