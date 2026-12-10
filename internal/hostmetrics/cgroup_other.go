//go:build !linux

package hostmetrics

func cgroupMemoryRoom() (uint64, bool) { return 0, false }
