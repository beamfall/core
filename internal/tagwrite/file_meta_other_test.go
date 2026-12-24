//go:build !linux && !darwin

package tagwrite

import "testing"

func setTestAttributes(*testing.T, string, string) {}
