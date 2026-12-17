package main

import (
	"context"
	"io"
	"net"
	"os"
	"runtime"
	"syscall"
)

// Only the local Mac supervisor supplies this channel. No port, browser
// message handler, filesystem socket or remote API exposes native actions.
func nativeEventSink(ctx context.Context, addr string) func(byte) {
	host, _, err := net.SplitHostPort(addr)
	if runtime.GOOS != "darwin" || err != nil || host != "127.0.0.1" || os.Getenv("BEAMFALL_MAC_EVENTS") != "v1" {
		return nil
	}
	_ = os.Unsetenv("BEAMFALL_MAC_EVENTS")
	// Register the pipe with Go's poller so cancellation interrupts a full pipe.
	if syscall.SetNonblock(3, true) != nil {
		return nil
	}
	out := os.NewFile(3, "native-events")
	if out == nil {
		return nil
	}
	info, err := out.Stat()
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		return nil
	}
	syscall.CloseOnExec(3)
	report, _ := sendNativeEvents(ctx, out)
	return report
}

func sendNativeEvents(ctx context.Context, out io.WriteCloser) (func(byte), <-chan struct{}) {
	queue := make(chan byte, 8)
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = out.Close() })
	go func() {
		defer close(done)
		defer func() {
			if stop() {
				_ = out.Close()
			}
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case code := <-queue:
				if _, err := out.Write([]byte{code}); err != nil {
					return
				}
			}
		}
	}()
	return func(code byte) {
		select {
		case <-done:
		case queue <- code:
		default:
		}
	}, done
}
