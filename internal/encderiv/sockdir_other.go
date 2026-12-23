//go:build !linux && !darwin

package encderiv

// SweepSocketDirs removes nothing: off Linux and macOS the encoder uploads
// over loopback HTTP and no socket directory exists.
func SweepSocketDirs() (int, error) { return 0, nil }
