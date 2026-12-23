package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Only the child owns descriptor 3. Never repurpose a descriptor in the test runner.
func TestInheritedMacEvents(t *testing.T) {
	if kind := os.Getenv("BEAMFALL_TEST_EVENT_FD"); kind != "" {
		testEventDescriptor(t, kind)
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	file, err := os.CreateTemp(t.TempDir(), "unrelated")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for _, tc := range []struct {
		kind string
		file *os.File
	}{{"file", file}, {"reader", r}, {"writer", w}} {
		t.Run(tc.kind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, "-test.run=^TestInheritedMacEvents$")
			cmd.Env = append(os.Environ(), "BEAMFALL_TEST_EVENT_FD="+tc.kind, "BEAMFALL_MAC_EVENTS=v1")
			cmd.ExtraFiles = []*os.File{tc.file}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
		})
	}
}

func testEventDescriptor(t *testing.T, kind string) {
	t.Helper()
	flags, err := unix.FcntlInt(3, unix.F_GETFL, 0)
	if err != nil {
		t.Fatal(err)
	}
	var stat unix.Stat_t
	if err := unix.Fstat(3, &stat); err != nil {
		t.Fatal(err)
	}
	if (stat.Mode&unix.S_IFMT == unix.S_IFIFO) != (kind != "file") {
		t.Fatal("unexpected descriptor type")
	}
	if kind == "writer" {
		if err := unix.SetNonblock(3, true); err != nil {
			t.Fatal(err)
		}
		var b [4096]byte
		for {
			if _, err := unix.Write(3, b[:]); errors.Is(err, unix.EAGAIN) {
				break
			} else if err != nil {
				t.Fatal(err)
			}
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	send := nativeEventSink(ctx, "127.0.0.1:8999")
	if kind != "writer" {
		if send != nil {
			t.Fatal("accepted an unrelated descriptor")
		}
		got, err := unix.FcntlInt(3, unix.F_GETFL, 0)
		if err != nil || flags != got {
			t.Fatalf("rejected descriptor changed: flags %d to %d, error %v", flags, got, err)
		}
		return
	}
	if send == nil {
		t.Fatal("rejected a valid pipe")
	}
	send('S')
	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := unix.Fstat(3, &stat); errors.Is(err, unix.EBADF) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("unread status pipe remained open after cancellation")
}
