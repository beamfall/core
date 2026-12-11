//go:build !linux && !darwin

package encderiv

import (
	"errors"
	"net"
)

// unixOutputSupported is false: off Linux and macOS the encoder uploads
// over loopback HTTP.
const unixOutputSupported = false

// unixOutput is the Unix socket output, never started on this platform.
type unixOutput struct{ dir string }

func (*unixOutput) abort()   {}
func (*unixOutput) close()   {}
func (*unixOutput) drain()   {}
func (*unixOutput) publish() {}

func startUnixOutput(*endpoint, *liveSink, int, func(*net.UnixConn) (int, error), <-chan struct{}, string, func() int) error {
	return errors.New("encderiv: Unix socket output is unsupported on this platform")
}

// socketPeerUID refuses: no peer credentials are read on this platform.
func socketPeerUID(*net.UnixConn) (int, error) {
	return 0, errors.New("encderiv: peer credentials are unsupported on this platform")
}
