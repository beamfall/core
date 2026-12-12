//go:build linux

package main

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// execUnderAddressSpaceCap lowers RLIMIT_AS to want and replaces this process
// with path, with no Go allocation and no other goroutine between the two
// system calls.
//
// Linux charges every mapping, PROT_NONE reservations included, against
// RLIMIT_AS, and this binary's runtime already maps more than the worker cap.
// Once the cap is in force any fresh mapping fails: a new M's stack, a heap
// arena, the mark bits of a GC that an allocation starts. The runtime then
// aborts with "fatal error: runtime: cannot allocate memory" and the worker
// never starts (CORE-2083). syscall.Exec allocates its argv, and can start a
// GC, after the cap, so it cannot be used here. Everything is allocated
// first; GOMAXPROCS(1) and a disabled GC keep any other goroutine and the GC
// off the only P, and RawSyscall never enters the scheduler, so the window
// holds the two system calls and nothing else.
//
// If execve itself fails the cap is already in force: the errno is returned
// without allocating, but the caller's report may end in the same runtime
// abort. Either way the worker does not start and the shim exits non-zero.
func execUnderAddressSpaceCap(path string, argv, env []string, want uint64) error {
	pathp, err := syscall.BytePtrFromString(path)
	if err != nil {
		return err
	}
	argvp, err := syscall.SlicePtrFromStrings(argv)
	if err != nil {
		return err
	}
	envp, err := syscall.SlicePtrFromStrings(env)
	if err != nil {
		return err
	}
	var cur unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_AS, &cur); err != nil {
		return fmt.Errorf("reading RLIMIT_AS: %w", err)
	}
	lower := cur.Max == unix.RLIM_INFINITY || cur.Max > want
	next := unix.Rlimit{Cur: want, Max: want}

	runtime.LockOSThread()
	debug.SetGCPercent(-1) // returns once any running GC cycle has finished
	runtime.GOMAXPROCS(1)
	// Yield once before the cap: runnable goroutines run now, while they may
	// still map memory, and the fresh scheduling tick puts sysmon's 10 ms
	// async-preemption deadline far beyond the two system calls below.
	runtime.Gosched()
	if lower {
		// #nosec G103 -- prlimit64 needs the address of the new limit.
		_, _, errno := unix.RawSyscall6(unix.SYS_PRLIMIT64, 0, unix.RLIMIT_AS,
			uintptr(unsafe.Pointer(&next)), 0, 0, 0)
		if errno != 0 && errno != unix.EINVAL {
			return fmt.Errorf("lowering RLIMIT_AS: %w", errno)
		}
	}
	// #nosec G103 G204 -- execve takes the pointers allocated above; the
	// target is the parsed shim argv, which is this helper's purpose.
	_, _, errno := unix.RawSyscall(unix.SYS_EXECVE, uintptr(unsafe.Pointer(pathp)),
		uintptr(unsafe.Pointer(&argvp[0])), uintptr(unsafe.Pointer(&envp[0])))
	return errno
}
