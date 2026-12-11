package scan

import (
	"path/filepath"
	"strings"
)

// processedStillExtensions are the processed still formats a camera writes
// beside a sensor-data still (ADR-0045 amendment A.3). The processed still is
// a group's default Version.
var processedStillExtensions = map[string]bool{
	"jpg": true, "jpeg": true, "heic": true, "heif": true, "png": true, "webp": true, "avif": true,
}

// sensorStillExtensions are the sensor-data still formats a camera writes
// beside a processed still: the RAW group of imageExtensions.
var sensorStillExtensions = map[string]bool{
	"cr2": true, "cr3": true, "nef": true, "nrw": true, "arw": true, "dng": true,
	"raf": true, "orf": true, "rw2": true, "pef": true, "srw": true, "3fr": true,
}

// stillVersionLabels is the scan's store.StillVersionRule (CORE-4204): one
// processed still and one or more sensor-data stills sharing a directory and
// stem become one Media. The processed still is Version "", a lone sensor
// file "raw", and several sensor formats "raw-<ext>". Any other mix, two
// processed stills or a sensor file alone among them, stays separate.
func stillVersionLabels(paths []string) ([]string, bool) {
	labels := make([]string, len(paths))
	processed, sensor := 0, 0
	for i, path := range paths {
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
		switch {
		case processedStillExtensions[ext]:
			processed++
		case sensorStillExtensions[ext]:
			sensor++
			labels[i] = "raw-" + ext
		default:
			return nil, false
		}
	}
	if processed != 1 || sensor == 0 {
		return nil, false
	}
	if sensor == 1 {
		for i, label := range labels {
			if label != "" {
				labels[i] = "raw"
			}
		}
	}
	return labels, true
}
