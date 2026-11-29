package playback

import "time"

// SmartRewindPosition calculates the resume target in item seconds for a pause.
// See contracts/listening-playback/v1/fixtures.json for the client contract.
func SmartRewindPosition(positionSeconds float64, pausedFor time.Duration) float64 {
	var rewind float64
	switch {
	case pausedFor >= time.Hour:
		rewind = 30
	case pausedFor >= 5*time.Minute:
		rewind = 15
	case pausedFor >= 10*time.Second:
		rewind = 5
	}
	return max(0, positionSeconds-rewind)
}
