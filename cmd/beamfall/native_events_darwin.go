package main

import (
	"context"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

// Only the local Mac supervisor supplies this channel. No port, browser
// message handler, filesystem socket or remote API exposes native actions.
func nativeEventSink(ctx context.Context, addr string) func(byte) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host != "127.0.0.1" || os.Getenv("BEAMFALL_MAC_EVENTS") != "v1" {
		return nil
	}
	_ = os.Unsetenv("BEAMFALL_MAC_EVENTS")
	// The environment marker cannot establish ownership of an arbitrary fd.
	// Validate without changing its flags or installing an os.File finalizer.
	const fd = 3
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFIFO {
		return nil
	}
	flags, err := unix.FcntlInt(fd, unix.F_GETFL, 0)
	if err != nil || flags&unix.O_ACCMODE != unix.O_WRONLY {
		return nil
	}
	// Register the pipe with Go's poller so cancellation interrupts a full pipe.
	if unix.SetNonblock(fd, true) != nil {
		return nil
	}
	unix.CloseOnExec(fd)
	out := os.NewFile(fd, "native-events")
	if out == nil {
		return nil
	}
	report, _ := sendNativeEvents(ctx, out)
	return report
}
